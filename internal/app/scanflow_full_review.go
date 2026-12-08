package app

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

// ExecuteScanFlowWork 是常驻 Worker 的统一执行入口：
// 诊断探针与区间复核走既有 executeSourceCheck；完整审查运行按
// plan → investigate → verify → finalize 四阶段并行执行并汇总报告。
func (s *Service) ExecuteScanFlowWork(ctx context.Context, lease scanflow.Lease, config workerhost.Config) (scanflow.Execution, error) {
	run, err := s.Store.GetRun(ctx, lease.Run.ScanID, lease.Run.RunID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if run.Model == probeModel || run.Model == sourceReviewModel {
		return s.executeSourceCheck(ctx, lease, config, run)
	}
	if s.ForceGatewayLLM && s.LLM == nil {
		return scanflow.Execution{Failure: errors.New("worker is running in isolated no-llm mode and rejects model review runs")}, nil
	}

	details, err := s.TaskDetails(ctx, lease.Run.ScanID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	if details.Task.SourceDigest == nil || *details.Task.SourceDigest != lease.SnapshotDigest {
		return scanflow.Execution{Failure: errors.New("snapshot digest mismatch")}, nil
	}
	effScope := tools.Scope{
		Focus:    run.Focus,
		Analyze:  details.Task.AnalyzePaths,
		DenyRead: details.Task.DenyReadPaths,
	}

	switch lease.Kind {
	case "plan":
		return s.executeScanFlowPlan(ctx, lease, details, run, effScope, config)
	case "investigate":
		return s.executeScanFlowInvestigate(ctx, lease, details, run, effScope, config)
	case "verify":
		return s.executeScanFlowVerify(ctx, lease, details, run, effScope, config)
	case "finalize":
		return s.finalizeScanFlowReview(ctx, lease, details, run, effScope, config)
	default:
		return scanflow.Execution{Failure: fmt.Errorf("unknown scanflow stage %s", lease.Kind)}, nil
	}
}

type scanFlowLocation struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

// scanFlowVerifyPayload 是 investigate 传给 verify 的物理盲复核载荷：
// 严禁包含 Worker 的 title/description/poc/impact/trace/verdict，仅允许正则校验后的中立 check_focus（如 CWE-798）。
type scanFlowVerifyPayload struct {
	InvestigateKey   string             `json:"investigate_key"`
	CandidateIndex   int                `json:"candidate_index"`
	TargetLocation   scanFlowLocation   `json:"target_location"`
	RelatedLocations []scanFlowLocation `json:"related_locations,omitempty"`
	CheckFocus       string             `json:"check_focus,omitempty"`
}

type scanFlowBatchVerifyItem struct {
	CandidateID      string             `json:"candidate_id"`
	InvestigateKey   string             `json:"investigate_key"`
	CandidateIndex   int                `json:"candidate_index"`
	TargetLocation   scanFlowLocation   `json:"target_location"`
	RelatedLocations []scanFlowLocation `json:"related_locations,omitempty"`
	CheckFocus       string             `json:"check_focus,omitempty"`
}

type scanFlowBatchVerifyPayload struct {
	Batch    bool                      `json:"batch"`
	FilePath string                    `json:"file_path"`
	Items    []scanFlowBatchVerifyItem `json:"items"`
}

type scanFlowSpawnedSubtask struct {
	Title        string         `json:"title"`
	OpenQuestion string         `json:"open_question"`
	TargetPaths  []string       `json:"target_paths,omitempty"`
	Scope        map[string]any `json:"scope,omitempty"`
	ParentWorkID string         `json:"parent_work_id,omitempty"`
	Depth        int            `json:"depth"`
}

type scanFlowVerifierVerdict struct {
	Decision string      `json:"decision"`
	Reason   string      `json:"reason"`
	Refs     []reportRef `json:"refs"`
}

type scanFlowVerifyResult struct {
	Batch          bool                     `json:"batch,omitempty"`
	InvestigateKey string                   `json:"investigate_key,omitempty"`
	CandidateIndex int                      `json:"candidate_index,omitempty"`
	WorkKey        string                   `json:"work_key"`
	Verdict        *scanFlowVerifierVerdict `json:"verdict,omitempty"`
	Items          []scanFlowVerifyResult   `json:"items,omitempty"`
	StopReason     string                   `json:"stop_reason"`
}

var scanFlowCWERegex = regexp.MustCompile(`(?i)\bCWE-(\d{1,5})\b`)

func extractNeutralCheckFocus(cwe, title string) string {
	for _, raw := range []string{cwe, title} {
		if m := scanFlowCWERegex.FindStringSubmatch(raw); len(m) == 2 {
			return "CWE-" + m[1]
		}
	}
	return ""
}

type workStageGateway struct {
	service *Service
	lease   scanflow.Lease
	gate    *modelgate.Service
}

func (g *workStageGateway) authorize(ctx context.Context, scanID, runID, reqID, purpose string, inputTokens int, modelName, profileID string) (modelgate.Decision, error) {
	tx, err := g.service.Store.Pool().Begin(ctx)
	if err != nil {
		return modelgate.Decision{}, err
	}
	defer tx.Rollback(ctx)
	if err := scanflow.LockWorkClaim(ctx, tx, g.lease); err != nil {
		return modelgate.Decision{}, err
	}
	originalWorkID, err := store.OriginalWorkID(ctx, tx, runID, g.lease.WorkKey)
	if err != nil {
		return modelgate.Decision{}, err
	}
	requestPrefix := store.ScanFlowWorkRequestPrefix + originalWorkID + "/"
	// 阶段重试会产生新的通信编号，仍需核对同一工作项尚未确认结果的调用。
	var pendingCallID string
	err = tx.QueryRow(ctx, `SELECT call_id::text FROM model_calls
		WHERE run_id = $1::uuid AND starts_with(request_id, $2)
		  AND status IN ('authorized', 'sent', 'unknown')
		ORDER BY created_at, call_id LIMIT 1`, runID, requestPrefix).Scan(&pendingCallID)
	if err == nil {
		return modelgate.Decision{CallID: pendingCallID}, fmt.Errorf("模型调用 %s 结果未确认，禁止重发", pendingCallID)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return modelgate.Decision{}, fmt.Errorf("query unsettled model call: %w", err)
	}
	decision, err := g.gate.AuthorizeTx(ctx, tx, scanID, runID, requestPrefix+reqID, purpose, inputTokens, modelName, profileID)
	if err != nil {
		return decision, err
	}
	return decision, tx.Commit(ctx)
}

func (s *Service) runStagePython(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	baseCfg workerhost.Config,
	mode string,
	stagePayload jsonv1.RawMessage,
) (map[string]jsonv1.RawMessage, error) {
	// 各工作项独立打开只读工具且不写共享覆盖率文件，避免多 Worker 并发写竞争。
	source, err := openSourceTools(details, effScope, "")
	if err != nil {
		return nil, err
	}
	defer source.Close()

	cfg := baseCfg
	cfg.RequestTimeout = 0 // 真实模型多轮阶段由 ctx/租约控制，不设短超时。
	cfg.StagePayload = stagePayload
	if mode != "stage_verify" {
		cfg.PriorFindings = run.PriorFindings
	}
	if run.BusinessContext != nil {
		cfg.BusinessContext, err = json.Marshal(run.BusinessContext)
		if err != nil {
			return nil, err
		}
	}

	executorID := newExecutorID()
	gw := &workStageGateway{service: s, lease: lease, gate: modelgate.New(s.Store.Pool())}
	evidenceWorkKey := lease.WorkKey
	if mode == "stage_arbitrate" && len(stagePayload) > 0 {
		var meta struct {
			WorkID string `json:"work_id"`
		}
		if json.Unmarshal(stagePayload, &meta) == nil && meta.WorkID != "" {
			evidenceWorkKey = meta.WorkID
		}
	}
	workKeyJSON, _ := json.Marshal(evidenceWorkKey)
	verifierRoleJSON, _ := json.Marshal("verifier")
	arbiterRoleJSON, _ := json.Marshal("arbiter")

	host, err := workerhost.Start(ctx, cfg, executorID, lease.Run.ScanID, lease.SnapshotDigest, mode, run.ComposedGoal, lease.Run.RunID,
		func(msg map[string]jsonv1.RawMessage) map[string]any {
			switch rawString(msg, "type") {
			case "tool.request":
				msg["work_id"] = workKeyJSON
				if mode == "stage_verify" {
					msg["role"] = verifierRoleJSON
				} else if mode == "stage_arbitrate" {
					msg["role"] = arbiterRoleJSON
				}
				return s.handleToolRequest(ctx, source, lease.SnapshotDigest, lease.Run.RunID, nil, msg)
			case "model.request":
				return s.handleModelRequest(ctx, gw.gate, lease.Run.ScanID, lease.Run.RunID, executorID, msg, gw.authorize)
			case "round.report":
				msg["work_id"] = workKeyJSON
				return s.handleRoundReport(ctx, lease.Run.ScanID, lease.Run.RunID, msg)
			default:
				return failResult("unsupported stage request " + rawString(msg, "type"))
			}
		})
	if err != nil {
		return nil, err
	}
	defer host.Close()

	for {
		select {
		case ev := <-host.Events:
			if rawString(ev, "type") != "stage.result" {
				continue
			}
			_ = host.Close()
			if string(ev["ok"]) != "true" {
				return nil, errors.New(cmp.Or(rawString(ev, "error"), "stage execution failed"))
			}
			return ev, nil
		case err := <-host.Done():
			// 退出前再排空一次 Events，避免 stage.result 与进程退出竞态。
			select {
			case ev := <-host.Events:
				if rawString(ev, "type") == "stage.result" {
					if string(ev["ok"]) != "true" {
						return nil, errors.New(cmp.Or(rawString(ev, "error"), "stage execution failed"))
					}
					return ev, nil
				}
			default:
			}
			if err != nil {
				return nil, fmt.Errorf("stage python exited: %w; stderr: %q", err, host.Stderr())
			}
			return nil, fmt.Errorf("stage python exited without stage.result; stderr: %q", host.Stderr())
		case <-ctx.Done():
			_ = host.Kill()
			return nil, ctx.Err()
		}
	}
}

func (s *Service) executeScanFlowPlan(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
) (scanflow.Execution, error) {
	planCfg := config
	planCfg.EnableBusinessProfile = true
	ev, err := s.runStagePython(ctx, lease, details, run, effScope, planCfg, "stage_plan", nil)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	if len(ev["early_report"]) > 0 && string(ev["early_report"]) != "null" {
		var early struct {
			StopReason string `json:"stop_reason"`
		}
		_ = json.Unmarshal(ev["early_report"], &early)
		return scanflow.Execution{Failure: fmt.Errorf("planner stopped early: %s", cmp.Or(early.StopReason, "unknown"))}, nil
	}
	var handoffs []map[string]any
	if err := json.Unmarshal(ev["handoffs"], &handoffs); err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("decode planner handoffs: %w", err)}, nil
	}
	if len(handoffs) == 0 {
		handoffs = []map[string]any{{
			"run_id":        lease.Run.RunID,
			"work_id":       "I1",
			"snapshot_id":   lease.SnapshotDigest,
			"open_question": cmp.Or(run.ComposedGoal, "全面排查当前快照中的关键安全缺陷与跨文件保护缺失"),
		}}
	}
	var businessProfile any
	if rawBP := ev["business_profile"]; len(rawBP) > 0 && string(rawBP) != "null" {
		_ = json.Unmarshal(rawBP, &businessProfile)
	}
	items := make([]scanflow.Item, 0, len(handoffs))
	for i, h := range handoffs {
		key := fmt.Sprintf("I%d", i+1)
		h["work_id"] = key
		if businessProfile != nil {
			h["business_profile"] = businessProfile
		}
		payload, err := json.Marshal(h)
		if err != nil {
			return scanflow.Execution{}, err
		}
		items = append(items, scanflow.Item{Key: key, Payload: payload})
	}
	planOut := map[string]any{"investigations": len(items), "handoffs": handoffs}
	if businessProfile != nil {
		planOut["business_profile"] = businessProfile
	}
	result, err := json.Marshal(planOut)
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{
		Result: result,
		Next: func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandPlan(ctx, tx, lease.Run, items)
		},
	}, nil
}

