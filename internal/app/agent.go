package app

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

// AgentCheckResult 是一次 agent check 的输出。
type AgentCheckResult struct {
	ExecutorID string
	Probes     map[string]json.RawMessage
	Stderr     []string
}

// RunAgentCheck 启动真实 Python Agent 并跑 check 模式：握手后由
// ToolDispatcher 发起 tree/search/read 三个工具探针，Go 侧经同一
// tools.Service 执行并登记 evidence。readParams 为空时不带 --task。
// RunAgentRun 以 run 模式执行一次审查（与 HTTP 共用）；runID 必须已经
// 存在于 review_runs。budget 为本轮授权总额。任何阶段的失败（准备、
// 启动、等待）都会补写 failed 终态后返回（H03 复核：覆盖准备阶段）。
func (s *Service) RunAgentRun(ctx context.Context, pythonPath, workDir, taskID string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string, budget int) (result *AgentCheckResult, runErr error) {
	if runID == "" {
		return nil, fmt.Errorf("run mode requires run_id")
	}
	// 准备与执行任一阶段失败：独立超时上下文补写 failed 终态。终态
	// 事务的 status='running' 守卫保证正常完成不被改写。
	defer func() {
		if runErr == nil {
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
	gate := modelgate.New(s.Store.Pool())
	if err := gate.SetRoundBudget(ctx, budget); err != nil {
		return nil, err
	}
	// goal 取任务已保存原文，随 start 下发（复核中3）。
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return s.runWorker(ctx, pythonPath, workDir, taskID, details.Task.Goal, scope,
		startTimeout, requestTimeout, runID, budget, gate)
}

// RunAgentCheck 诊断入口：握手 + 可选工具探针；模型预算固定 0。
func (s *Service) RunAgentCheck(ctx context.Context, pythonPath, workDir string, taskID string, scope tools.Scope, startTimeout, requestTimeout time.Duration) (*AgentCheckResult, error) {
	gate := modelgate.New(s.Store.Pool())
	if err := gate.SetRoundBudget(ctx, 0); err != nil {
		return nil, err
	}
	// 诊断同样下发真实 goal（无任务时为空串）。
	goal := ""
	if taskID != "" {
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		goal = details.Task.Goal
	}
	return s.runWorker(ctx, pythonPath, workDir, taskID, goal, scope,
		startTimeout, requestTimeout, "", 0, gate)
}

func (s *Service) runWorker(ctx context.Context, pythonPath, workDir, taskID, goal string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string, budget int, gate *modelgate.Service) (result *AgentCheckResult, runErr error) {
	absPython, err := filepath.Abs(pythonPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}

	// goal 随 start 下发（复核中3：检查点与循环需要真实用户目标）。
	var svc *tools.Service
	var snapshotDigest string
	if taskID != "" {
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		goal = details.Task.Goal
		svc, err = s.SourceTools(ctx, taskID, scope)
		if err != nil {
			return nil, err
		}
		defer svc.Close()
		snapshotDigest = coalesce(details.Task.SourceDigest)
	}

	cfg := workerhost.Config{
		PythonPath:     absPython,
		WorkDir:        workDir,
		StartTimeout:   startTimeout,
		RequestTimeout: requestTimeout,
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
	host, err := workerhost.Start(cfg, executorID, coalesceStr(taskID, "check-scan"), coalesceStr(snapshotDigest, "check-snapshot"),
		mode, goal, runID, s.checkHandler(ctx, svc, snapshotDigest, gate, taskID, runID))
	if err != nil {
		return nil, err
	}
	// 进程生命周期兜底：所有返回路径（含 handshake 直返）都先经过
	// Close，避免 Python 因 stdin 不关而滞留（复核高2）。
	defer func() { _ = host.Close(5 * time.Second) }()
	if mode == "handshake" {
		// 纯握手模式不产生 check.result 事件，握手完成即返回（M02）。
		return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
	}

	// 等待阶段的失败经命名返回值交 RunAgentRun 的 defer 统一补写终态。
	return s.waitWorker(ctx, host, executorID, runID)
}

// waitWorker 等待 Python 退出（run 模式）或探针结果（check 模式）。
func (s *Service) waitWorker(ctx context.Context, host *workerhost.Host, executorID, runID string) (*AgentCheckResult, error) {
	if runID != "" {
		// run 模式：Python 在终态事务后自然退出。异常退出（协议/崩溃）
		// 由上层补写 failed 终态，保留已取得的材料与原因。
		select {
		case exitErr := <-host.Done():
			failure := "python exited"
			if exitErr != nil {
				failure = "python exited: " + exitErr.Error()
			}
			if _, ferr := s.Store.FinishRunReport(ctx, runID, "failed", []byte("{}"), &failure); ferr != nil {
				// 终态已由正常路径保存，忽略。
			}
			return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(120 * time.Second):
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
		result.Probes = map[string]json.RawMessage{"probes": probes}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		return nil, fmt.Errorf("workerhost: check.result timeout; stderr: %q", host.Stderr())
	}
}

// toolHandler 返回 Python 上行请求的执行器：工具调用经正式 tools.Service，
// 读取成功登记 evidence；无快照的诊断场景返回明确错误。
func (s *Service) checkHandler(ctx context.Context, svc *tools.Service, snapshotDigest string, gate *modelgate.Service, scanID, runID string) func(map[string]json.RawMessage) map[string]any {
	return func(msg map[string]json.RawMessage) map[string]any {
		switch rawString(msg, "type") {
		case "model.request":
			return s.handleModelRequest(ctx, gate, scanID, runID, msg)
		case "checkpoint.save":
			return s.handleCheckpoint(ctx, scanID, runID, msg)
		case "round.report":
			return s.handleRoundReport(ctx, scanID, runID, msg)
		case "report.submit", "run.finish":
			return s.handleRunFinish(ctx, runID, svc, msg)
		default:
			return s.handleToolRequest(ctx, svc, snapshotDigest, msg)
		}
	}
}

// handleModelRequest 经统一准入处理模型请求。run 模式且平台持有发送
// 客户端时真实调用供应商：成功结算用量，发送失败保留未知编号不重发；
// check 诊断模式授权成功的请求同样按未知结果保留（S18/S25）。
func (s *Service) handleModelRequest(ctx context.Context, gate *modelgate.Service, scanID, runID string, msg map[string]json.RawMessage) map[string]any {
	// purpose/instruction/materials 由 Python 放在消息顶层。
	decision, err := gate.Authorize(ctx, scanID, rawString(msg, "request_id"), rawString(msg, "purpose"))
	if err != nil {
		reason := "send_failed"
		switch {
		case errors.Is(err, modelgate.ErrNoQuota):
			reason = "quota_exhausted"
		case errors.Is(err, modelgate.ErrDuplicateRequest):
			reason = "duplicate"
		case errors.Is(err, modelgate.ErrBudgetNotSet):
			reason = "budget_not_set"
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": reason,
			"error": err.Error(), "call_id": decision.CallID}
	}
	if runID == "" || s.LLM == nil {
		if err := gate.MarkUnknownAfterAuthorize(ctx, decision.CallID); err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "no_grant",
			"error": "no send grant in check mode", "call_id": decision.CallID}
	}
	reply, err := s.LLM.Review(ctx, rawString(msg, "instruction"), rawString(msg, "materials"))
	if err != nil {
		// 发送失败/结果未知：V1 不自动重发，原编号保留（S18）。
		if uerr := gate.MarkUnknownAfterAuthorize(ctx, decision.CallID); uerr != nil {
			return failResult(uerr.Error())
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "send_failed",
			"error": err.Error(), "call_id": decision.CallID}
	}
	var usage map[string]any
	var promptTokens, completionTokens *int
	if reply.Usage != nil {
		promptTokens, completionTokens = &reply.Usage.PromptTokens, &reply.Usage.CompletionTokens
		usage = map[string]any{"prompt_tokens": reply.Usage.PromptTokens,
			"completion_tokens": reply.Usage.CompletionTokens}
	}
	if err := gate.Complete(ctx, decision.CallID, promptTokens, completionTokens); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "model.result", "ok": true,
		"content": reply.Content, "reasoning": reply.Reasoning,
		"call_id": decision.CallID, "usage": usage}
}

// handleCheckpoint 保存 Python 提交的版本化检查点（S19）：记录当前
// 绑定的运行编号，供中断查询与后续恢复核对身份。
func (s *Service) handleCheckpoint(ctx context.Context, scanID, runID string, msg map[string]json.RawMessage) map[string]any {
	var params struct {
		Version string          `json:"version"`
		State   json.RawMessage `json:"state"`
	}
	if err := json.Unmarshal(msg["params"], &params); err != nil || params.Version == "" {
		return failResult("bad checkpoint params")
	}
	checkpointID, err := s.Store.SaveCheckpoint(ctx, store.Checkpoint{
		ScanID: scanID, RunID: runID, Version: params.Version, State: params.State,
	})
	if err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "checkpoint.saved", "checkpoint_id": checkpointID}
}

// handleRoundReport 把 Python 每轮调查的摘要落为 run.round 事件（过程
// 可见增强）：内容来自模型真实回复的解析，仅供展示与核对，不影响执行。
func (s *Service) handleRoundReport(ctx context.Context, scanID, runID string, msg map[string]json.RawMessage) map[string]any {
	if runID == "" {
		return failResult("no run bound for round.report")
	}
	var round int
	if err := json.Unmarshal(msg["round"], &round); err != nil || round < 1 || round > 99 {
		return failResult("bad round number")
	}
	if rawString(msg, "status") == "" {
		return failResult("round.report requires status")
	}
	payload := map[string]any{
		"run_id": runID,
		"round":  round,
		"status": rawString(msg, "status"),
		"note":   rawString(msg, "note"),
	}
	for _, key := range []string{"actions", "usage", "reasoning_excerpt", "error"} {
		if msg[key] != nil {
			payload[key] = msg[key]
		}
	}
	if err := s.Store.AppendRunEvent(ctx, scanID, "run.round", payload); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "round.ack"}
}

