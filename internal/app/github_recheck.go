package app

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/impself/minisca/internal/workspace"
	"github.com/jackc/pgx/v5"
)

type gitHubFindingReview struct {
	OriginTaskID   string             `json:"origin_task_id"`
	OriginRunID    string             `json:"origin_run_id"`
	LocationTaskID string             `json:"location_task_id"`
	Index          int                `json:"candidate_index"`
	Title          string             `json:"title"`
	CWE            string             `json:"cwe,omitempty"`
	Status         string             `json:"status"`
	LastResult     string             `json:"last_result,omitempty"`
	Reason         string             `json:"reason"`
	Locations      []scanFlowLocation `json:"locations"`
	Refs           []reportRef        `json:"refs,omitempty"`
}

func (s *Service) planGitHubRechecks(ctx context.Context, details TaskDetails, scope tools.Scope, unchanged bool) ([]scanflow.Item, error) {
	if details.Task.BaseTaskID == nil {
		return nil, nil
	}
	baseID := *details.Task.BaseTaskID
	runID, raw, confirmed, err := s.Store.GitHubBaselineReport(ctx, baseID)
	if err != nil {
		return nil, err
	}
	var report struct {
		Candidates []reportFinding       `json:"candidates"`
		Rechecks   []gitHubFindingReview `json:"prior_findings_review"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return nil, err
	}
	reviews := report.Rechecks
	for _, i := range confirmed {
		if i < 0 || i >= len(report.Candidates) {
			return nil, fmt.Errorf("prior report candidate %d not found", i)
		}
		finding := report.Candidates[i]
		loc := scanFlowLocation{Path: finding.Location.Path, Start: finding.Location.Start, End: finding.Location.End}
		reviews = append(reviews, gitHubFindingReview{
			OriginTaskID: baseID, OriginRunID: runID, LocationTaskID: baseID, Index: i, Title: finding.Title, CWE: finding.CWE,
			Locations: append([]scanFlowLocation{loc}, collectRelatedLocations(finding, loc)...),
		})
	}
	if len(reviews) == 0 {
		return nil, nil
	}
	current, err := s.openSourceTools(details, scope, "")
	if err != nil {
		return nil, err
	}
	defer current.Close()
	type priorSource struct {
		tools *tools.Service
		files []workspace.FileEntry
	}
	previous := make(map[string]priorSource)
	defer func() {
		for _, source := range previous {
			if source.tools != nil {
				source.tools.Close()
			}
		}
	}()

	var items []scanflow.Item
	for i, recheck := range reviews {
		previousStatus := recheck.Status
		if previousStatus == "fixed" || previousStatus == "still_present" {
			recheck.LastResult = previousStatus
		}
		recheck.Status, recheck.Reason, recheck.Refs = "needs_review", "无法在新版源码可靠定位旧问题的全部证据，请人工核对", nil
		locationTask := recheck.LocationTaskID
		if _, cached := previous[locationTask]; !cached {
			old, err := s.TaskDetails(ctx, locationTask)
			if err != nil && !errors.Is(err, store.ErrTaskNotFound) {
				return nil, err
			}
			var source priorSource
			if err == nil {
				source.tools, err = s.openSourceTools(old, tools.Scope{DenyRead: scope.DenyRead}, "")
				if err != nil {
					return nil, err
				}
				source.files = old.Files
			}
			previous[locationTask] = source
		}
		if source := previous[locationTask]; source.tools != nil {
			locations, changed, err := mapBaselineLocations(recheck.Locations, source.files, details.Files, source.tools, current, scope)
			if err != nil {
				return nil, err
			}
			if len(locations) > 0 {
				recheck.Locations, recheck.LocationTaskID = locations, details.Task.ID
				if !unchanged && (len(scope.Analyze) == 0 || changed || previousStatus == "needs_review" || locationTask != baseID) {
					recheck.Status, recheck.Reason = "", ""
				} else {
					recheck.Status, recheck.Reason = "not_rechecked", "旧问题证据文件与上版一致，本轮保留原记录"
					if previousStatus == "needs_review" {
						recheck.Status, recheck.Reason = "needs_review", "旧问题证据文件未变化，上版仍待人工核对"
					}
				}
			}
		}
		payload, err := json.Marshal(scanFlowVerifyPayload{PriorFinding: &recheck})
		if err != nil {
			return nil, err
		}
		items = append(items, scanflow.Item{Key: fmt.Sprintf("R%d", i+1), Payload: payload})
	}
	return items, nil
}

func mapBaselineLocations(locations []scanFlowLocation, base, head []workspace.FileEntry, previous, current *tools.Service, scope tools.Scope) ([]scanFlowLocation, bool, error) {
	var mapped []scanFlowLocation
	changed := false
	for _, loc := range locations {
		bi := slices.IndexFunc(base, func(f workspace.FileEntry) bool { return f.Path == loc.Path })
		hi := slices.IndexFunc(head, func(f workspace.FileEntry) bool { return f.Path == loc.Path })
		allowed, _ := scope.ReadAccess(loc.Path)
		if bi < 0 || hi < 0 || !allowed || loc.Start < 1 || loc.End < loc.Start {
			return nil, false, nil
		}
		if base[bi].SHA256 != head[hi].SHA256 {
			changed = true
			old, err := previous.Symbols(tools.SymbolsQuery{Path: loc.Path, Mode: "definitions", Limit: tools.MaxSymbolsLimit})
			if err != nil {
				if errors.Is(err, tools.ErrReadDenied) || errors.Is(err, tools.ErrNotText) {
					return nil, false, nil
				}
				return nil, false, err
			}
			var matches []tools.SymbolItem
			for _, def := range old.Items {
				if def.Start <= loc.Start && def.End >= loc.End {
					matches = append(matches, def)
				}
			}
			if old.Truncated || len(matches) == 0 {
				return nil, false, nil
			}
			def := slices.MinFunc(matches, func(a, b tools.SymbolItem) int { return (a.End - a.Start) - (b.End - b.Start) })
			newDefinitions, err := current.Symbols(tools.SymbolsQuery{Path: loc.Path, Mode: "definitions", Limit: tools.MaxSymbolsLimit})
			if err != nil {
				return nil, false, err
			}
			matches = matches[:0]
			for _, updated := range newDefinitions.Items {
				if updated.Symbol == def.Symbol && updated.Kind == def.Kind && updated.Enclosing == def.Enclosing {
					matches = append(matches, updated)
				}
			}
			if newDefinitions.Truncated || len(matches) != 1 {
				return nil, false, nil
			}
			updated := matches[0]
			loc.Start, loc.End = updated.Start, updated.End
		}
		if !slices.Contains(mapped, loc) {
			mapped = append(mapped, loc)
		}
	}
	return mapped, changed, nil
}

func (s *Service) acceptGitHubRecheck(ctx context.Context, lease scanflow.Lease, review gitHubFindingReview, verdict *scanFlowVerifierVerdict) (gitHubFindingReview, error) {
	review.Status, review.Reason = "needs_review", "缺少新版源码与独立复核依据，请人工核对"
	if review.LocationTaskID != lease.Run.ScanID || len(review.Locations) == 0 || verdict == nil || strings.TrimSpace(verdict.Reason) == "" || (verdict.Decision != "support" && verdict.Decision != "exclude") {
		return review, nil
	}
	for _, loc := range review.Locations {
		if !coversReportRef(verdict.Refs, reportRef{Path: loc.Path, Start: loc.Start, End: loc.End}) {
			return review, nil
		}
	}
	for _, ref := range verdict.Refs {
		if _, err := uuid.Parse(ref.EvidenceID); err != nil || ref.Start < 1 || ref.End < ref.Start {
			return review, nil
		}
		evidence, err := s.Store.GetEvidence(ctx, lease.Run.ScanID, lease.Run.RunID, ref.EvidenceID)
		if errors.Is(err, store.ErrEvidenceNotFound) {
			return review, nil
		}
		if err != nil {
			return review, err
		}
		if evidence.Path != ref.Path || ref.Start < evidence.StartLine || ref.End > evidence.EndLine {
			return review, nil
		}
		read, err := s.Store.EvidenceReadByWork(ctx, lease.Run.RunID, ref.EvidenceID, "verifier", lease.WorkKey)
		if err != nil || !read {
			return review, err
		}
	}
	if verdict.Decision == "exclude" {
		review.Status = "fixed"
	} else {
		review.Status = "still_present"
	}
	review.Reason, review.Refs = verdict.Reason, verdict.Refs
	return review, nil
}

func (s *Service) executeGitHubRecheck(ctx context.Context, lease scanflow.Lease, details TaskDetails, run store.Run, scope tools.Scope, config workerhost.Config, review gitHubFindingReview) (scanflow.Execution, error) {
	if review.Status == "" {
		if len(review.Locations) == 0 {
			return scanflow.Execution{}, errors.New("missing prior finding locations")
		}
		blind, err := json.Marshal(map[string]any{
			"work_id": lease.WorkKey, "snapshot_id": lease.SnapshotDigest,
			"goal":            "复核已人工确认的旧问题，依据仅限本次源码快照。",
			"target_location": review.Locations[0], "related_locations": review.Locations[1:],
			"prior_finding": map[string]string{"title": review.Title, "cwe": review.CWE},
			"open_question": "旧问题是否仍成立？只有新版源码明确展示可靠保护或旧风险路径已不可达，才能判定已修复。完整核查所有关联位置；定位不明、缺少证据或受外部条件影响时提交 insufficient。",
		})
		if err != nil {
			return scanflow.Execution{}, err
		}
		ev, err := s.runStagePython(ctx, lease, details, run, scope, config, "stage_verify", blind)
		if err != nil && ctx.Err() != nil {
			return scanflow.Execution{}, ctx.Err()
		}
		var verdict *scanFlowVerifierVerdict
		if err == nil && rawString(ev, "stop_reason") == "model_concluded" {
			if err := json.Unmarshal(ev["verdict"], &verdict); err != nil {
				return scanflow.Execution{}, fmt.Errorf("decode recheck verdict: %w", err)
			}
		}
		review, err = s.acceptGitHubRecheck(ctx, lease, review, verdict)
		if err != nil {
			return scanflow.Execution{}, err
		}
	}
	result, err := json.Marshal(scanFlowVerifyResult{WorkKey: lease.WorkKey, PriorFinding: &review})
	if err != nil {
		return scanflow.Execution{}, err
	}
	return scanflow.Execution{Result: result, Next: func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
	}}, nil
}