func (s *Service) executeScanFlowInvestigate(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
) (scanflow.Execution, error) {
	ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_investigate", lease.Payload)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	reportRaw := ev["report"]
	var parsed struct {
		StopReason      string          `json:"stop_reason"`
		Candidates      []reportFinding `json:"candidates"`
		BusinessProfile any             `json:"business_profile"`
	}
	if err := json.Unmarshal(reportRaw, &parsed); err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("decode investigate report: %w", err)}, nil
	}
	if parsed.StopReason != "model_concluded" {
		return scanflow.Execution{Failure: fmt.Errorf("investigate %s did not conclude: %s", lease.WorkKey, parsed.StopReason)}, nil
	}

	// 同文件 >= 2 条候选按每批最多 6 条打包为同文件批量盲审项（VB-n），单候选文件保持独立复核项（V-Cn）。
	type indexedCand struct {
		idx     int
		target  scanFlowLocation
		related []scanFlowLocation
		focus   string
	}
	var pathOrder []string
	byPath := make(map[string][]indexedCand)
	for idx, cand := range parsed.Candidates {
		target := cand.Location
		if target.Path == "" && len(cand.Refs) > 0 {
			target = cand.Refs[0]
		}
		if target.Start < 1 {
			target.Start = 1
		}
		if target.End < target.Start {
			target.End = target.Start
		}
		loc := scanFlowLocation{Path: target.Path, Start: target.Start, End: target.End}
		entry := indexedCand{
			idx:     idx,
			target:  loc,
			related: collectRelatedLocations(cand, loc),
			focus:   extractNeutralCheckFocus(cand.CWE, cand.Title),
		}
		if _, seen := byPath[loc.Path]; !seen {
			pathOrder = append(pathOrder, loc.Path)
		}
		byPath[loc.Path] = append(byPath[loc.Path], entry)
	}

	verifyItems := make([]scanflow.Item, 0, len(parsed.Candidates))
	batchSeq := 0
	for _, fpath := range pathOrder {
		group := byPath[fpath]
		if fpath != "" && len(group) >= 2 {
			for off := 0; off < len(group); off += 6 {
				end := min(off+6, len(group))
				chunk := group[off:end]
				batchSeq++
				items := make([]scanFlowBatchVerifyItem, 0, len(chunk))
				for _, entry := range chunk {
					items = append(items, scanFlowBatchVerifyItem{
						CandidateID:      fmt.Sprintf("C%d", entry.idx+1),
						InvestigateKey:   lease.WorkKey,
						CandidateIndex:   entry.idx,
						TargetLocation:   entry.target,
						RelatedLocations: entry.related,
						CheckFocus:       entry.focus,
					})
				}
				bp := scanFlowBatchVerifyPayload{
					Batch:    true,
					FilePath: fpath,
					Items:    items,
				}
				b, err := json.Marshal(bp)
				if err != nil {
					return scanflow.Execution{}, err
				}
				verifyItems = append(verifyItems, scanflow.Item{
					Key:     fmt.Sprintf("%s/VB-%d", lease.WorkKey, batchSeq),
					Payload: b,
				})
			}
			continue
		}
		for _, entry := range group {
			vp := scanFlowVerifyPayload{
				InvestigateKey:   lease.WorkKey,
				CandidateIndex:   entry.idx,
				TargetLocation:   entry.target,
				RelatedLocations: entry.related,
				CheckFocus:       entry.focus,
			}
			b, err := json.Marshal(vp)
			if err != nil {
				return scanflow.Execution{}, err
			}
			verifyItems = append(verifyItems, scanflow.Item{
				Key:     fmt.Sprintf("%s/V-C%d", lease.WorkKey, entry.idx+1),
				Payload: b,
			})
		}
	}

	// 动态子任务：仅当父调查深度为 0 且 Python 返回合法 spawned_subtasks 时原子创建子 investigate 工作项（最多 3 条）。
	var parentMeta struct {
		Depth int `json:"depth"`
	}
	_ = json.Unmarshal(lease.Payload, &parentMeta)
	var subtaskItems []scanflow.Item
	if parentMeta.Depth == 0 && len(ev["spawned_subtasks"]) > 0 && string(ev["spawned_subtasks"]) != "null" {
		var rawSubs []scanFlowSpawnedSubtask
		if json.Unmarshal(ev["spawned_subtasks"], &rawSubs) == nil {
			for i, sub := range rawSubs {
				if i >= 3 || strings.TrimSpace(sub.Title) == "" {
					continue
				}
				subKey := fmt.Sprintf("%s/S%d", lease.WorkKey, i+1)
				subPayload := map[string]any{
					"run_id":         lease.Run.RunID,
					"work_id":        subKey,
					"parent_work_id": lease.WorkKey,
					"snapshot_id":    lease.SnapshotDigest,
					"depth":          1,
					"title":          sub.Title,
					"open_question":  cmp.Or(strings.TrimSpace(sub.OpenQuestion), strings.TrimSpace(sub.Title)),
				}
				if len(sub.Scope) > 0 {
					subPayload["scope"] = sub.Scope
				} else if len(sub.TargetPaths) > 0 {
					subPayload["scope"] = map[string]any{"focus_files": sub.TargetPaths}
				}
				if parsed.BusinessProfile != nil {
					subPayload["business_profile"] = parsed.BusinessProfile
				}
				b, err := json.Marshal(subPayload)
				if err != nil {
					return scanflow.Execution{}, err
				}
				subtaskItems = append(subtaskItems, scanflow.Item{Key: subKey, Payload: b})
			}
		}
	}

	return scanflow.Execution{
		Result: reportRaw,
		Next: func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandInvestigateWithSubtasks(ctx, tx, lease.Run, lease.WorkKey, verifyItems, subtaskItems)
		},
	}, nil
}

