package app

import (
	"cmp"
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/impself/minisca/internal/llm"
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

// materialsByteLimit 是单回合源码材料的 UTF-8 内容上限。Python 侧组装
// 时遵守，Go 入口兜底。
const materialsByteLimit = 150_000

// RunOptions 控制审查模式、预算与检查点恢复。零值使用默认设置。
// PriorFindings 是续审带入的上一轮线索，只提供给规划与调查，不进入独立复核。
type RunOptions struct {
	PipelineMode     string
	MaxCalls         int
	MaxTokens        int
	MaxRounds        int
	MaxContextTokens int
	PauseOnBudget    bool
	ResumeCheckpoint json.RawMessage
	ResumeReport     []byte
	PriorFindings    string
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
	gate := modelgate.NewWithBudget(s.Store.Pool(), opts.MaxCalls, opts.MaxTokens)
	return s.runWorker(ctx, pythonPath, workDir, taskID, goal, scope,
		startTimeout, requestTimeout, runID, gate, opts, settled)
}

// RunAgentCheck 诊断入口：握手 + 可选工具探针。
func (s *Service) RunAgentCheck(ctx context.Context, pythonPath, workDir string, taskID string, scope tools.Scope, startTimeout, requestTimeout time.Duration) (*AgentCheckResult, error) {
	gate := modelgate.New(s.Store.Pool())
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
		startTimeout, requestTimeout, "", gate, RunOptions{}, nil)
}

