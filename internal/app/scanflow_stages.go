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

func (s *Service) executeScanFlowPlan(
	ctx context.Context,
	lease scanflow.Lease,
	details TaskDetails,
	run store.Run,
	effScope tools.Scope,
	config workerhost.Config,
) (scanflow.Execution, error) {
	planCfg := config
	// 未显式指定 PipelineMode（如 Web serve / 独立 Worker 默认配置）时保持默认开启业务画像；
	// 显式传入 PipelineMode（如 CLI --mode verify / --mode arbitrate --profile=...）时严格尊重 EnableBusinessProfile。
	planCfg.EnableBusinessProfile = config.EnableBusinessProfile || config.PipelineMode == ""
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