func collectRelatedLocations(cand reportFinding, target scanFlowLocation) []scanFlowLocation {
	seen := map[scanFlowLocation]struct{}{target: {}}
	var out []scanFlowLocation
	add := func(ref reportRef) {
		if ref.Path == "" || ref.Start < 1 || ref.End < ref.Start {
			return
		}
		loc := scanFlowLocation{Path: ref.Path, Start: ref.Start, End: ref.End}
		if _, exists := seen[loc]; exists {
			return
		}
		seen[loc] = struct{}{}
		out = append(out, loc)
	}
	for _, ref := range cand.Refs {
		add(ref)
	}
	for _, step := range cand.TraceSteps {
		add(step.reportRef)
	}
	slices.SortFunc(out, func(a, b scanFlowLocation) int {
		if c := strings.Compare(a.Path, b.Path); c != 0 {
			return c
		}
		if a.Start != b.Start {
			return a.Start - b.Start
		}
		return a.End - b.End
	})
	return out
}

func (s *Service) executeScanFlowVerify(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
) (scanflow.Execution, error) {
	var batchProbe scanFlowBatchVerifyPayload
	if json.Unmarshal(lease.Payload, &batchProbe) == nil && batchProbe.Batch && batchProbe.FilePath != "" && len(batchProbe.Items) > 0 {
		return s.executeScanFlowBatchVerify(ctx, lease, details, run, effScope, config, batchProbe)
	}

	var vp scanFlowVerifyPayload
	if err := json.Unmarshal(lease.Payload, &vp); err != nil || vp.TargetLocation.Path == "" {
		return scanflow.Execution{Failure: errors.New("invalid verify stage payload")}, nil
	}
	neutralQ := fmt.Sprintf("请独立审查快照内 %s:%d-%d 及其关联调用方与保护措施，判断该位置是否存在成立的安全漏洞、已有可靠保护措施，或证据不足以定论。",
		vp.TargetLocation.Path, vp.TargetLocation.Start, vp.TargetLocation.End)
	blind := map[string]any{
		"work_id":           lease.WorkKey,
		"snapshot_id":       lease.SnapshotDigest,
		"goal":              cmp.Or(run.ComposedGoal, "通用源码安全复核"),
		"scope":             map[string]any{"analyze": effScope.Analyze, "deny_read": effScope.DenyRead},
		"target_location":   vp.TargetLocation,
		"related_locations": vp.RelatedLocations,
		"open_question":     neutralQ,
	}
	if vp.CheckFocus != "" {
		blind["check_focus"] = vp.CheckFocus
	}
	if run.BusinessContext != nil {
		blind["business_rules"] = run.BusinessContext.Rules
	}
	blindRaw, err := json.Marshal(blind)
	if err != nil {
		return scanflow.Execution{}, err
	}

	ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_verify", blindRaw)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	var verdict *scanFlowVerifierVerdict
	if len(ev["verdict"]) > 0 && string(ev["verdict"]) != "null" {
		var v scanFlowVerifierVerdict
		if err := json.Unmarshal(ev["verdict"], &v); err != nil {
			return scanflow.Execution{Failure: fmt.Errorf("decode verifier verdict: %w", err)}, nil
		}
		verdict = &v
	}
	res := scanFlowVerifyResult{
		InvestigateKey: vp.InvestigateKey,
		CandidateIndex: vp.CandidateIndex,
		WorkKey:        lease.WorkKey,
		Verdict:        verdict,
		StopReason:     rawString(ev, "stop_reason"),
	}
	resRaw, err := json.Marshal(res)
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{
		Result: resRaw,
		Next: func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
		},
	}, nil
}

