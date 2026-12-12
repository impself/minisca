package app

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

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
	if err := json.Unmarshal(lease.Payload, &vp); err != nil {
		return scanflow.Execution{Failure: fmt.Errorf("decode verify stage payload: %w", err)}, nil
	}
	if vp.PriorFinding != nil {
		return s.executeGitHubRecheck(ctx, lease, details, run, effScope, config, *vp.PriorFinding)
	}
	if vp.TargetLocation.Path == "" {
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
