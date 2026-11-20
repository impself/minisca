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
	"slices"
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

// materialsByteLimit 是单回合源码材料的 UTF-8 内容上限。Python 侧组装
// 时遵守，Go 入口兜底。
const materialsByteLimit = 150_000

// RunAgentRun 以 run 模式执行一次审查（与 HTTP 共用同一执行路径）；
// runID 必须已经存在于 review_runs。goal 是随 start 下发的完整执行
// 目标（由调用方组合任务原文、补充重点与技能指令）。任何阶段的失败
// （准备、启动、等待）都会补写 failed 终态后返回。
func (s *Service) RunAgentRun(ctx context.Context, pythonPath, workDir, taskID, goal string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string) (result *AgentCheckResult, runErr error) {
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
	return s.runWorker(ctx, pythonPath, workDir, taskID, goal, scope,
		startTimeout, requestTimeout, runID, gate)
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
		startTimeout, requestTimeout, "", gate)
}

func (s *Service) runWorker(ctx context.Context, pythonPath, workDir, taskID, goal string, scope tools.Scope, startTimeout, requestTimeout time.Duration, runID string, gate *modelgate.Service) (result *AgentCheckResult, runErr error) {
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
		svc, err = s.SourceTools(ctx, taskID, scope)
		if err != nil {
			return nil, err
		}
		defer svc.Close()
		if details.Task.SourceDigest != nil {
			snapshotDigest = *details.Task.SourceDigest
		}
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
		mode, goal, runID, s.checkHandler(ctx, svc, snapshotDigest, effScope, gate, taskID, runID))
	if err != nil {
		return nil, err
	}
	// 进程生命周期兜底：所有返回路径（含 handshake 直返）都先经过
	// Close，避免 Python 因 stdin 不关而滞留。
	defer func() { _ = host.Close() }()
	if mode == "handshake" {
		// 纯握手模式不产生 check.result 事件，握手完成即返回。
		return &AgentCheckResult{ExecutorID: executorID, Stderr: host.Stderr()}, nil
	}

	// 等待阶段的失败经命名返回值交 RunAgentRun 的 defer 统一补写终态。
	return s.waitWorker(ctx, host, executorID, runID)
}