func (s *Service) executeScanFlowBatchVerify(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
	bp scanFlowBatchVerifyPayload,
) (scanflow.Execution, error) {
	stageItems := make([]map[string]any, 0, len(bp.Items))
	for _, it := range bp.Items {
		item := map[string]any{
			"candidate_id":      it.CandidateID,
			"target_location":   it.TargetLocation,
			"related_locations": it.RelatedLocations,
		}
		if it.CheckFocus != "" {
			item["check_focus"] = it.CheckFocus
		}
		stageItems = append(stageItems, item)
	}
	stagePayload := map[string]any{
		"work_id":         lease.WorkKey,
		"snapshot_id":     lease.SnapshotDigest,
		"file_path":       bp.FilePath,
		"goal":            cmp.Or(run.ComposedGoal, "通用源码安全复核"),
		"scope":           map[string]any{"analyze": effScope.Analyze, "deny_read": effScope.DenyRead},
		"preload_targets": true,
		"items":           stageItems,
	}
	if run.BusinessContext != nil {
		stagePayload["business_rules"] = run.BusinessContext.Rules
	}
	rawPayload, err := json.Marshal(stagePayload)
	if err != nil {
		return scanflow.Execution{}, err
	}
	ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_verify", rawPayload)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	verdictMap := make(map[string]scanFlowVerifierVerdict)
	if len(ev["verdicts"]) > 0 && string(ev["verdicts"]) != "null" {
		if err := json.Unmarshal(ev["verdicts"], &verdictMap); err != nil {
			return scanflow.Execution{Failure: fmt.Errorf("decode batch verifier verdicts: %w", err)}, nil
		}
	}
	stopReason := rawString(ev, "stop_reason")
	outItems := make([]scanFlowVerifyResult, 0, len(bp.Items))
	for _, it := range bp.Items {
		var vPtr *scanFlowVerifierVerdict
		if v, ok := verdictMap[it.CandidateID]; ok {
			vCopy := v
			vPtr = &vCopy
		}
		outItems = append(outItems, scanFlowVerifyResult{
			InvestigateKey: it.InvestigateKey,
			CandidateIndex: it.CandidateIndex,
			WorkKey:        lease.WorkKey,
			Verdict:        vPtr,
			StopReason:     stopReason,
		})
	}
	res := scanFlowVerifyResult{
		Batch:      true,
		WorkKey:    lease.WorkKey,
		Items:      outItems,
		StopReason: stopReason,
	}
	resRaw, err := json.Marshal(res)
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{
		Result: resRaw,
		Next: func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
		},
	}, nil
}