func (s *Service) runWorker(ctx context.Context, pythonPath, workDir, taskID, goal string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string, gate *modelgate.Service, opts RunOptions, settled *atomic.Bool) (result *AgentCheckResult, runErr error) {
	absPython, err := filepath.Abs(pythonPath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, err
	}

	// goal 由调用方解析后随 start 下发；这里只准备工具服务与快照身份。
	var svc *tools.Service
	var snapshotDigest string
	// 报告保存入口核对候选位置用的生效范围：与 SourceTools 同规则
	// （任务记录的分析对象优先，禁止读取合并）。
	effScope := scope
	if taskID != "" {
		details, err := s.TaskDetails(ctx, taskID)
		if err != nil {
			return nil, err
		}
		if len(details.Task.AnalyzePaths) > 0 {
			effScope.Analyze = details.Task.AnalyzePaths
		}
		effScope.DenyRead = slices.Concat(details.Task.DenyReadPaths, scope.DenyRead)
		if runID == "" {
			// 诊断模式将覆盖率产物写入可写工作目录，保持任务快照目录只读。
			svc, err = openSourceTools(details, scope, filepath.Join(workDir, "agent-check-coverage-"+taskID+".json"))
		} else {
			svc, err = s.SourceTools(ctx, taskID, scope)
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
		PythonPath:       absPython,
		WorkDir:          workDir,
		StartTimeout:     startTimeout,
		RequestTimeout:   requestTimeout,
		PipelineMode:     opts.PipelineMode,
		MaxRounds:        opts.MaxRounds,
		MaxContextTokens: opts.MaxContextTokens,
		ResumeCheckpoint: opts.ResumeCheckpoint,
		PriorFindings:    opts.PriorFindings,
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
	host, err := workerhost.Start(ctx, cfg, executorID, cmp.Or(taskID, "check-scan"), cmp.Or(snapshotDigest, "check-snapshot"),
		mode, goal, runID, s.checkHandler(ctx, svc, snapshotDigest, effScope, gate, taskID, runID, executorID, opts.PauseOnBudget, opts.ResumeReport, settled))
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

	return s.waitWorker(ctx, host, executorID, runID, settled)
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
		result.Probes = map[string]json.RawMessage{"probes": probes}
		return result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(90 * time.Second):
		return nil, fmt.Errorf("workerhost: check.result timeout; stderr: %q", host.Stderr())
	}
}

// toolHandler 返回 Python 上行请求的执行器：工具调用经正式 tools.Service，
// 读取成功登记 evidence；无快照的诊断场景返回明确错误。runCov 从空开始
// 只记录本次运行的读取——任务级 coverage.json 跨运行累积，不能充当单次
// 运行的覆盖依据。effScope 是报告保存入口核对候选位置的生效范围。
func (s *Service) checkHandler(ctx context.Context, svc *tools.Service, snapshotDigest string, effScope tools.Scope, gate *modelgate.Service, scanID, runID, executorID string, pauseOnBudget bool, resumeReport []byte, settled *atomic.Bool) func(map[string]json.RawMessage) map[string]any {
	var runCov *tools.Coverage
	if svc != nil {
		runCov = svc.FreshCoverage()
		restoreCoverageFromReport(runCov, resumeReport)
	}
	return func(msg map[string]json.RawMessage) map[string]any {
		switch rawString(msg, "type") {
		case "model.request":
			return s.handleModelRequest(ctx, gate, scanID, runID, executorID, msg, gate.Authorize)
		case "checkpoint.save":
			return s.handleCheckpoint(ctx, scanID, runID, msg)
		case "round.report":
			return s.handleRoundReport(ctx, scanID, runID, msg)
		case "report.submit", "run.finish":
			return s.handleRunFinish(ctx, scanID, runID, effScope, runCov, pauseOnBudget, settled, msg)
		default:
			live := s.liveRun(scanID, runID, executorID)
			if runID != "" {
				live.startTool(liveToolOf(msg))
			}
			result := s.handleToolRequest(ctx, svc, snapshotDigest, runID, runCov, msg)
			if runID != "" {
				live.finishTool()
			}
			return result
		}
	}
}

// liveToolOf 取出工具请求里用于实时展示的字段。参数来自模型输出，定位
// 文本按显示宽度截断，避免瞬时状态被超长字符串撑开。
func liveToolOf(msg map[string]json.RawMessage) LiveTool {
	var p struct {
		Path   string `json:"path"`
		Start  int    `json:"start"`
		End    int    `json:"end"`
		Needle string `json:"needle"`
		Prefix string `json:"prefix"`
		Symbol string `json:"symbol"`
	}
	_ = json.Unmarshal(msg["params"], &p)
	return LiveTool{
		Tool: rawString(msg, "tool"), Path: clipRunes(p.Path, 160), Start: p.Start, End: p.End,
		Needle: clipRunes(p.Needle, 80), Prefix: clipRunes(p.Prefix, 160), Symbol: clipRunes(p.Symbol, 80),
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

// handleModelRequest 经统一准入处理模型请求。run 模式且平台持有发送
// 客户端时真实调用供应商：成功结算用量，发送失败保留未知编号不重发；
// 明确没有发送资格（未配置模型、无运行绑定）登记 denied，与"已发送但
// 结果未知"区分。
type authorizeModelRequest func(context.Context, string, string, string, string, int, string, string) (modelgate.Decision, error)

func (s *Service) handleModelRequest(ctx context.Context, gate *modelgate.Service, scanID, runID, executorID string, msg map[string]json.RawMessage, authorize authorizeModelRequest) map[string]any {
	// purpose/instruction/materials 由 Python 放在消息顶层。材料内容按
	// UTF-8 字节数设上限，超限直接拒绝，不登记不发送。
	instruction := rawString(msg, "instruction")
	materials := rawString(msg, "materials")
	if len([]byte(materials)) > materialsByteLimit {
		return failResult("materials_too_large")
	}
	// 发送前按输入估算预留预算，并取回按剩余预算允许的输出上限。
	estInput := modelgate.EstimateTokens(instruction + materials)
	// 用户请求暂停：与预算耗尽同样不登记、不发送，由 Python 按暂停收尾并保存检查点。
	if ctrl := s.runControlOf(runID); ctrl != nil && ctrl.pause.Load() {
		return map[string]any{"type": "model.result", "ok": false, "reason": "user_paused",
			"error": "用户请求暂停，本次模型请求未发送"}
	}
	// 每次请求都读取当前生效模型并随调用登记：运行中途切换模型后，
	// 后续用量记在实际使用的模型名下。生效配置不可用时直接拒绝，绝不回退默认服务。
	client, modelName, profileID, resolveErr := s.resolveScanLLM(ctx)
	decision, err := authorize(ctx, scanID, runID, rawString(msg, "request_id"), rawString(msg, "purpose"), estInput, modelName, profileID)
	if err != nil {
		reason := "send_failed"
		if errors.Is(err, modelgate.ErrDuplicateRequest) {
			reason = "duplicate"
		} else if errors.Is(err, modelgate.ErrBudgetExhausted) {
			reason = "budget_exhausted"
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": reason,
			"error": err.Error(), "call_id": decision.CallID}
	}
	if runID == "" || client == nil || resolveErr != nil {
		if err := gate.MarkDenied(ctx, decision.CallID); err != nil {
			return failResult(err.Error())
		}
		errMsg := "no send grant for this request"
		if resolveErr != nil {
			errMsg = resolveErr.Error()
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "no_grant",
			"error": errMsg, "call_id": decision.CallID}
	}
	purpose := rawString(msg, "purpose")
	live := s.liveRun(scanID, runID, executorID)
	live.start(purpose)
	defer live.finish()
	reply, err := client.ReviewStream(ctx, instruction, materials, decision.AllowedOutputTokens, func(d llm.StreamDelta) {
		if d.Reasoning != "" {
			live.append(d.Reasoning)
		}
		if d.Content != "" {
			live.appendContent(purpose, len(d.Content))
		}
	})
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		// 结果未知时保留原请求编号，禁止自动重发。
		if uerr := gate.MarkUnknownAfterAuthorize(settleCtx, decision.CallID); uerr != nil {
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
	if err := gate.Complete(settleCtx, decision.CallID, promptTokens, completionTokens); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "model.result", "ok": true,
		"content": reply.Content, "call_id": decision.CallID, "usage": usage}
}

// handleCheckpoint 保存 Python 提交的版本化检查点：记录当前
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
	for _, key := range []string{"role", "work_id", "actions", "usage", "error"} {
		if msg[key] != nil {
			payload[key] = msg[key]
		}
	}
	if err := s.Store.AppendRunEvent(ctx, scanID, "run.round", payload); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "round.ack"}
}

// handleRunFinish 处理报告提交与结束申请：校验候选与排除项引用后，报告
// （注入单运行覆盖清单）、运行终态与唯一 run.finished 事件在同一事务保存；
// 重复完成返回既有记录。stop_reason 不是 model_concluded 时按失败归档
// （模型不可用、轮次用尽等中止不得标成功），报告与原因原样保留。
// 候选位置须属于分析对象（effScope 内 role=primary）且被引用证据覆盖；
// confirmed_both 的复核引用还须由该复核工作项（role=verifier）亲自读取
// 并覆盖候选位置。open_items 只要求是对象列表，条目字段由 Python 侧入
// 口校验。
func (s *Service) handleRunFinish(ctx context.Context, scanID, runID string, effScope tools.Scope, runCov *tools.Coverage, pauseOnBudget bool, settled *atomic.Bool, msg map[string]json.RawMessage) map[string]any {
	if runID == "" {
		return failResult("no run bound for report.submit")
	}
	if rawString(msg, "type") == "run.finish" {
		// 终态已在 report.submit 保存；确认即可。
		return map[string]any{"type": "run.finish.ack"}
	}
	type sourceRef struct {
		EvidenceID string `json:"evidence_id"`
		Path       string `json:"path"`
		Start      int    `json:"start"`
		End        int    `json:"end"`
	}
	type location struct {
		Path  string `json:"path"`
		Start int    `json:"start"`
		End   int    `json:"end"`
	}
	type verificationReview struct {
		Status       string      `json:"status"`
		WorkID       string      `json:"work_id"`
		VerifierRefs []sourceRef `json:"verifier_refs"`
	}
	type finding struct {
		Location           location            `json:"location"`
		Refs               []sourceRef         `json:"refs"`
		VerificationReview *verificationReview `json:"verification_review"`
	}
	var report struct {
		FormatVersion string            `json:"format_version"`
		StopReason    string            `json:"stop_reason"`
		Candidates    []finding         `json:"candidates"`
		Excluded      []finding         `json:"excluded"`
		OpenItems     []json.RawMessage `json:"open_items"`
	}
	if err := json.Unmarshal(msg["report"], &report); err != nil ||
		(report.FormatVersion != "1" && report.FormatVersion != "2") || report.StopReason == "" ||
		report.Candidates == nil || report.Excluded == nil || report.OpenItems == nil {
		return failResult("report requires version 1 or 2, stop_reason and result lists")
	}
	// verifierWork 非空时（肯定复核核对）：覆盖位置的引用还必须由该复核
	// 工作项（role=verifier）亲自读取——共享 evidence_id 不代表共享取证。
	verifyRefs := func(refs []sourceRef, loc *location, verifierWork string) (bool, error) {
		locationCovered := false
		for _, ref := range refs {
			if ref.EvidenceID == "" || ref.Start < 1 || ref.End < ref.Start {
				return false, fmt.Errorf("invalid source reference")
			}
			evidence, err := s.Store.GetEvidence(ctx, scanID, runID, ref.EvidenceID)
			if err != nil || evidence.Path != ref.Path || ref.Start < evidence.StartLine || ref.End > evidence.EndLine {
				return false, fmt.Errorf("reference outside run evidence")
			}
			if loc != nil && evidence.Path == loc.Path && loc.Start >= evidence.StartLine && loc.End <= evidence.EndLine {
				if verifierWork == "" {
					locationCovered = true
					continue
				}
				byWork, err := s.Store.EvidenceReadByWork(ctx, runID, ref.EvidenceID, "verifier", verifierWork)
				if err != nil {
					return false, err
				}
				if byWork {
					locationCovered = true
				}
			}
		}
		return locationCovered, nil
	}
	for _, group := range []struct {
		name      string
		items     []finding
		locations bool
	}{{"candidate", report.Candidates, true}, {"excluded", report.Excluded, false}} {
		for i, item := range group.items {
			if group.locations {
				loc := item.Location
				if _, role := effScope.ReadAccess(loc.Path); loc.Path == "" || loc.Start < 1 || loc.End < loc.Start || role != tools.RolePrimary {
					return failResult(fmt.Sprintf("%s %d location missing or outside analysis scope", group.name, i))
				}
			}
			if len(item.Refs) == 0 {
				return failResult(fmt.Sprintf("%s %d requires source references", group.name, i))
			}
			var locPtr *location
			if group.locations {
				locPtr = &item.Location
			}
			locationCovered, err := verifyRefs(item.Refs, locPtr, "")
			if err != nil {
				return failResult(fmt.Sprintf("%s %d %v", group.name, i, err))
			}
			if group.locations && !locationCovered {
				return failResult(fmt.Sprintf("%s %d location not covered by referenced evidence", group.name, i))
			}
			if item.VerificationReview != nil {
				vr := item.VerificationReview
				if group.locations && vr.Status == "confirmed_both" {
					// 「双方独立确认」必须有至少一条来自该复核工作项、覆盖
					// 候选位置的独立取证；引用为空或只引用 Worker 证据同样
					// 拒绝。分歧或未复核的引用只要求证据真实属于本次运行。
					if vr.WorkID == "" {
						return failResult(fmt.Sprintf("%s %d confirmed_both requires verifier work item", group.name, i))
					}
					independentlyCovered, err := verifyRefs(vr.VerifierRefs, &item.Location, vr.WorkID)
					if err != nil {
						return failResult(fmt.Sprintf("%s %d verifier %v", group.name, i, err))
					}
					if !independentlyCovered {
						return failResult(fmt.Sprintf("%s %d verifier reference does not independently cover candidate location", group.name, i))
					}
				} else if len(vr.VerifierRefs) > 0 {
					if _, err := verifyRefs(vr.VerifierRefs, nil, ""); err != nil {
						return failResult(fmt.Sprintf("%s %d verifier %v", group.name, i, err))
					}
				}
			}
		}
	}
	out := msg["report"]
	if runCov != nil {
		injected, err := injectRunCoverage(out, runCov)
		if err != nil {
			return failResult(err.Error())
		}
		out = injected
	}
	// 两种暂停都先保存检查点再提交阶段报告：用户手动暂停，以及开启预算暂停时的
	// 预算耗尽。暂停原因即停止原因，供恢复时判断是否需要追加额度。
	if report.StopReason == "user_paused" || (pauseOnBudget && report.StopReason == "budget_exhausted") {
		result, err := s.Store.PauseRunReport(ctx, runID, report.StopReason, out)
		if err != nil {
			return failResult(err.Error())
		}
		settled.Store(!result.Previous)
		return map[string]any{"type": "report.accepted", "paused": true, "previous": result.Previous}
	}
	status := "completed"
	var failure *string
	if report.StopReason != "model_concluded" {
		status = "failed"
		reason := report.StopReason
		failure = &reason
	}
	result, err := s.Store.FinishRunReport(ctx, runID, status, out, failure)
	if err != nil {
		return failResult(err.Error())
	}
	settled.Store(!result.Previous)
	return map[string]any{"type": "report.accepted", "previous": result.Previous}
}

func restoreCoverageFromReport(cov *tools.Coverage, report []byte) {
	if cov == nil || len(report) == 0 {
		return
	}
	var doc struct {
		Coverage struct {
			Files []struct {
				Path       string   `json:"path"`
				Ranges     [][2]int `json:"ranges"`
				TotalLines int      `json:"total_lines"`
			} `json:"files"`
		} `json:"coverage"`
	}
	if err := json.Unmarshal(report, &doc); err != nil {
		return
	}
	for _, f := range doc.Coverage.Files {
		if f.Path == "" || f.TotalLines <= 0 {
			continue
		}
		for _, r := range f.Ranges {
			if r[0] >= 1 && r[1] >= r[0] {
				cov.Record(f.Path, r[0], r[1], f.TotalLines)
			}
		}
	}
}

// injectRunCoverage 把单运行覆盖清单写进报告 coverage 字段：逐文件给出
// 角色、已读区间与未读原因，模型填写的 note 保留；files_read 概要
// 被逐文件清单取代。
func injectRunCoverage(report json.RawMessage, cov *tools.Coverage) (json.RawMessage, error) {
	var doc map[string]any
	if err := json.Unmarshal(report, &doc); err != nil {
		return nil, err
	}
	note := ""
	if old, ok := doc["coverage"].(map[string]any); ok {
		if n, ok := old["note"].(string); ok {
			note = n
		}
	}
	files := make([]map[string]any, 0)
	for _, f := range cov.Report() {
		entry := map[string]any{
			"path": f.Path, "role": f.Role.String(),
			"ranges": f.Ranges, "read_lines": f.ReadLines,
			"total_lines": f.TotalLines, "partial": f.Partial,
		}
		switch {
		case f.Role == tools.RoleDenied:
			entry["unread_reason"] = "用户禁止读取"
		case f.ReadLines == 0:
			entry["unread_reason"] = "未读取"
		}
		files = append(files, entry)
	}
	doc["coverage"] = map[string]any{"files": files, "note": note}
	return json.Marshal(doc)
}

func (s *Service) handleToolRequest(ctx context.Context, svc *tools.Service, snapshotDigest, runID string, runCov *tools.Coverage, msg map[string]json.RawMessage) map[string]any {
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
		// role/work_id 是读取归属（planner/worker/verifier 及其工作项），
		// 供「双方独立确认」核对取证来自独立复核会话。
		evidenceID, err := s.Store.RecordEvidence(ctx, runID, store.Evidence{
			SnapshotDigest: snapshotDigest,
			Path:           result.Path,
			StartLine:      result.Start,
			EndLine:        result.End,
			ContentSHA256:  result.SHA256,
			Role:           rawString(msg, "role"),
			WorkID:         rawString(msg, "work_id"),
		})
		if err != nil {
			return failResult(err.Error())
		}
		if runCov != nil {
			runCov.Record(result.Path, result.Start, result.End, result.TotalLines)
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "read",
			"path": result.Path, "start": result.Start, "end": result.End,
			"total_lines": result.TotalLines, "sha256": result.SHA256,
			"lines": result.Lines, "truncated": result.Truncated,
			"continue_line": result.ContinueLine, "role": result.Role.String(),
			"evidence_id": evidenceID}
	case "symbols":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
		var params struct {
			Path   string `json:"path"`
			Symbol string `json:"symbol"`
			Mode   string `json:"mode"`
			Limit  int    `json:"limit"`
		}
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad symbols params")
		}
		result, err := svc.Symbols(tools.SymbolsQuery{
			Path: params.Path, Symbol: params.Symbol, Mode: params.Mode, Limit: params.Limit,
		})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "symbols",
			"tool_version": result.ToolVersion, "items": result.Items,
			"ambiguous": result.Ambiguous, "truncated": result.Truncated,
			"skipped_denied": result.SkippedDenied, "unsupported_files": result.UnsupportedFiles}
	case "semgrep":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
		var params struct {
			Path  string `json:"path"`
			Limit int    `json:"limit"`
		}
		if err := json.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad semgrep params")
		}
		result, err := svc.Semgrep(ctx, tools.SemgrepOptions{Path: params.Path, Limit: params.Limit})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": result.Status != "failed", "tool": "semgrep",
			"status": result.Status, "error": result.Error,
			"tool_version": result.ToolVersion, "rules_version": result.RulesVersion,
			"rules_digest": result.RulesDigest, "scanned_files": result.ScannedFiles,
			"skipped_denied": result.SkippedDenied, "unsupported_files": result.UnsupportedFiles,
			"truncated": result.Truncated, "findings": result.Findings}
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

func newExecutorID() string {
	var b [16]byte
	if _, err := cryptorand.Read(b[:]); err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return hex.EncodeToString(b[:])
}