// handleRunFinish 处理报告提交与结束申请：校验候选引用后，报告、运行
// 终态与唯一 run.finished 事件在同一事务保存；重复完成返回既有记录。
func (s *Service) handleRunFinish(ctx context.Context, runID string, svc *tools.Service, msg map[string]json.RawMessage) map[string]any {
	if runID == "" {
		return failResult("no run bound for report.submit")
	}
	if rawString(msg, "type") == "run.finish" {
		// 终态已在 report.submit 保存；确认即可。
		return map[string]any{"type": "run.finish.ack"}
	}
	var report struct {
		FormatVersion string `json:"format_version"`
		StopReason    string `json:"stop_reason"`
		Candidates    []struct {
			Refs []struct {
				Path  string `json:"path"`
				Start int    `json:"start"`
				End   int    `json:"end"`
			} `json:"refs"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(msg["report"], &report); err != nil ||
		report.FormatVersion == "" || report.StopReason == "" {
		return failResult("report requires format_version and stop_reason")
	}
	for i, cand := range report.Candidates {
		// 无引用候选直接拒绝（S20）：引用核验的前提是存在可核验区间。
		if len(cand.Refs) == 0 {
			return failResult(fmt.Sprintf("candidate %d requires source references", i))
		}
		for _, ref := range cand.Refs {
			if !svc.VerifyRef(ref.Path, ref.Start, ref.End) {
				return failResult(fmt.Sprintf(
					"candidate %d reference outside read evidence: %s %d-%d", i, ref.Path, ref.Start, ref.End))
			}
		}
	}
	// 预算耗尽的停止不是成功完成：终态记 failed 并保留失败原因，
	// 报告材料原样保存（H02，S20）。
	status := "completed"
	var failure *string
	if report.StopReason == "budget_exhausted" {
		status = "failed"
		reason := "模型额度不足，审查未执行"
		failure = &reason
	}
	result, err := s.Store.FinishRunReport(ctx, runID, status, msg["report"], failure)
	if err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "report.accepted", "previous": result.Previous}
}

func (s *Service) handleToolRequest(ctx context.Context, svc *tools.Service, snapshotDigest string, msg map[string]json.RawMessage) map[string]any {
	var tool string
	if err := json.Unmarshal(msg["tool"], &tool); err != nil {
		return failResult("bad tool name")
	}
	switch tool {
	case "tree":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
		var params struct {
			Prefix string `json:"prefix"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad tree params")
		}
		result, err := svc.Tree(params.Prefix, params.Offset, params.Limit)
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "tree", "files": result.Files, "next": result.Next, "total": result.Total}
	case "search":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
		var params struct {
			Needle   string `json:"needle"`
			FromPath string `json:"from_path"`
			FromLine int    `json:"from_line"`
			Limit    int    `json:"limit"`
		}
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad search params")
		}
		result, err := svc.Search(params.Needle, params.FromPath, params.FromLine, params.Limit)
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "search", "hits": result.Hits, "has_more": result.HasMore, "next_path": result.NextPath, "next_line": result.NextLine}
	case "read":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
		var params struct {
			Path  string `json:"path"`
			Start int    `json:"start"`
			End   int    `json:"end"`
		}
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad read params")
		}
		result, err := svc.Read(params.Path, params.Start, params.End)
		if err != nil {
			return failResult(err.Error())
		}
		evidenceID, err := s.Store.RecordEvidence(ctx, store.Evidence{
			SnapshotDigest: snapshotDigest,
			Path:           result.Path,
			StartLine:      result.Start,
			EndLine:        result.End,
			ContentSHA256:  result.SHA256,
		})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "read",
			"path": result.Path, "start": result.Start, "end": result.End,
			"total_lines": result.TotalLines, "sha256": result.SHA256,
			"lines": result.Lines, "truncated": result.Truncated,
			"continue_line": result.ContinueLine, "role": result.Role.String(),
			"evidence_id": evidenceID}
	default:
		return failResult("unsupported tool " + tool)
	}
}

// rawString 解出 JSON 字符串字段的值；json.RawMessage 直接 string() 会
// 保留引号，导致比较与账本键错乱。
func rawString(m map[string]json.RawMessage, key string) string {
	if m == nil || m[key] == nil {
		return ""
	}
	var v string
	if json.Unmarshal(m[key], &v) != nil {
		return ""
	}
	return v
}

func failResult(message string) map[string]any {
	return map[string]any{"type": "error", "ok": false, "error": message}
}

func coalesce(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func coalesceStr(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}

func newExecutorID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return hex.EncodeToString(b[:])
}
