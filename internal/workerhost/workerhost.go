// Package workerhost 管理可信 Python Agent 进程：双向 JSONL、握手、
// 请求关联与超时。Go 是协议的主控方；Python 的标准输出只承载协议消息，
// 日志走标准错误。
package workerhost

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ProtocolVersion 与 Python 端 minisca_agent.PROTOCOL_VERSION 保持一致。
const ProtocolVersion = "1"

var (
	ErrHandshake  = errors.New("handshake failed")
	ErrTimeout    = errors.New("worker timeout")
	ErrNotRunning = errors.New("worker not running")
	ErrClosed     = errors.New("worker closed")
)

// Config 固定解释器与等待期限；期限必须为正。
type Config struct {
	PythonPath     string        // uv 预备环境的固定解释器
	WorkDir        string        // Python 工作目录（与受审源码分开）
	StartTimeout   time.Duration // 握手期限
	RequestTimeout time.Duration // 单次请求期限
}

// Host 是一个已握手的 Agent 进程。写侧串行、读侧由独立 goroutine 按
// request_id 分发；并发安全。
type Host struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdinMu sync.Mutex

	pendMu  sync.Mutex
	pending map[string]chan json.RawMessage

	stderrMu sync.Mutex
	stderr   []string

	upHandler func(map[string]json.RawMessage) map[string]any
	Events    chan map[string]json.RawMessage

	exited    chan error // cmd.Wait 的结果，缓冲 1
	closeOnce sync.Once
	cfg       Config
}

// Start 启动 Python 并完成 hello/start 握手。身份四元组由调用方给定
// （agent check 阶段 run_id 为空是合法的）。
// mode 是业务执行模式（"check" / "run"），随 start 下发。
func Start(cfg Config, executorID, scanID, snapshotID, mode string, upHandler func(map[string]json.RawMessage) map[string]any) (*Host, error) {
	if cfg.StartTimeout <= 0 || cfg.RequestTimeout <= 0 {
		return nil, fmt.Errorf("workerhost: start/request timeout must be positive")
	}
	cmd := exec.Command(cfg.PythonPath, "-m", "minisca_agent")
	cmd.Dir = cfg.WorkDir
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("workerhost: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("workerhost: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, fmt.Errorf("workerhost: stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("workerhost: start python: %w", err)
	}

	h := &Host{
		cmd:       cmd,
		stdin:     stdin,
		pending:   make(map[string]chan json.RawMessage),
		exited:    make(chan error, 1),
		cfg:       cfg,
		upHandler: upHandler,
		Events:    make(chan map[string]json.RawMessage, 16),
	}
	go func() { h.exited <- cmd.Wait() }()
	go h.consumeLogs(stderr)
	go h.dispatch(stdout)

	if _, err := h.roundTrip(hello(), cfg.StartTimeout); err != nil {
		_ = h.Kill()
		return nil, fmt.Errorf("%w: hello: %w", ErrHandshake, err)
	}
	accepted, err := h.roundTrip(startOf(executorID, scanID, snapshotID, mode), cfg.StartTimeout)
	if err != nil {
		_ = h.Kill()
		return nil, fmt.Errorf("%w: start: %w", ErrHandshake, err)
	}
	if string(accepted["type"]) != `"start.accepted"` {
		_ = h.Kill()
		return nil, fmt.Errorf("%w: want start.accepted, got %v", ErrHandshake, accepted["type"])
	}
	return h, nil
}

// Request 发送一条已授权执行请求（如 "tool.request"）并等待应答；
// payload 的键值并入消息体。
func (h *Host) Request(type_ string, payload map[string]any) (map[string]json.RawMessage, error) {
	body := map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             type_,
		"request_id":       newRequestID(),
	}
	for k, v := range payload {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	ch := h.register(body["request_id"].(string))
	if err := h.writeLine(raw); err != nil {
		h.drop(body["request_id"].(string))
		return nil, fmt.Errorf("%w: send %s: %w", ErrNotRunning, type_, err)
	}
	select {
	case reply := <-ch:
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("decode %s reply: %w", type_, err)
		}
		return out, nil
	case <-time.After(h.cfg.RequestTimeout):
		h.drop(body["request_id"].(string))
		return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, type_, h.cfg.RequestTimeout)
	case err := <-h.exited:
		return nil, fmt.Errorf("%w: python exited during %s: %v; stderr: %q",
			ErrNotRunning, type_, err, h.Stderr())
	}
}

// Stderr 返回 Python 的标准错误日志（诊断用，不含协议消息）。
func (h *Host) Stderr() []string {
	h.stderrMu.Lock()
	defer h.stderrMu.Unlock()
	return append([]string(nil), h.stderr...)
}

// Kill 强杀 Python 进程并等待退出。
func (h *Host) Kill() error {
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
	return h.waitExited()
}

