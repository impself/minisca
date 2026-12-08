package app

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

// AgentCheckResult 是一次 agent check 的输出。
type AgentCheckResult struct {
	ExecutorID string
	Probes     map[string]jsonv1.RawMessage
	Stderr     []string
}

// materialsByteLimit 是单回合请求材料的 UTF-8 内容上限。Python 侧组装
// 时遵守，Go 入口兜底（需低于 WorkerHost 4 MiB 单帧协议上限）。
const materialsByteLimit = 2_500_000

// RunOptions 控制审查模式与检查点恢复。零值使用默认设置，不设调用或轮次上限。
// PriorFindings 是续审带入的上一轮线索，只提供给规划与调查，不进入独立复核。
type RunOptions struct {
	PipelineMode          string
	MaxContextTokens      int
	ResumeCheckpoint      jsonv1.RawMessage
	ResumeReport          []byte
	PriorFindings         string
	BusinessContext       *store.BusinessContext
	EnableBusinessProfile bool
}

// workerRequest 是一次 WorkerHost 执行的输入，由审查入口与诊断入口分别组装。
type workerRequest struct {
	PythonPath     string
	WorkDir        string
	TaskID         string
	Goal           string
	Scope          tools.Scope
	StartTimeout   time.Duration
	RequestTimeout time.Duration
	// RunID 为空表示诊断或握手，不绑定运行；此时 Settled 也为空。
	// report.submit 入口按 runID 为空拒绝，不会写到 Settled。
	RunID   string
	Options RunOptions
	Settled *atomic.Bool
}

// RunAgentRunWithOptions 执行一次审查，供 HTTP 与 CLI 共用。
func (s *Service) RunAgentRunWithOptions(ctx context.Context, pythonPath, workDir, taskID, goal string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string, opts RunOptions) (result *AgentCheckResult, runErr error) {
	if runID == "" {
		return nil, fmt.Errorf("run mode requires run_id")
	}
	// settled 在本次执行亲自提交暂停或终态后置位。暂停提交后用户可恢复同一
	// run_id 使其重新变为 running，之后的失败补写会被 status='running' 守卫
	// 放行并覆盖恢复中的运行，所以补写只作用于尚未结束的本次执行。
	settled := &atomic.Bool{}
	// 准备与执行任一阶段失败：独立超时上下文补写 failed 终态。终态
	// 事务的 status='running' 守卫保证正常完成不被改写。
	defer func() {
		if runErr == nil || settled.Load() {
			return
		}
		reason := runErr.Error()
		saveCtx, saveCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer saveCancel()
		if _, saveErr := s.Store.FinishRunReport(saveCtx, runID, "failed",
			[]byte("{}"), &reason); saveErr != nil {
			runErr = errors.Join(runErr, saveErr)
		}
	}()
	return s.runWorker(ctx, workerRequest{
		PythonPath: pythonPath, WorkDir: workDir, TaskID: taskID, Goal: goal, Scope: scope,
		StartTimeout: startTimeout, RequestTimeout: requestTimeout,
		RunID: runID, Options: opts, Settled: settled,
	})
}

// RunAgentCheck 诊断入口：握手 + 可选工具探针。
func (s *Service) RunAgentCheck(ctx context.Context, pythonPath, workDir string, taskID string, scope tools.Scope, startTimeout, requestTimeout time.Duration) (*AgentCheckResult, error) {
	// 诊断同样下发真实 goal（无任务时为空串）。
	goal := ""
	if taskID != "" {
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		goal = details.Task.Goal
	}
	return s.runWorker(ctx, workerRequest{
		PythonPath: pythonPath, WorkDir: workDir, TaskID: taskID, Goal: goal, Scope: scope,
		StartTimeout: startTimeout, RequestTimeout: requestTimeout,
	})
}

