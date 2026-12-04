// Package workerhost 管理可信 Python Agent 进程：双向 JSONL、握手、
// 请求关联与超时。Go 是协议的主控方；Python 的标准输出只承载协议消息，
// 日志走标准错误。
package workerhost

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ProtocolVersion 与 Python 端 minisca_agent.PROTOCOL_VERSION 保持一致。
const (
	ProtocolVersion = "1"
	maxMessageBytes = 1 << 20
)

var (
	ErrHandshake  = errors.New("handshake failed")
	ErrTimeout    = errors.New("worker timeout")
	ErrNotRunning = errors.New("worker not running")
	ErrProtocol   = errors.New("protocol violation")
)

// Config 固定解释器与等待期限；StartTimeout 必须为正，RequestTimeout <= 0 表示不设单次请求超时。
type Config struct {
	PythonPath       string          // uv 预备环境的固定解释器
	WorkDir          string          // Python 工作目录（与受审源码分开）
	StartTimeout     time.Duration   // 握手期限
	RequestTimeout   time.Duration   // 单次请求期限（<= 0 表示不限制）
	Args             []string        // 固定为 -m minisca_agent；测试注入脚本覆盖
	PipelineMode     string          // 可选："verify" | "single"
	MaxContextTokens int             // 可选：上下文 Token 上限覆盖
	ResumeCheckpoint json.RawMessage // 可选：检查点恢复状态
	PriorFindings    string          // 可选：上一轮审查线索，只提供给规划与调查
	BusinessContext  json.RawMessage
	SourceProbePath  string          // 可选：无模型复核探针读取的快照路径
	StagePayload     json.RawMessage // 可选：ScanFlow 阶段执行载荷（handoff 或 blind_input）
}

// Host 是一个已握手的 Agent 进程。写侧串行、读侧由独立 goroutine 按
// request_id 分发；并发安全。
type Host struct {
	cmd      *exec.Cmd
	procTree *processTree
	stdin    io.WriteCloser
	stdinMu  sync.Mutex

	pendMu  sync.Mutex
	pending map[string]chan json.RawMessage

	stderrMu sync.Mutex
	stderr   []string

	upHandler  func(map[string]json.RawMessage) map[string]any
	upSem      chan struct{}
	Events     chan map[string]json.RawMessage
	executorID string
	runID      string

	// stdout/stderr 的 Closer：Kill 时先关闭触发 Wait 完成的管道复制，
	// 否则 Windows 上 cmd.Wait 会因 Scanner 占用管道而阻塞。
	stdoutCloser io.ReadCloser
	stderrCloser io.ReadCloser

	exited    chan error // cmd.Wait 的结果，缓冲 1；只被消费一次
	failOnce  sync.Once
	failErr   error
	failDone  chan struct{} // fail 后关闭，唤醒所有等待中的 roundTrip
	closeOnce sync.Once
	cfg       Config
}

// Start 启动 Python 并完成 hello/start 握手。身份四元组由调用方给定
// （agent check 阶段 run_id 为空是合法的）。
// mode 是业务执行模式（"check" / "run"），随 start 下发。
func Start(ctx context.Context, cfg Config, executorID, scanID, snapshotID, mode, goal, runID string, upHandler func(map[string]json.RawMessage) map[string]any) (*Host, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if cfg.StartTimeout <= 0 {
		return nil, fmt.Errorf("workerhost: start timeout must be positive")
	}
	args := cfg.Args
	if args == nil {
		args = []string{"-m", "minisca_agent"}
	}
	cmd := exec.Command(cfg.PythonPath, args...)
	cmd.Dir = cfg.WorkDir
	prepareCommand(cmd)
	// 环境变量白名单：Python 只取得运行必需项，数据库凭据与供应商密钥
	// 不进入子进程环境（的真实权限机制之一）。
	cmd.Env = whitelistedEnv()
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
	procTree, err := attachProcessTree(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		_ = stdout.Close()
		_ = stderr.Close()
		_ = stdin.Close()
		return nil, fmt.Errorf("workerhost: attach process tree: %w", err)
	}

	h := &Host{
		cmd:          cmd,
		procTree:     procTree,
		stdin:        stdin,
		pending:      make(map[string]chan json.RawMessage),
		exited:       make(chan error, 1),
		failDone:     make(chan struct{}),
		cfg:          cfg,
		executorID:   executorID,
		runID:        runID,
		upHandler:    upHandler,
		upSem:        make(chan struct{}, 16),
		Events:       make(chan map[string]json.RawMessage, 16),
		stdoutCloser: stdout,
		stderrCloser: stderr,
	}
	// Process.Wait 只等进程本身，不与 StdoutPipe 的内部复制交互；
	// cmd.Wait 在 Windows 上会因 Scanner 占用管道而永久阻塞。
	stop := context.AfterFunc(ctx, func() { _ = h.Kill() })
	go func() {
		defer stop()
		state, err := cmd.Process.Wait()
		h.procTree.Close()
		select {
		case h.exited <- exitAsError(state, err):
		default:
		}
	}()
	go h.consumeLogs(stderr)
	go h.dispatch(stdout)

	if _, err := h.roundTrip(ctx, hello(), cfg.StartTimeout); err != nil {
		_ = h.Kill()
		return nil, fmt.Errorf("%w: hello: %w", ErrHandshake, err)
	}
	accepted, err := h.roundTrip(ctx, startOf(executorID, scanID, snapshotID, mode, goal, runID, cfg), cfg.StartTimeout)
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
	var timeoutCh <-chan time.Time
	if h.cfg.RequestTimeout > 0 {
		timer := time.NewTimer(h.cfg.RequestTimeout)
		defer timer.Stop()
		timeoutCh = timer.C
	}
	select {
	case reply := <-ch:
		var out map[string]json.RawMessage
		if err := json.Unmarshal(reply, &out); err != nil {
			return nil, fmt.Errorf("decode %s reply: %w", type_, err)
		}
		return out, nil
	case <-timeoutCh:
		h.drop(body["request_id"].(string))
		return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, type_, h.cfg.RequestTimeout)
	case err := <-h.exited:
		return nil, fmt.Errorf("%w: python exited during %s: %v; stderr: %q",
			ErrNotRunning, type_, err, h.Stderr())
	}
}

