package app

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

// finishRunCompleted 以 completed 终态保存报告，供 finalize 阶段的 Next 闭包使用。
func finishRunCompleted(runID string, result []byte) func(context.Context, pgx.Tx) error {
	return func(ctx context.Context, tx pgx.Tx) error {
		_, err := store.FinishRunReportTx(ctx, tx, runID, "completed", result, nil)
		return err
	}
}

// mergedReport 是终稿校验与覆盖率重建共同依赖的报告部分。
type mergedReport struct {
	Candidates []reportFinding  `json:"candidates"`
	Excluded   []reportFinding  `json:"excluded"`
	OpenItems  []reportOpenItem `json:"open_items"`
}

// checkMergedReport 序列化汇总报告，并校验其中全部源码引用与业务规则引用。
func (s *Service) checkMergedReport(ctx context.Context, lease scanflow.Lease, scope tools.Scope, obj map[string]any) ([]byte, mergedReport, error) {
	raw, err := json.Marshal(obj)
	if err != nil {
		return nil, mergedReport{}, err
	}
	var parsed mergedReport
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, mergedReport{}, err
	}
	if err := s.validateReportEvidence(ctx, lease.Run.ScanID, lease.Run.RunID, scope, parsed.Candidates, parsed.Excluded, parsed.OpenItems); err != nil {
		return nil, mergedReport{}, err
	}
	return raw, parsed, nil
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
	var expansions []gitHubScopeExpansion
	var rechecks []gitHubFindingReview
	verdicts := make(map[string]scanFlowVerifyResult)
	var businessProfile any
	for _, row := range upstream {
		switch row.Kind {
		case "investigate":
			investigates = append(investigates, invDoc{workKey: row.Key, raw: row.Data})
			if len(row.ScopeExpansion) > 0 {
				var expansion gitHubScopeExpansion
				if err := json.Unmarshal(row.ScopeExpansion, &expansion); err != nil {
					return scanflow.Execution{Failure: fmt.Errorf("decode expanded scope %s: %w", row.Key, err)}, nil
				}
				expansions = append(expansions, expansion)
				effScope.Analyze = slices.Concat(effScope.Analyze, expansion.Paths)
			}
		case "verify":
			var vr scanFlowVerifyResult
			if err := json.Unmarshal(row.Data, &vr); err != nil {
				return scanflow.Execution{Failure: fmt.Errorf("decode verify %s: %w", row.Key, err)}, nil
			}
			if vr.PriorFinding != nil {
				rechecks = append(rechecks, *vr.PriorFinding)
				continue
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
	details.Task.AnalyzePaths = effScope.Analyze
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

	// PipelineMode == "verify" 仅执行独立复核，跳过争议仲裁与汇总去重阶段。
	enablePostVerifyStages := config.PythonPath != "" && config.PipelineMode != "verify"
	if enablePostVerifyStages {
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
	if isUnchangedGitHubReview(details, run) {
		mergedObj["stop_reason"] = "source_unchanged"
		mergedObj["coverage"] = map[string]any{"note": "源码快照与上一版完全一致，本轮未运行模型审查。请查看基准报告。"}
	}
	if businessProfile != nil {
		mergedObj["business_profile"] = businessProfile
	}
	mergedRaw, parsed, err := s.checkMergedReport(ctx, lease, effScope, mergedObj)
	if err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("validate merged report: %w", err)}, nil
	}
	if enablePostVerifyStages && len(candidates) >= 2 {
		if synthObj := s.synthesizeScanFlowReport(ctx, lease, details, run, effScope, config, mergedObj); synthObj != nil {
			// 归并把重复候选的引用并入保留项，独立复核凭证不一定覆盖这些引用。
			// 归并稿通不过校验时保留归并前的报告，两条候选各自保留独立取证结果。
			if raw, merged, serr := s.checkMergedReport(ctx, lease, effScope, synthObj); serr == nil {
				mergedRaw, parsed = raw, merged
			}
		}
	}
	if len(expansions) > 0 || len(rechecks) > 0 {
		var doc map[string]any
		if err := json.Unmarshal(mergedRaw, &doc); err != nil {
			return scanflow.Execution{Failure: err}, nil
		}
		if len(expansions) > 0 {
			doc["scope_expansions"] = expansions
		}
		if len(rechecks) > 0 {
			doc["prior_findings_review"] = rechecks
		}
		mergedRaw, err = json.Marshal(doc)
		if err != nil {
			return scanflow.Execution{Failure: err}, nil
		}
	}

	// 从数据库 run_evidence 确定性重建覆盖率并附加攻击面核对，不依赖本地文件。
	source, err := s.openSourceTools(details, effScope, "")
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
			if n, lerr := source.LineCount(ev.Path); lerr == nil {
				total = n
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