// finishRunCompleted 以 completed 终态保存报告，供 finalize 阶段的 Next 闭包使用。
func finishRunCompleted(runID string, result []byte) func(context.Context, pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.FinishRunReportTx(ctx, tx, runID, "completed", result, nil)
		return err
	}
}

func (s *Service) finalizeScanFlowReview(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
) (scanflow.Execution, error) {
	upstream, err := s.Store.UpstreamResults(ctx, lease.WorkID)
	if err != nil {
		return scanflow.Execution{}, err
	}

	type invDoc struct {
		workKey string
		raw     []byte
	}
	var investigates []invDoc
	verdicts := make(map[string]scanFlowVerifyResult)
	var businessProfile any
	for _, row := range upstream {
		switch row.Kind {
		case "investigate":
			investigates = append(investigates, invDoc{workKey: row.Key, raw: row.Data})
		case "verify":
			var vr scanFlowVerifyResult
			if err := json.Unmarshal(row.Data, &vr); err != nil {
				return scanflow.Execution{Failure: fmt.Errorf("decode verify %s: %w", row.Key, err)}, nil
			}
			if vr.Batch && len(vr.Items) > 0 {
				for _, item := range vr.Items {
					if item.WorkKey == "" {
						item.WorkKey = vr.WorkKey
					}
					verdicts[fmt.Sprintf("%s#%d", item.InvestigateKey, item.CandidateIndex)] = item
				}
			} else {
				verdicts[fmt.Sprintf("%s#%d", vr.InvestigateKey, vr.CandidateIndex)] = vr
			}
		}
	}
	for _, inv := range investigates {
		if businessProfile != nil {
			break
		}
		var doc struct {
			BusinessProfile any `json:"business_profile"`
		}
		if json.Unmarshal(inv.raw, &doc) == nil && doc.BusinessProfile != nil {
			businessProfile = doc.BusinessProfile
		}
	}

	candidates := make([]map[string]any, 0)
	excluded := make([]map[string]any, 0)
	openItems := make([]map[string]any, 0)
	omittedRefs := make([]map[string]any, 0)
	var notes []string
	seenCand := make(map[string]struct{})
	seenExcl := make(map[string]struct{})
	seenOpen := make(map[string]struct{})

	for _, inv := range investigates {
		var partial struct {
			Candidates  []map[string]any `json:"candidates"`
			Excluded    []map[string]any `json:"excluded"`
			OpenItems   []map[string]any `json:"open_items"`
			OmittedRefs []map[string]any `json:"omitted_refs"`
			Coverage    struct {
				Note string `json:"note"`
			} `json:"coverage"`
		}
		if err := json.Unmarshal(inv.raw, &partial); err != nil {
			return scanflow.Execution{Failure: fmt.Errorf("decode investigate %s: %w", inv.workKey, err)}, nil
		}
		if n := strings.TrimSpace(partial.Coverage.Note); n != "" {
			notes = append(notes, fmt.Sprintf("[%s] %s", inv.workKey, n))
		}
		for _, ref := range partial.OmittedRefs {
			ref["work_id"] = inv.workKey
			omittedRefs = append(omittedRefs, ref)
		}
		for idx, c := range partial.Candidates {
			vr, hasV := verdicts[fmt.Sprintf("%s#%d", inv.workKey, idx)]
			c["verification_review"] = buildVerificationReview(hasV, vr)
			if _, hasSrc := c["source_work_id"]; !hasSrc {
				c["source_work_id"] = inv.workKey
			}
			dedupKey := findingDedupKey(c)
			if _, exists := seenCand[dedupKey]; exists {
				continue
			}
			seenCand[dedupKey] = struct{}{}
			candidates = append(candidates, c)
		}
		for _, e := range partial.Excluded {
			dedupKey := findingDedupKey(e)
			if _, exists := seenExcl[dedupKey]; exists {
				continue
			}
			seenExcl[dedupKey] = struct{}{}
			excluded = append(excluded, e)
		}
		for _, o := range partial.OpenItems {
			dedupKey := fmt.Sprintf("%v|%v", o["kind"], o["detail"])
			if _, exists := seenOpen[dedupKey]; exists {
				continue
			}
			seenOpen[dedupKey] = struct{}{}
			openItems = append(openItems, o)
		}
	}

	if config.PythonPath != "" {
		candidates, excluded, openItems = s.arbitrateDisputedCandidates(ctx, lease, details, run, effScope, config, candidates, excluded, openItems)
	}

	mergedObj := map[string]any{
		"format_version": "2",
		"stop_reason":    "model_concluded",
		"candidates":     candidates,
		"excluded":       excluded,
		"open_items":     openItems,
		"omitted_refs":   omittedRefs,
		"coverage": map[string]any{
			"note": strings.Join(notes, "；"),
		},
	}
	if businessProfile != nil {
		mergedObj["business_profile"] = businessProfile
	}
	if config.PythonPath != "" && len(candidates) >= 2 {
		if synthObj := s.synthesizeScanFlowReport(ctx, lease, details, run, effScope, config, mergedObj); synthObj != nil {
			mergedObj = synthObj
		}
	}
	mergedRaw, err := json.Marshal(mergedObj)
	if err != nil {
		return scanflow.Execution{}, err
	}

	var parsed struct {
		Candidates []reportFinding  `json:"candidates"`
		Excluded   []reportFinding  `json:"excluded"`
		OpenItems  []reportOpenItem `json:"open_items"`
	}
	if err := json.Unmarshal(mergedRaw, &parsed); err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	if err := s.validateReportEvidence(ctx, lease.Run.ScanID, lease.Run.RunID, effScope, parsed.Candidates, parsed.Excluded, parsed.OpenItems); err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("validate merged report: %w", err)}, nil
	}

	// 从数据库 run_evidence 确定性重建覆盖率并附加攻击面核对，不依赖本地文件。
	source, err := openSourceTools(details, effScope, "")
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	defer source.Close()

	paths := make([]string, 0, len(details.Files))
	for _, f := range details.Files {
		paths = append(paths, f.Path)
	}
	cov := tools.NewCoverage(paths, effScope)
	evRows, err := s.Store.ListRunEvidence(ctx, lease.Run.ScanID, lease.Run.RunID)
	if err != nil {
		return scanflow.Execution{}, err
	}
	totalLinesCache := make(map[string]int)
	for _, ev := range evRows {
		total, ok := totalLinesCache[ev.Path]
		if !ok {
			if r, rerr := source.Read(ev.Path, 1, 1); rerr == nil {
				total = r.TotalLines
			}
			totalLinesCache[ev.Path] = total
		}
		cov.Record(ev.Path, ev.StartLine, ev.EndLine, total)
	}
	surface, err := source.AttackSurface(ctx, tools.AttackSurfaceQuery{})
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	sourceState := &runSourceState{coverage: cov, surface: &surface}
	finalRaw, err := sourceState.attach(mergedRaw, "2", parsed.Candidates, parsed.Excluded)
	if err != nil {
		return scanflow.Execution{Failure: err}, nil
	}
	return scanflow.Execution{
		Result: finalRaw,
		Next:   finishRunCompleted(lease.Run.RunID, finalRaw),
	}, nil
}