// Done 返回进程退出信号通道（run 模式等待终态后自然退出）。
func (h *Host) Done() <-chan error { return h.exited }

// exitAsError 归一进程等待结果：非零退出码保留为错误，正常退出返回 nil。
// Process.Wait 的 err 只覆盖等待本身失败，崩溃与正常结束须靠退出码区分。
func exitAsError(state *os.ProcessState, err error) error {
	if err != nil {
		return err
	}
	if code := state.ExitCode(); code != 0 {
		return fmt.Errorf("python exited with code %d", code)
	}
	return nil
}

// Stderr 返回 Python 的标准错误日志（诊断用，不含协议消息）。
func (h *Host) Stderr() []string {
	h.stderrMu.Lock()
	defer h.stderrMu.Unlock()
	return append([]string(nil), h.stderr...)
}

// Kill 强杀 Python 主进程及其派生的整个任务进程树并关闭管道。
// Linux 向独立进程组投递 SIGKILL；Windows 关闭开启 KILL_ON_JOB_CLOSE 的 Job 句柄。
func (h *Host) Kill() error {
	h.procTree.Kill()
	if h.cmd.Process != nil {
		_ = h.cmd.Process.Kill()
	}
	_ = h.stdoutCloser.Close()
	_ = h.stderrCloser.Close()
	_ = h.stdin.Close()
	return nil
}

// Close 关闭标准输入通知 Python 退出，并强杀兜底；不等待退出。
func (h *Host) Close() error {
	h.closeOnce.Do(func() { _ = h.stdin.Close() })
	return h.Kill()
}

