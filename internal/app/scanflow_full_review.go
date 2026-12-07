package app

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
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
		return s.finalizeScanFlowReview(ctx, lease, details, run, effScope)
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
// 严禁包含 Worker 的 title/description/poc/impact/trace/verdict。
type scanFlowVerifyPayload struct {
	InvestigateKey   string             `json:"investigate_key"`
	CandidateIndex   int                `json:"candidate_index"`
	TargetLocation   scanFlowLocation   `json:"target_location"`
	RelatedLocations []scanFlowLocation `json:"related_locations,omitempty"`
}

type scanFlowVerifierVerdict struct {
	Decision string      `json:"decision"`
	Reason   string      `json:"reason"`
	Refs     []reportRef `json:"refs"`
}

type scanFlowVerifyResult struct {
	InvestigateKey string                   `json:"investigate_key"`
	CandidateIndex int                      `json:"candidate_index"`
	WorkKey        string                   `json:"work_key"`
	Verdict        *scanFlowVerifierVerdict `json:"verdict,omitempty"`
	StopReason     string                   `json:"stop_reason"`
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
	workKeyJSON, _ := json.Marshal(lease.WorkKey)
	verifierRoleJSON, _ := json.Marshal("verifier")

	host, err := workerhost.Start(ctx, cfg, executorID, lease.Run.ScanID, lease.SnapshotDigest, mode, run.ComposedGoal, lease.Run.RunID,
		func(msg map[string]jsonv1.RawMessage) map[string]any {
			switch rawString(msg, "type") {
			case "tool.request":
				msg["work_id"] = workKeyJSON
				if mode == "stage_verify" {
					msg["role"] = verifierRoleJSON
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
	ev, err := s.runStagePython(ctx, lease, details, run, effScope, config, "stage_plan", nil)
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
	items := make([]scanflow.Item, 0, len(handoffs))
	for i, h := range handoffs {
		key := fmt.Sprintf("I%d", i+1)
		h["work_id"] = key
		payload, err := json.Marshal(h)
		if err != nil {
			return scanflow.Execution{}, err
		}
		items = append(items, scanflow.Item{Key: key, Payload: payload})
	}
	result, err := json.Marshal(map[string]any{"investigations": len(items), "handoffs": handoffs})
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
		StopReason string          `json:"stop_reason"`
		Candidates []reportFinding `json:"candidates"`
	}
	if err := json.Unmarshal(reportRaw, &parsed); err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("decode investigate report: %w", err)}, nil
	}
	if parsed.StopReason != "model_concluded" {
		return scanflow.Execution{Failure: fmt.Errorf("investigate %s did not conclude: %s", lease.WorkKey, parsed.StopReason)}, nil
	}

	verifies := make([][]byte, 0, len(parsed.Candidates))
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
		vp := scanFlowVerifyPayload{
			InvestigateKey: lease.WorkKey,
			CandidateIndex: idx,
			TargetLocation: scanFlowLocation{Path: target.Path, Start: target.Start, End: target.End},
		}
		if run.BusinessContext != nil {
			vp.RelatedLocations = collectRelatedLocations(cand, vp.TargetLocation)
		}
		b, err := json.Marshal(vp)
		if err != nil {
			return scanflow.Execution{}, err
		}
		verifies = append(verifies, b)
	}
	return scanflow.Execution{
		Result: reportRaw,
		Next: func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandInvestigate(ctx, tx, lease.Run, lease.WorkKey, verifies)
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
	for _, row := range upstream {
		switch row.Kind {
		case "investigate":
			investigates = append(investigates, invDoc{workKey: row.Key, raw: row.Data})
		case "verify":
			var vr scanFlowVerifyResult
			if err := json.Unmarshal(row.Data, &vr); err != nil {
				return scanflow.Execution{Failure: fmt.Errorf("decode verify %s: %w", row.Key, err)}, nil
			}
			verdicts[fmt.Sprintf("%s#%d", vr.InvestigateKey, vr.CandidateIndex)] = vr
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