var missingExternalHints = []string{
	"快照外", "不在快照", "快照内无法", "快照无", "未提供外部",
	"外部配置", "部署配置", "运行环境", "out of snapshot", "deployment config",
}

func isMissingExternalEvidence(vr map[string]any) bool {
	if fmt.Sprint(vr["verifier_verdict"]) != "insufficient" {
		return false
	}
	reason := strings.ToLower(fmt.Sprint(vr["reason"]))
	for _, tok := range missingExternalHints {
		if strings.Contains(reason, tok) {
			return true
		}
	}
	return false
}

// arbitrateDisputedCandidates 在 ScanFlow 汇总前对存在分歧的候选按需触发聚焦仲裁：
// uphold 升级为 arbitrated_confirmed，reject 移出 candidates 转入 excluded 保留反证，
// 缺失快照外配置导致的 insufficient 跳过仲裁并记入 open_items，
// uncertain 或调用失败则保持原 disputed 状态，不阻断整次报告汇总。
func (s *Service) arbitrateDisputedCandidates(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
	candidates []map[string]any,
	excluded []map[string]any,
	openItems []map[string]any,
) ([]map[string]any, []map[string]any, []map[string]any) {
	kept := make([]map[string]any, 0, len(candidates))
	for idx, cand := range candidates {
		vr, _ := cand["verification_review"].(map[string]any)
		if vr == nil || vr["status"] != "disputed" {
			kept = append(kept, cand)
			continue
		}
		if isMissingExternalEvidence(vr) {
			vr["arbiter_verdict"] = "skipped_missing_external_config"
			vr["arbiter_reason"] = "复核已明确指出缺少快照外配置/运行环境信息，无需追加仲裁"
			openItems = append(openItems, map[string]any{
				"kind":   "open",
				"detail": fmt.Sprintf("候选「%v」缺少快照外配置/运行环境依据（%v），已跳过仲裁并保留待核查", cand["title"], vr["reason"]),
			})
			kept = append(kept, cand)
			continue
		}
		rawFinding, err := json.Marshal(cand)
		if err != nil {
			kept = append(kept, cand)
			continue
		}
		var finding reportFinding
		if err := json.Unmarshal(rawFinding, &finding); err != nil || finding.Location.Path == "" {
			kept = append(kept, cand)
			continue
		}
		loc := scanFlowLocation{Path: finding.Location.Path, Start: finding.Location.Start, End: finding.Location.End}
		arbWorkKey := fmt.Sprintf("%s/A-%d", lease.WorkKey, idx+1)
		arbPayload := map[string]any{
			"work_id":           arbWorkKey,
			"snapshot_id":       lease.SnapshotDigest,
			"goal":              cmp.Or(run.ComposedGoal, "安全审计争议仲裁"),
			"scope":             map[string]any{"analyze": effScope.Analyze, "deny_read": effScope.DenyRead},
			"target_location":   loc,
			"related_locations": collectRelatedLocations(finding, loc),
			"worker_claim": map[string]any{
				"title":       cand["title"],
				"cwe":         cand["cwe"],
				"description": cand["description"],
				"trace":       cand["trace"],
			},
			"verifier_dissent": map[string]any{
				"verdict": vr["verifier_verdict"],
				"reason":  vr["reason"],
			},
		}
		if run.BusinessContext != nil {
			arbPayload["business_rules"] = run.BusinessContext.Rules
		}
		payloadRaw, err := json.Marshal(arbPayload)
		if err != nil {
			kept = append(kept, cand)
			continue
		}
		ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_arbitrate", payloadRaw)
		if err != nil || len(ev["arbitration"]) == 0 || string(ev["arbitration"]) == "null" {
			kept = append(kept, cand)
			continue
		}
		var arb scanFlowVerifierVerdict
		if err := json.Unmarshal(ev["arbitration"], &arb); err != nil {
			kept = append(kept, cand)
			continue
		}
		if arb.Decision == "uphold" {
			if err := validateIndependentCoverage(finding, arb.Refs, "arbiter", true, run.BusinessContext != nil); err != nil {
				arb.Decision = "uncertain"
				arb.Reason = "仲裁缺少独立引用：" + err.Error()
			}
		}
		switch arb.Decision {
		case "uphold":
			vr["status"] = "arbitrated_confirmed"
			vr["arbiter_verdict"] = "uphold"
			vr["arbiter_work_id"] = arbWorkKey
			vr["arbiter_reason"] = arb.Reason
			vr["arbiter_refs"] = arb.Refs
			kept = append(kept, cand)
		case "reject":
			refs, _ := cand["refs"].([]any)
			for _, ref := range arb.Refs {
				refs = append(refs, map[string]any{
					"path": ref.Path, "start": ref.Start, "end": ref.End, "evidence_id": ref.EvidenceID,
				})
			}
			excl := map[string]any{
				"title":  cand["title"],
				"reason": "争议仲裁排除：" + arb.Reason,
				"refs":   refs,
			}
			if ruleIDs, ok := cand["rule_ids"]; ok {
				excl["rule_ids"] = ruleIDs
			}
			excluded = append(excluded, excl)
		default:
			vr["arbiter_verdict"] = "uncertain"
			vr["arbiter_work_id"] = arbWorkKey
			vr["arbiter_reason"] = arb.Reason
			vr["arbiter_refs"] = arb.Refs
			kept = append(kept, cand)
		}
	}
	return kept, excluded, openItems
}