// roundTrip 发送握手消息并等待同 request_id 的应答。
func (h *Host) roundTrip(ctx context.Context, request map[string]any, timeout time.Duration) (map[string]json.RawMessage, error) {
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
	case <-ctx.Done():
		h.drop(requestID)
		return nil, ctx.Err()
	case <-h.failDone:
		return nil, h.FailErr()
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
	// 单条协议消息上限 1 MiB（UTF-8 字节）：超限触发 Scan 错误，
	// 终止分发并以错误结束本 Host。
	scanner.Buffer(make([]byte, 0, maxMessageBytes), maxMessageBytes)
	for scanner.Scan() {
		var head struct {
			ProtocolVersion string `json:"protocol_version"`
			RequestID       string `json:"request_id"`
			Type            string `json:"type"`
			RunID           string `json:"run_id"`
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
		// 分派前核对协议版本。
		if string(head.ProtocolVersion) != ProtocolVersion {
			h.writeError(head.RequestID, "protocol_version_mismatch")
			continue
		}
		// 执行身份核对：绑定了 run_id 的会话，上行请求必须携带同一身份。
		if h.runID != "" && head.RunID != h.runID {
			h.writeError(head.RequestID, "identity_mismatch")
			continue
		}
		switch head.Type {
		case "tool.request", "model.request", "checkpoint.save", "round.report", "report.submit", "run.finish":
			if h.upHandler == nil {
				h.writeError(head.RequestID, "no_handler")
				continue
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(line, &body); err != nil {
				h.writeError(head.RequestID, "bad_request")
				continue
			}
			h.upSem <- struct{}{}
			go func(id string, msg map[string]json.RawMessage) {
				defer func() { <-h.upSem }()
				var response map[string]any
				func() {
					defer func() {
						if r := recover(); r != nil {
							log.Printf("workerhost: upHandler panic (request_id=%s): %v", id, r)
							response = map[string]any{"type": "error", "code": "handler_panic"}
						}
					}()
					response = h.upHandler(msg)
				}()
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
			if strings.HasPrefix(head.Type, "import.") || head.Type == "run.finished" || head.Type == "check.result" || head.Type == "source_probe.result" || head.Type == "stage.result" {
				select {
				case h.Events <- body(line):
				default:
				}
				continue
			}
			// 未知消息类型：回写稳定错误，Python 端可见。
			h.writeError(head.RequestID, "unknown_type")
		}
	}
	h.recordScanError("stdout", scanner.Err())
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

const maxStderrLines = 1000

func (h *Host) consumeLogs(stderr io.Reader) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	for scanner.Scan() {
		h.stderrMu.Lock()
		if len(h.stderr) >= maxStderrLines {
			copy(h.stderr, h.stderr[1:])
			h.stderr[len(h.stderr)-1] = scanner.Text()
		} else {
			h.stderr = append(h.stderr, scanner.Text())
		}
		h.stderrMu.Unlock()
	}
	h.recordScanError("stderr", scanner.Err())
}

// recordScanError 记录 Scanner 退出原因：协议违规导致的
// 分发终止同时触发进程失败结束流程——Host 标记 scannerErr，Request
// 等待路径据此立即返回错误而不是等到超时。
func (h *Host) recordScanError(where string, err error) {
	if err == nil || errors.Is(err, io.EOF) {
		return
	}
	h.stderrMu.Lock()
	h.stderr = append(h.stderr, where+" scanner error: "+err.Error())
	h.stderrMu.Unlock()
	h.fail(fmt.Errorf("%w: %s stream: %w", ErrProtocol, where, err))
}

// fail 记录首个失败原因并唤醒所有等待路径。关闭 failDone 使所有
// roundTrip 的等待方立即返回，failErr 的写与读都在 failOnce 保护内。
func (h *Host) fail(err error) {
	h.failOnce.Do(func() {
		h.failErr = err
		close(h.failDone)
	})
	// 关闭 stdin 触发 Python 退出（失败流程终止）。
	_ = h.stdin.Close()
	select {
	case h.exited <- err:
	default:
	}
}

// FailErr 返回首个失败原因；无失败返回 nil。
func (h *Host) FailErr() error {
	h.failOnce.Do(func() {})
	return h.failErr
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

// whitelistedEnv 返回 Python 子进程允许的环境变量；Windows 运行必需
// 的系统项之外全部剔除。
func whitelistedEnv() []string {
	// PYTHONUTF8=1 强制子进程标准流使用 UTF-8：Windows 默认按系统代码页
	// 编码 stdout，协议消息里的中文会变成 GBK 字节。
	env := []string{"PYTHONUTF8=1"}
	for _, key := range []string{"PATH", "SystemRoot", "windir", "TEMP", "TMP", "APPDATA", "LOCALAPPDATA", "COMSPEC"} {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	return env
}

func hello() map[string]any {
	return map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "hello",
		"request_id":       newRequestID(),
	}
}

func startOf(executorID, scanID, snapshotID, mode, goal, runID string, cfg Config) map[string]any {
	message := map[string]any{
		"protocol_version": ProtocolVersion,
		"type":             "start",
		"request_id":       newRequestID(),
		"executor_id":      executorID,
		"scan_id":          scanID,
		"snapshot_id":      snapshotID,
		"mode":             mode,
		"goal":             goal,
	}
	// run_id 绑定后随 start 下发：Python 主动请求从此携带完整执行身份。
	if runID != "" {
		message["run_id"] = runID
	}
	if cfg.PipelineMode != "" {
		message["pipeline_mode"] = cfg.PipelineMode
	}
	if cfg.SourceProbePath != "" {
		message["source_probe_path"] = cfg.SourceProbePath
	}
	if cfg.MaxContextTokens > 0 {
		message["max_context_tokens"] = cfg.MaxContextTokens
	}
	if len(cfg.ResumeCheckpoint) > 0 {
		message["resume_checkpoint"] = cfg.ResumeCheckpoint
	}
	if cfg.PriorFindings != "" {
		message["prior_findings"] = cfg.PriorFindings
	}
	if len(cfg.BusinessContext) > 0 {
		message["business_context"] = cfg.BusinessContext
	}
	if len(cfg.StagePayload) > 0 {
		message["stage_payload"] = cfg.StagePayload
	}
	return message
}

func newRequestID() string {
	id, err := uuid.NewRandom()
	if err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return id.String()
}
