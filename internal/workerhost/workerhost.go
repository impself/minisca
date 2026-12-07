// Package workerhost 管理可信 Python Agent 进程：双向 JSONL、握手、
// 请求关联与超时。Go 是协议的主控方；Python 的标准输出只承载协议消息，
// 日志走标准错误。
package workerhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"

	"github.com/google/uuid"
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

// FailErr 返回首个失败原因；无失败返回 nil。
func (h *Host) FailErr() error {
	h.failOnce.Do(func() {})
	return h.failErr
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