// synthesizeScanFlowReport 在 ScanFlow 汇总前调用 Synthesizer 对已确认候选做语义去重归并（保留 merged_from）
// 并基于源码证据识别组合攻击链（无因果链时返回空数组）；调用失败时平滑回退原报告，不阻断落库。
func (s *Service) synthesizeScanFlowReport(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
	mergedObj map[string]any,
) map[string]any {
	payloadRaw, err := json.Marshal(map[string]any{
		"goal":   cmp.Or(run.ComposedGoal, "汇总去重与组合攻击链分析"),
		"report": mergedObj,
	})
	if err != nil {
		return nil
	}
	ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_synthesize", payloadRaw)
	if err != nil || len(ev["report"]) == 0 || string(ev["report"]) == "null" {
		return nil
	}
	var updated map[string]any
	if err := json.Unmarshal(ev["report"], &updated); err != nil {
		return nil
	}
	if _, ok := updated["candidates"]; !ok {
		return nil
	}
	return updated
}

func buildVerificationReview(has bool, vr scanFlowVerifyResult) map[string]any {
	if !has || vr.Verdict == nil {
		reason := "未取得独立复核结果"
		if has && vr.StopReason != "" {
			reason = fmt.Sprintf("未完成独立复核（%s）", vr.StopReason)
		}
		return map[string]any{
			"status":           "unverified",
			"worker_verdict":   "candidate",
			"verifier_verdict": "none",
			"work_id":          vr.WorkKey,
			"reason":           reason,
			"verifier_refs":    []any{},
		}
	}
	decision := vr.Verdict.Decision
	status := "unverified"
	switch decision {
	case "support":
		status = "confirmed_both"
	case "exclude", "insufficient":
		status = "disputed"
	default:
		decision = "none"
	}
	refs := vr.Verdict.Refs
	if refs == nil {
		refs = []reportRef{}
	}
	return map[string]any{
		"status":           status,
		"worker_verdict":   "candidate",
		"verifier_verdict": decision,
		"work_id":          vr.WorkKey,
		"reason":           cmp.Or(vr.Verdict.Reason, "已完成独立源码核对"),
		"verifier_refs":    refs,
	}
}

