package app

import (
	"cmp"
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"fmt"
	"strings"
	"sync"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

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

const maxArbitrationConcurrency = 4

type arbitrationStageRunner func(ctx context.Context, subKey string, payloadRaw jsonv1.RawMessage) (map[string]jsonv1.RawMessage, error)

// arbitrateDisputedCandidates 在 ScanFlow 汇总前对存在分歧的候选按有界并发触发聚焦仲裁：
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
	return arbitrateDisputedCandidatesWith(
		ctx, lease, run, effScope, candidates, excluded, openItems, maxArbitrationConcurrency,
		func(callCtx context.Context, subKey string, payloadRaw jsonv1.RawMessage) (map[string]jsonv1.RawMessage, error) {
			return s.runStagePythonSub(callCtx, lease, details, run, effScope, config, "stage_arbitrate", subKey, payloadRaw)
		},
	)
}

func arbitrateDisputedCandidatesWith(
	ctx context.Context,
	lease scanflow.Lease,
	run store.Run,
	effScope tools.Scope,
	candidates []map[string]any,
	excluded []map[string]any,
	openItems []map[string]any,
	maxWorkers int,
	exec arbitrationStageRunner,
) ([]map[string]any, []map[string]any, []map[string]any) {
	type arbJob struct {
		idx        int
		finding    reportFinding
		arbWorkKey string
		subKey     string
		payloadRaw jsonv1.RawMessage
	}
	type arbResult struct {
		arb   *scanFlowVerifierVerdict
		valid bool
	}

	var jobs []arbJob
	skippedMissing := make([]bool, len(candidates))

	for idx, cand := range candidates {
		vr, _ := cand["verification_review"].(map[string]any)
		if vr == nil || vr["status"] != "disputed" {
			continue
		}
		if isMissingExternalEvidence(vr) {
			skippedMissing[idx] = true
			continue
		}
		rawFinding, err := json.Marshal(cand)
		if err != nil {
			continue
		}
		var finding reportFinding
		if err := json.Unmarshal(rawFinding, &finding); err != nil || finding.Location.Path == "" {
			continue
		}
		loc := scanFlowLocation{Path: finding.Location.Path, Start: finding.Location.Start, End: finding.Location.End}
		subKey := fmt.Sprintf("A-%d", idx+1)
		arbWorkKey := fmt.Sprintf("%s/%s", lease.WorkKey, subKey)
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
			continue
		}
		jobs = append(jobs, arbJob{
			idx:        idx,
			finding:    finding,
			arbWorkKey: arbWorkKey,
			subKey:     subKey,
			payloadRaw: payloadRaw,
		})
	}

	results := make([]arbResult, len(candidates))
	runJob := func(job arbJob) {
		ev, err := exec(ctx, job.subKey, job.payloadRaw)
		if err != nil || len(ev["arbitration"]) == 0 || string(ev["arbitration"]) == "null" {
			return
		}
		var arb scanFlowVerifierVerdict
		if err := json.Unmarshal(ev["arbitration"], &arb); err != nil {
			return
		}
		if arb.Decision == "uphold" {
			if err := validateIndependentCoverage(job.finding, arb.Refs, "arbiter", true, run.BusinessContext != nil); err != nil {
				arb.Decision = "uncertain"
				arb.Reason = "仲裁缺少独立引用：" + err.Error()
			}
		}
		results[job.idx] = arbResult{arb: &arb, valid: true}
	}

	conc := min(maxArbitrationConcurrency, max(1, maxWorkers))
	if conc <= 1 || len(jobs) <= 1 {
		for _, job := range jobs {
			if ctx.Err() != nil {
				break
			}
			runJob(job)
		}
	} else {
		sem := make(chan struct{}, min(conc, len(jobs)))
		var wg sync.WaitGroup
		for _, job := range jobs {
			if ctx.Err() != nil {
				break
			}
			sem <- struct{}{}
			wg.Go(func() {
				defer func() { <-sem }()
				runJob(job)
			})
		}
		wg.Wait()
	}

	jobByIdx := make(map[int]arbJob, len(jobs))
	for _, job := range jobs {
		jobByIdx[job.idx] = job
	}

	kept := make([]map[string]any, 0, len(candidates))
	for idx, cand := range candidates {
		vr, _ := cand["verification_review"].(map[string]any)
		if skippedMissing[idx] {
			vr["arbiter_verdict"] = "skipped_missing_external_config"
			vr["arbiter_reason"] = "复核已明确指出缺少快照外配置/运行环境信息，无需追加仲裁"
			openItems = append(openItems, map[string]any{
				"kind":   "open",
				"detail": fmt.Sprintf("候选「%v」缺少快照外配置/运行环境依据（%v），已跳过仲裁并保留待核查", cand["title"], vr["reason"]),
			})
			kept = append(kept, cand)
			continue
		}
		res := results[idx]
		if !res.valid || res.arb == nil {
			kept = append(kept, cand)
			continue
		}
		arb := *res.arb
		arbWorkKey := jobByIdx[idx].arbWorkKey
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
