package app

import (
	"archive/zip"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

func TestGitHubRecheckRequiresCurrentVersionEvidence(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	base := importRecheckSnapshot(t, s, "package review\n\nfunc enabled() bool {\n\treturn true\n}\n", ScanInput{})
	baseRun, err := s.Store.StartReview(ctx, base.ID, *base.SourceDigest, "test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := json.Marshal(map[string]any{
		"stop_reason": "model_concluded",
		"candidates":  []reportFinding{{Title: "默认启用需核对", Location: reportRef{Path: "settings.go", Start: 3, End: 5}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.FinishRunReport(ctx, baseRun, "completed", baseline, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.UpsertAnnotation(ctx, base.ID, baseRun, store.Annotation{Kind: "candidate", Index: 0, Verdict: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	head := importRecheckSnapshot(t, s, "package review\n\n// enabled 默认禁用。\nfunc enabled() bool {\n\treturn false\n}\n", ScanInput{BaseTaskID: base.ID})
	details, err := s.TaskDetails(ctx, head.ID)
	if err != nil {
		t.Fatal(err)
	}
	scope := tools.Scope{Analyze: []string{"settings.go"}}
	items, err := s.planGitHubRechecks(ctx, details, scope, false)
	if err != nil || len(items) != 1 {
		t.Fatalf("expected one confirmed prior finding: %v, %v", items, err)
	}
	var item scanFlowVerifyPayload
	if err := json.Unmarshal(items[0].Payload, &item); err != nil {
		t.Fatal(err)
	}
	r := *item.PriorFinding
	want := scanFlowLocation{Path: "settings.go", Start: 4, End: 6}
	if r.Status != "" || r.LocationTaskID != head.ID || len(r.Locations) != 1 || r.Locations[0] != want {
		t.Fatalf("new source location was not resolved: %+v", r)
	}
	headRun, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{TaskID: head.ID, SnapshotDigest: *head.SourceDigest, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	lease := scanflow.Lease{Run: scanflow.Run{ScanID: head.ID, RunID: headRun, Generation: 1}, WorkKey: items[0].Key}
	verdict := scanFlowVerifierVerdict{Decision: "exclude", Reason: "新版默认禁用"}
	if got, err := s.acceptGitHubRecheck(ctx, lease, r, &verdict); err != nil || got.Status != "needs_review" {
		t.Fatalf("missing evidence was accepted: %+v, %v", got, err)
	}
	source, err := s.SourceTools(ctx, head.ID, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	read, err := source.Read(want.Path, want.Start, want.End)
	if err != nil {
		t.Fatal(err)
	}
	record := func(role, work string) reportRef {
		t.Helper()
		id, err := s.Store.RecordEvidence(ctx, headRun, store.Evidence{
			SnapshotDigest: *head.SourceDigest, Path: read.Path, StartLine: read.Start, EndLine: read.End,
			ContentSHA256: read.SHA256, Role: role, WorkID: work,
		})
		if err != nil {
			t.Fatal(err)
		}
		return reportRef{Path: read.Path, Start: read.Start, End: read.End, EvidenceID: id}
	}
	verdict.Refs = []reportRef{record("worker", "I1")}
	if got, err := s.acceptGitHubRecheck(ctx, lease, r, &verdict); err != nil || got.Status != "needs_review" {
		t.Fatalf("another work item granted closure: %+v, %v", got, err)
	}
	verdict.Refs = []reportRef{record("verifier", lease.WorkKey)}
	resolved, err := s.acceptGitHubRecheck(ctx, lease, r, &verdict)
	if err != nil || resolved.Status != "fixed" || len(resolved.Refs) != 1 {
		t.Fatalf("current verifier evidence rejected: %+v, %v", resolved, err)
	}

	pool := s.Store.Pool()
	flow := scanflow.New(pool)
	claim := func(key string) scanflow.Lease {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1 AND work_key = $2`, headRun, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		claimed, err := flow.Claim(ctx, id, 1, "recheck-test", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return claimed
	}
	commit := func(item scanflow.Lease, execution scanflow.Execution) {
		t.Helper()
		if execution.Failure != nil {
			t.Fatal(execution.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, item, "work:"+item.WorkID, execution.Result, execution.Next); err != nil {
			t.Fatal(err)
		}
	}
	plan := claim("plan")
	execution, err := scheduleInvestigations(plan, nil, nil, items)
	if err != nil {
		t.Fatal(err)
	}
	commit(plan, execution)
	verify := claim(lease.WorkKey)
	run, err := s.Store.GetRun(ctx, head.ID, headRun)
	if err != nil {
		t.Fatal(err)
	}
	execution, err = s.executeGitHubRecheck(ctx, verify, details, run, scope, workerhost.Config{}, resolved)
	if err != nil {
		t.Fatal(err)
	}
	commit(verify, execution)
	final := claim("finalize")
	execution, err = s.ExecuteScanFlowWork(ctx, final, workerhost.Config{})
	if err != nil {
		t.Fatal(err)
	}
	commit(final, execution)
	saved, err := s.Store.GetRun(ctx, head.ID, headRun)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rechecks []gitHubFindingReview `json:"prior_findings_review"`
	}
	if err := json.Unmarshal(saved.Report, &report); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "completed" || len(report.Rechecks) != 1 || report.Rechecks[0].Status != "fixed" || report.Rechecks[0].OriginRunID != baseRun {
		t.Fatalf("report did not retain old finding status: %+v", report)
	}
}

func TestGitHubUnchangedSnapshotCompletesWithoutModel(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	const code = "package review\n\nfunc enabled() bool { return true }\n"
	base := importRecheckSnapshot(t, s, code, ScanInput{})
	baseRun, err := s.Store.StartReview(ctx, base.ID, *base.SourceDigest, "test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.FinishRunReport(ctx, baseRun, "completed", []byte(`{"stop_reason":"model_concluded","candidates":[]}`), nil); err != nil {
		t.Fatal(err)
	}
	head := importRecheckSnapshot(t, s, code, ScanInput{
		BaseTaskID: base.ID, Key: GitHubReviewKeyPrefix + "identical", GitCommit: strings.Repeat("a", 40), githubReview: true,
	})
	if head.DiffSummary == nil || !head.DiffSummary.Unchanged || head.DiffSummary.ExpandedReason != "" {
		t.Fatalf("identical snapshot was not recognized: %+v", head.DiffSummary)
	}
	runID, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{TaskID: head.ID, SnapshotDigest: *head.SourceDigest, Model: "test"})
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(s.Store.Pool())
	for _, key := range []string{"plan", "finalize"} {
		var id string
		if err := s.Store.Pool().QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1 AND work_key = $2`, runID, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		lease, err := flow.Claim(ctx, id, 1, "unchanged-test", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.ExecuteScanFlowWork(ctx, lease, workerhost.Config{})
		if err != nil || out.Failure != nil {
			t.Fatalf("%s returned %v / %v", key, err, out.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, out.Result, out.Next); err != nil {
			t.Fatal(err)
		}
	}
	run, err := s.Store.GetRun(ctx, head.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal(run.Report, &report); err != nil {
		t.Fatal(err)
	}
	status, err := s.GitHubReview(ctx, head.ID)
	if err != nil || status.Scope != "unchanged" || status.Status != "completed" || status.Candidates != nil ||
		report.StopReason != "source_unchanged" || run.UsedCalls != 0 {
		t.Fatalf("unexpected unchanged run: %+v, %+v, calls %d, %v", status, report, run.UsedCalls, err)
	}
}

func TestGitHubRecheckRecoversAnchorAfterAnIntermediateDeletion(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	const original = "package review\n\nfunc enabled() bool {\n\treturn true\n}\n"
	const moved = "package review\n\n// enabled 默认关闭。\nfunc enabled() bool {\n\treturn false\n}\n"
	base := importRecheckSnapshot(t, s, original, ScanInput{})
	baseRun, err := s.Store.StartReview(ctx, base.ID, *base.SourceDigest, "test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	origin, err := json.Marshal(map[string]any{
		"stop_reason": "model_concluded",
		"candidates":  []reportFinding{{Title: "默认配置需核对", Location: reportRef{Path: "settings.go", Start: 3, End: 5}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.FinishRunReport(ctx, baseRun, "completed", origin, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.UpsertAnnotation(ctx, base.ID, baseRun, store.Annotation{Kind: "candidate", Index: 0, Verdict: "confirmed"}); err != nil {
		t.Fatal(err)
	}
	without := importRecheckSnapshot(t, s, "package review\n", ScanInput{BaseTaskID: base.ID})
	recheck := func(task store.Task) gitHubFindingReview {
		t.Helper()
		details, err := s.TaskDetails(ctx, task.ID)
		if err != nil {
			t.Fatal(err)
		}
		items, err := s.planGitHubRechecks(ctx, details, tools.Scope{Analyze: []string{"settings.go"}}, false)
		if err != nil || len(items) != 1 {
			t.Fatalf("expected one finding to recheck: %v, %v", items, err)
		}
		var payload scanFlowVerifyPayload
		if err := json.Unmarshal(items[0].Payload, &payload); err != nil {
			t.Fatal(err)
		}
		return *payload.PriorFinding
	}
	missed := recheck(without)
	if missed.Status != "needs_review" || missed.LocationTaskID != base.ID {
		t.Fatalf("an absent definition should retain the last known position: %+v", missed)
	}
	withoutRun, err := s.Store.StartReview(ctx, without.ID, *without.SourceDigest, "test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	intermediate, err := json.Marshal(map[string]any{"stop_reason": "model_concluded", "prior_findings_review": []gitHubFindingReview{missed}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.FinishRunReport(ctx, withoutRun, "completed", intermediate, nil); err != nil {
		t.Fatal(err)
	}
	head := importRecheckSnapshot(t, s, moved, ScanInput{BaseTaskID: without.ID})
	got := recheck(head)
	want := scanFlowLocation{Path: "settings.go", Start: 4, End: 6}
	if got.Status != "" || got.LocationTaskID != head.ID || got.OriginRunID != baseRun || !slices.Equal(got.Locations, []scanFlowLocation{want}) {
		t.Fatalf("returning definition did not schedule a current review: %+v", got)
	}
}

func importRecheckSnapshot(t *testing.T, s *Service, code string, input ScanInput) store.Task {
	t.Helper()
	archive := filepath.Join(t.TempDir(), "review.zip")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("settings.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, code); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	imported, err := s.ImportTask(t.Context(), archive, input)
	if err != nil {
		t.Fatal(err)
	}
	return imported.Task
}