func findingDedupKey(item map[string]any) string {
	loc, _ := item["location"].(map[string]any)
	if loc == nil {
		if refs, ok := item["refs"].([]any); ok && len(refs) > 0 {
			loc, _ = refs[0].(map[string]any)
		}
	}
	return fmt.Sprintf("%v|%v|%v|%v", loc["path"], loc["start"], loc["end"], item["title"])
}

// StartScanFlowReview 在同一事务内创建运行与初始 plan 工作项，由 Redis/Worker 队列异步并行执行。
func (s *Service) StartScanFlowReview(ctx context.Context, input store.ReviewRunInput) (string, error) {
	tx, err := s.Store.Pool().Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	runID, err := store.StartReviewTx(ctx, tx, input)
	if err != nil {
		return "", err
	}
	if err := scanflow.EnqueuePlan(ctx, tx, scanflow.Run{
		ScanID:     input.TaskID,
		RunID:      runID,
		Generation: 1,
	}, []byte(`{}`)); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return runID, nil
}

// StartScanFlowDispatcher 在 serve 启用 ScanFlow 模式时负责即时排空 Outbox 到 Redis，
// 使网页提交的新运行与恢复代次无需等待 Worker 5 秒补偿周期。
func StartScanFlowDispatcher(ctx context.Context, d *scanflow.Dispatcher) {
	go func() {
		_ = d.Run(ctx, 250*time.Millisecond)
	}()
}