// Close 等待进程自然退出（cancel 流程由调用方发送）；超时后强杀。
func (h *Host) Close(timeout time.Duration) error {
	h.closeOnce.Do(func() { _ = h.stdin.Close() })
	select {
	case <-h.exited:
		return nil
	case <-time.After(timeout):
		return h.Kill()
	}
}

// roundTrip 发送握手消息并等待同 request_id 的应答。
func (h *Host) roundTrip(request map[string]any, timeout time.Duration) (map[string]json.RawMessage, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	requestID := request["request_id"].(string)
	ch := h.register(requestID)
	if err := h.writeLine(raw); err != nil {
		h.drop(requestID)
		return nil, fmt.Errorf("%w: send %s: %w", ErrNotRunning, request["type"], err)
	}
	select {
	case reply := <-ch:
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("decode %s reply: %w", request["type"], err)
		}
		return out, nil
	case <-time.After(timeout):
		h.drop(requestID)
		return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, request["type"], timeout)
	case err := <-h.exited:
		return nil, fmt.Errorf("%w: python exited during %s: %v; stderr: %q",
			ErrNotRunning, request["type"], err, h.Stderr())
	}
}

// dispatch 从 stdout 读 JSONL，按 request_id 交付应答；无法关联的输出
// 不伪造应答，直接丢弃（Python 协议错误由超时或退出暴露）。
func (h *Host) dispatch(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 4<<20)
	for scanner.Scan() {
		var head struct {
			RequestID string `json:"request_id"`
			Type      string `json:"type"`
		}
		line := scanner.Bytes()
		if json.Unmarshal(line, &head) != nil || head.RequestID == "" {
			continue
		}
		// 应答：交付给等待方；请求：交给上行处理器独立执行后写回；
		// 事件：投递到 Events。三者按 request_id 是否处于等待表区分。
		if ch := h.drop(head.RequestID); ch != nil {
			ch <- append([]byte(nil), line...)
			continue
		}
		switch head.Type {
		case "tool.request", "model.request", "checkpoint.save", "report.submit", "run.finish":
			if h.upHandler == nil {
				h.writeError(head.RequestID, "no_handler")
				continue
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(line, &body); err != nil {
				h.writeError(head.RequestID, "bad_request")
				continue
			}
			go func(id string, msg map[string]json.RawMessage) {
				response := h.upHandler(msg)
				if response == nil {
					response = map[string]any{"type": "error", "code": "handler_panic"}
				}
				response["protocol_version"] = ProtocolVersion
				response["request_id"] = id
				raw, err := json.Marshal(response)
				if err != nil {
					return
				}
				_ = h.writeLine(raw)
			}(head.RequestID, body)
		default:
			select {
			case h.Events <- body(line):
			default: // 事件满则丢弃最旧之外的新事件，避免阻塞 dispatch
			}
		}
	}
}

func body(line []byte) map[string]json.RawMessage {
	var m map[string]json.RawMessage
	_ = json.Unmarshal(line, &m)
	return m
}

func (h *Host) writeError(requestID, code string) {
	raw, _ := json.Marshal(map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "error",
		"request_id":       requestID,
		"code":             code,
	})
	_ = h.writeLine(raw)
}

func (h *Host) consumeLogs(stderr io.Reader) {
	scanner := bufio.NewScanner(stderr)
	for scanner.Scan() {
		h.stderrMu.Lock()
		h.stderr = append(h.stderr, scanner.Text())
		h.stderrMu.Unlock()
	}
}

// register 在写入请求前登记等待通道；dispatch 只交付已登记的应答，
// 因此注册必须先于写线（否则早到的应答会被当无法关联而丢弃）。
func (h *Host) register(requestID string) chan json.RawMessage {
	ch := make(chan json.RawMessage, 1)
	h.pendMu.Lock()
	h.pending[requestID] = ch
	h.pendMu.Unlock()
	return ch
}

// drop 移除尚未应答的登记，返回通道供清理使用。
func (h *Host) drop(requestID string) chan json.RawMessage {
	h.pendMu.Lock()
	defer h.pendMu.Unlock()
	ch := h.pending[requestID]
	delete(h.pending, requestID)
	return ch
}

func (h *Host) writeLine(raw []byte) error {
	h.stdinMu.Lock()
	defer h.stdinMu.Unlock()
	_, err := h.stdin.Write(append(raw, '\n'))
	return err
}

func (h *Host) waitExited() error {
	return <-h.exited
}

func hello() map[string]any {
	return map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "hello",
		"request_id":       newRequestID(),
	}
}

func startOf(executorID, scanID, snapshotID, mode string) map[string]any {
	return map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "start",
		"request_id":       newRequestID(),
		"executor_id":      executorID,
		"scan_id":          scanID,
		"snapshot_id":      snapshotID,
		"mode":             mode,
	}
}

func newRequestID() string {
	id, err := uuid.NewRandom()
	if err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return id.String()
}