func (s *Service) runWorker(ctx context.Context, req workerRequest) (result *AgentCheckResult, runErr error) {
	taskID, runID := req.TaskID, req.RunID
	absPython, err := filepath.Abs(req.PythonPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(req.WorkDir, 0o755); err != nil {
		return nil, err
	}

	// goal 由调用方解析后随 start 下发；这里只准备工具服务与快照身份。
	var svc *tools.Service
	var snapshotDigest string
	// 报告保存入口核对候选位置用的生效范围，与源码工具取同一条规则。
	effScope := req.Scope
	if taskID != "" {
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		effScope = effectiveScope(details.Task, req.Scope)
		if runID == "" {
			// 诊断模式将覆盖率产物写入可写工作目录，保持任务快照目录只读。
			svc, err = s.openSourceTools(details, req.Scope, filepath.Join(req.WorkDir, "agent-check-coverage-"+taskID+".json"))
		} else {
			svc, err = s.SourceTools(ctx, taskID, req.Scope)
		}
		if err != nil {
			return nil, err
		}
		defer svc.Close()
		if details.Task.SourceDigest != nil {
			snapshotDigest = *details.Task.SourceDigest
		}
	}

	cfg := workerhost.Config{
		PythonPath:            absPython,
		WorkDir:               req.WorkDir,
		StartTimeout:          req.StartTimeout,
		RequestTimeout:        req.RequestTimeout,
		PipelineMode:          req.Options.PipelineMode,
		MaxContextTokens:      req.Options.MaxContextTokens,
		ResumeCheckpoint:      req.Options.ResumeCheckpoint,
		PriorFindings:         req.Options.PriorFindings,
		EnableBusinessProfile: req.Options.EnableBusinessProfile,
	}
	if req.Options.BusinessContext != nil {
		cfg.BusinessContext, err = jsonv1.Marshal(req.Options.BusinessContext)
		if err != nil {
			return nil, err
		}
	}
	executorID := newExecutorID()
	// check 模式表示带任务绑定并执行工具探针；run 模式执行调查循环；
	// 均无任务绑定时仅握手。
	mode := "handshake"
	if taskID != "" {
		mode = "check"
	}
	if runID != "" {
		mode = "run"
	}
	handler := s.protocolHandler(ctx, svc, snapshotDigest, effScope, modelgate.New(s.Store.Pool()),
		taskID, runID, executorID, req.Options.ResumeReport, req.Settled)
	host, err := workerhost.Start(ctx, cfg, executorID, cmp.Or(taskID, "check-scan"), cmp.Or(snapshotDigest, "check-snapshot"),
		mode, req.Goal, runID, handler)
	if err != nil {
		return nil, err
	}
	// 进程生命周期兜底：所有返回路径（含 handshake 直返）都先经过
	// Close，避免 Python 因 stdin 不关而滞留。
	defer func() { _ = host.Close() }()
	if runID != "" {
		// 实时进度兜底：Python 退出后模型调用与工具状态都不会再更新，
		// 残留状态会误导刷新页面的快照。只清本次执行自己的进度——暂停
		// 保存后即可恢复，此时新 Worker 可能已在同一 run_id 下推送。
		defer s.liveRun(taskID, runID, executorID).finish()
	}
	if mode == "handshake" {
		// 纯握手模式不产生 check.result 事件，握手完成即返回。
		return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
	}

	return s.waitWorker(ctx, host, executorID, runID, req.Settled)
}

// waitWorker 等待 Python 退出（run 模式）或探针结果（check 模式）。
func (s *Service) waitWorker(ctx context.Context, host *workerhost.Host, executorID, runID string, settled *atomic.Bool) (*AgentCheckResult, error) {
	if runID != "" {
		// run 模式：Python 在终态事务后自然退出。异常退出（协议/崩溃）
		// 在此补写 failed 终态；补写与提示由数据库提交结果决定——守卫
		// 拒绝说明终态已由 report.submit 正常保存，写库失败必须如实上抛，
		// 否则 CLI 会宣称终态已保存。等待期限即会话上下文 deadline（预算
		// 模式约 20 分钟）；不设额外的固定超时——慢模型回复会先耗尽单轮
		// LLM 上限而不是这里。
		select {
		case exitErr := <-host.Done():
			if settled.Load() {
				return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
			}
			failure := "python exited"
			if exitErr != nil {
				failure = "python exited: " + exitErr.Error()
			}
			result, ferr := s.Store.FinishRunReport(ctx, runID, "failed", []byte("{}"), &failure)
			if ferr != nil {
				return nil, fmt.Errorf("workerhost: 补写 failed 终态 %s: %w; stderr: %q", runID, ferr, host.Stderr())
			}
			if result.Previous {
				return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
			}
			// 补写成功：运行没有走到正常的报告提交，退出状态如实返回。
			return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()},
				fmt.Errorf("workerhost: %s; stderr: %q", failure, host.Stderr())
		case <-ctx.Done():
			return nil, fmt.Errorf("workerhost: run timeout; stderr: %q", host.Stderr())
		}
	}
	// check 模式：等待探针结果事件（握手-only 模式不会到达这里——
	// 上层在 handshake 分支直接返回）。
	select {
	case event := <-host.Events:
		if string(event["type"]) != `"check.result"` {
			return nil, fmt.Errorf("workerhost: unexpected event %s", event["type"])
		}
		result := &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}
		probes := event["probes"]
		if probes == nil {
			errMsg := event["error"]
			return nil, fmt.Errorf("agent check 探针失败: %s", errMsg)
		}
		result.Probes = map[string]jsonv1.RawMessage{"probes": probes}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		return nil, fmt.Errorf("workerhost: check.result timeout; stderr: %q", host.Stderr())
	}
}

// clipRunes 按显示宽度（字符数）截断文本，超出部分以省略号标示。
func clipRunes(text string, limit int) string {
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	runes := []rune(text)
	return string(runes[:limit]) + "…"
}