// waitWorker 等待 Python 退出（run 模式）或探针结果（check 模式）。
func (s *Service) waitWorker(ctx context.Context, host *workerhost.Host, executorID, runID string) (*AgentCheckResult, error) {
	if runID != "" {
		// run 模式：Python 在终态事务后自然退出。异常退出（协议/崩溃）
		// 在此补写 failed 终态；补写与提示由数据库提交结果决定——守卫
		// 拒绝说明终态已由 report.submit 正常保存，写库失败必须如实上抛，
		// 否则 CLI 会宣称终态已保存。等待期限即会话上下文 deadline（预算
		// 模式约 20 分钟）；不设额外的固定超时——慢模型回复会先耗尽单轮
		// LLM 上限而不是这里。
		select {
		case exitErr := <-host.Done():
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
func (s *Service) checkHandler(ctx context.Context, svc *tools.Service, snapshotDigest string, effScope tools.Scope, gate *modelgate.Service, scanID, runID string) func(map[string]json.RawMessage) map[string]any {
	var runCov *tools.Coverage
	if svc != nil {
		runCov = svc.FreshCoverage()
	}
	return func(msg map[string]json.RawMessage) map[string]any {
		switch rawString(msg, "type") {
		case "model.request":
			return s.handleModelRequest(ctx, gate, scanID, runID, msg)
		case "checkpoint.save":
			return s.handleCheckpoint(ctx, scanID, runID, msg)
		case "round.report":
			return s.handleRoundReport(ctx, scanID, runID, msg)
		case "report.submit", "run.finish":
			return s.handleRunFinish(ctx, scanID, runID, effScope, runCov, msg)
		default:
			return s.handleToolRequest(ctx, svc, snapshotDigest, runID, runCov, msg)
		}
	}
}

// handleModelRequest 经统一准入处理模型请求。run 模式且平台持有发送
// 客户端时真实调用供应商：成功结算用量，发送失败保留未知编号不重发；
// 明确没有发送资格（未配置模型、无运行绑定）登记 denied，与"已发送但
// 结果未知"区分。
func (s *Service) handleModelRequest(ctx context.Context, gate *modelgate.Service, scanID, runID string, msg map[string]json.RawMessage) map[string]any {
	// purpose/instruction/materials 由 Python 放在消息顶层。材料内容按
	// UTF-8 字节数设上限，超限直接拒绝，不登记不发送。
	if len([]byte(rawString(msg, "materials"))) > materialsByteLimit {
		return failResult("materials_too_large")
	}
	decision, err := gate.Authorize(ctx, scanID, runID, rawString(msg, "request_id"), rawString(msg, "purpose"))
	if err != nil {
		reason := "send_failed"
		if errors.Is(err, modelgate.ErrDuplicateRequest) {
			reason = "duplicate"
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": reason,
			"error": err.Error(), "call_id": decision.CallID}
	}
	if runID == "" || s.LLM == nil {
		if err := gate.MarkDenied(ctx, decision.CallID); err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "no_grant",
			"error": "no send grant for this request", "call_id": decision.CallID}
	}
	reply, err := s.LLM.Review(ctx, rawString(msg, "instruction"), rawString(msg, "materials"))
	if err != nil {
		// 发送失败/结果未知：V1 不自动重发，原编号保留。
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
	for _, key := range []string{"actions", "usage", "error"} {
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
// open_items 只要求是对象列表，条目字段由 Python 侧入口校验。
func (s *Service) handleRunFinish(ctx context.Context, scanID, runID string, effScope tools.Scope, runCov *tools.Coverage, msg map[string]json.RawMessage) map[string]any {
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
	type finding struct {
		Location location    `json:"location"`
		Refs     []sourceRef `json:"refs"`
	}
	var report struct {
		FormatVersion string            `json:"format_version"`
		StopReason    string            `json:"stop_reason"`
		Candidates    []finding         `json:"candidates"`
		Excluded      []finding         `json:"excluded"`
		OpenItems     []json.RawMessage `json:"open_items"`
	}
	if err := json.Unmarshal(msg["report"], &report); err != nil ||
		report.FormatVersion != "1" || report.StopReason == "" ||
		report.Candidates == nil || report.Excluded == nil || report.OpenItems == nil {
		return failResult("report requires version 1, stop_reason and result lists")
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
			locationCovered := false
			for _, ref := range item.Refs {
				if ref.EvidenceID == "" || ref.Start < 1 || ref.End < ref.Start {
					return failResult(fmt.Sprintf("%s %d has an invalid source reference", group.name, i))
				}
				evidence, err := s.Store.GetEvidence(ctx, scanID, runID, ref.EvidenceID)
				if err != nil || evidence.Path != ref.Path || ref.Start < evidence.StartLine || ref.End > evidence.EndLine {
					return failResult(fmt.Sprintf("%s %d reference outside run evidence", group.name, i))
				}
				if group.locations && evidence.Path == item.Location.Path &&
					item.Location.Start >= evidence.StartLine && item.Location.End <= evidence.EndLine {
					locationCovered = true
				}
			}
			if group.locations && !locationCovered {
				return failResult(fmt.Sprintf("%s %d location not covered by referenced evidence", group.name, i))
			}
		}
	}
	status := "completed"
	var failure *string
	if report.StopReason != "model_concluded" {
		status = "failed"
		reason := report.StopReason
		failure = &reason
	}
	out := msg["report"]
	if runCov != nil {
		injected, err := injectRunCoverage(out, runCov)
		if err != nil {
			return failResult(err.Error())
		}
		out = injected
	}
	result, err := s.Store.FinishRunReport(ctx, runID, status, out, failure)
	if err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "report.accepted", "previous": result.Previous}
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
		evidenceID, err := s.Store.RecordEvidence(ctx, runID, store.Evidence{
			SnapshotDigest: snapshotDigest,
			Path:           result.Path,
			StartLine:      result.Start,
			EndLine:        result.End,
			ContentSHA256:  result.SHA256,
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
