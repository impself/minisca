package app

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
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
	"github.com/impself/minisca/internal/workspace"
)

func TestGitHubComparisonReviewPaths(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		paths      []string
	}{
		{"added and modified", `{"files":[{"filename":"a.go","status":"added"},{"filename":"b.go","status":"modified"}]}`, []string{"a.go", "b.go"}},
		{"removed with modification", `{"files":[{"filename":"a.go","status":"removed"},{"filename":"b.go","status":"modified"}]}`, nil},
		{"renamed", `{"files":[{"filename":"b.go","status":"renamed"}]}`, nil},
		{"missing file list", `{}`, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var result gitHubComparison
			if err := json.Unmarshal([]byte(tt.body), &result); err != nil {
				t.Fatal(err)
			}
			if paths := result.reviewPaths(); !slices.Equal(paths, tt.paths) {
				t.Fatalf("scope %v, want %v", paths, tt.paths)
			}
		})
	}
}

func TestGitHubChangedLinesRejectIncompletePatch(t *testing.T) {
	patch := "@@ -1,3 +1,3 @@\n package source\n-var Name = \"before\"\n+var Name = \"after\"\n var Count = 3"
	complete := gitHubChangedFile{Patch: patch, Additions: 1, Deletions: 1}
	if got := complete.changedLines(); !slices.Equal(got, []store.ChangedLineRange{{Start: 2, End: 2}}) {
		t.Fatalf("changed lines = %v, want only line 2", got)
	}
	complete.Additions = 2
	if got := complete.changedLines(); len(got) != 0 {
		t.Fatalf("patch is incomplete, cannot use changed lines: %v", got)
	}
}

func TestGitHubChangedLinesSeparateUnchangedContextWithinHunk(t *testing.T) {
	patch := "@@ -8,5 +8,5 @@\n first\n-old alpha\n+new alpha\n unchanged\n-old beta\n+new beta\n last"
	file := gitHubChangedFile{Patch: patch, Additions: 2, Deletions: 2}
	want := []store.ChangedLineRange{{Start: 9, End: 9}, {Start: 11, End: 11}}
	if got := file.changedLines(); !slices.Equal(got, want) {
		t.Fatalf("changed lines = %v, want %v", got, want)
	}
	file.Patch = "@@ -8,4 +8,4 @@\n first\n-old alpha\n unchanged\n+new beta\n last"
	file.Additions, file.Deletions = 1, 1
	if got := file.changedLines(); len(got) != 0 {
		t.Fatalf("addition elsewhere in the hunk must not hide an independent deletion: %v", got)
	}
}

func TestGitHubExpansionRequiresReadsByParent(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	scope := tools.Scope{Analyze: []string{"file1.go"}}
	imported, err := s.ImportTask(ctx, writeProbeArchive(t, "extra.go"), ScanInput{Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	scanID, snapshot := imported.Task.ID, *imported.Task.SourceDigest
	runID, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{TaskID: scanID, SnapshotDigest: snapshot, Model: "local-check"})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.SourceTools(ctx, scanID, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	read := func(path, work string) reportRef {
		t.Helper()
		ref := reportRef{Path: path, Start: 1, End: 1}
		params, err := json.Marshal(ref)
		if err != nil {
			t.Fatal(err)
		}
		out := s.handleToolRequest(ctx, source, snapshot, runID, nil, map[string]jsonv1.RawMessage{
			"tool": jsonv1.RawMessage(`"read"`), "params": params,
			"role": jsonv1.RawMessage(`"worker"`), "work_id": jsonv1.RawMessage(`"` + work + `"`),
		})
		ref.EvidenceID, _ = out["evidence_id"].(string)
		if out["ok"] != true || ref.EvidenceID == "" {
			t.Fatalf("read %s: %v", path, out)
		}
		return ref
	}
	lease := scanflow.Lease{Run: scanflow.Run{ScanID: scanID, RunID: runID}, WorkKey: "I1", SnapshotDigest: snapshot}
	sub := scanFlowSpawnedSubtask{OpenQuestion: "核对另一文件里的共同配置", TargetPaths: []string{"file2.go"}, BasisRefs: []reportRef{read("file1.go", "I1"), read("file2.go", "I2")}}
	if paths, err := s.validateGitHubExpansion(ctx, lease, scope, scope.Analyze, sub); err != nil || len(paths) != 0 {
		t.Fatalf("evidence from another worker granted scope: %v, %v", paths, err)
	}
	sub.BasisRefs[1] = read("file2.go", "I1")
	paths, err := s.validateGitHubExpansion(ctx, lease, scope, scope.Analyze, sub)
	if err != nil || !slices.Equal(paths, []string{"file2.go"}) {
		t.Fatalf("expected related source to expand scope: %v, %v", paths, err)
	}
	scope.DenyRead = []string{"file2.go"}
	if paths, err := s.validateGitHubExpansion(ctx, lease, scope, scope.Analyze, sub); err != nil || len(paths) != 0 {
		t.Fatalf("expansion crossed deny-read: %v, %v", paths, err)
	}
	pool := s.Store.Pool()
	flow := scanflow.New(pool)
	claim := func(key string) scanflow.Lease {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1 AND work_key = $2`, runID, key).Scan(&id); err != nil {
			t.Fatal(err)
		}
		leased, err := flow.Claim(ctx, id, 1, "scope-test", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return leased
	}
	plan := claim("plan")
	scheduled, err := scheduleInvestigations(plan, []map[string]any{{"open_question": "检查改动"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := flow.CommitEffect(ctx, plan, "work:"+plan.WorkID, scheduled.Result, scheduled.Next); err != nil {
		t.Fatal(err)
	}
	parent := claim("I1")
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	result, err := json.Marshal(gitHubScopeExpansion{Paths: paths, Reason: sub.OpenQuestion, Refs: sub.BasisRefs})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]any{"expanded_paths": paths, "scope_expansion": jsonv1.RawMessage(result)})
	if err != nil {
		t.Fatal(err)
	}
	if err := recordInvestigationWork(ctx, tx, parent, nil, []scanflow.Item{{Key: "I1/S1", Payload: payload}}, paths); err != nil {
		t.Fatal(err)
	}
	events, err := s.Store.ListScanEvents(ctx, scanID, 0, 100)
	if err != nil || slices.ContainsFunc(events, func(e store.Event) bool { return e.Type == "run.scope_expanded" }) {
		t.Fatalf("scope expansion became visible before commit: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	events, err = s.Store.ListScanEvents(ctx, scanID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) == 0 || events[len(events)-1].Type != "run.scope_expanded" {
		t.Fatal("expansion event missing after commit")
	}
	var notice struct {
		RunID string   `json:"run_id"`
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(events[len(events)-1].Payload, &notice); err != nil || notice.RunID != runID || !slices.Equal(notice.Paths, paths) {
		t.Fatalf("unexpected expansion notice: %+v %v", notice, err)
	}
	var childStatus string
	if err := pool.QueryRow(ctx, `SELECT status FROM work_items WHERE run_id = $1 AND work_key = 'I1/S1'`, runID).Scan(&childStatus); err != nil || childStatus != "ready" {
		t.Fatalf("expansion notice has no ready child: %s %v", childStatus, err)
	}
}

func TestGitHubReviewBenchSourceInput(t *testing.T) {
	manifest := os.Getenv("MINISCA_TEST_REVIEWBENCH_MANIFEST")
	repository := os.Getenv("MINISCA_TEST_REVIEWBENCH_REPOSITORY")
	if manifest == "" || repository == "" {
		t.Skip("设置 ReviewBench 测试清单及公开测试仓库后验证真实 GitHub 源码输入")
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	type reviewCase struct {
		Repo string `json:"nwo"`
		Base string `json:"base"`
		Head string `json:"head"`
	}
	var cases []reviewCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(cases, func(item reviewCase) bool { return item.Repo == "k1LoW/gh-copilot-review" })
	if idx < 0 {
		t.Fatal("缺少 Go 测试案例")
	}
	sample := cases[idx]
	var comparison gitHubComparison
	if err := readGitHub(t.Context(), "/repos/"+repository+"/compare/"+sample.Base+"..."+sample.Head+"?per_page=1", "", &comparison); err != nil {
		t.Fatal(err)
	}
	want := []string{"cmd/root.go", "internal/github/github.go"}
	paths := comparison.reviewPaths()
	slices.Sort(paths)
	if comparison.Status != "ahead" || !slices.Equal(paths, want) {
		t.Fatalf("GitHub compare: %s %v, want ahead %v", comparison.Status, paths, want)
	}
	dir := t.TempDir()
	archive := filepath.Join(dir, "source.zip")
	result, err := workspace.ExportGitHubArchive(t.Context(), repository, sample.Head, "", archive, workspace.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := workspace.ImportZip(result.ZipPath, filepath.Join(dir, "source"), workspace.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if !slices.ContainsFunc(snapshot.Files, func(file workspace.FileEntry) bool { return file.Path == path }) {
			t.Fatalf("当前源码快照缺少 %s", path)
		}
	}
	if result.Commit != sample.Head {
		t.Fatalf("Git 提交 %s, want %s", result.Commit, sample.Head)
	}
	diff := comparison.reviewDiff(sample.Head)
	expectedRanges := map[string][]store.ChangedLineRange{
		"cmd/root.go":               {{Start: 73, End: 81}},
		"internal/github/github.go": {{Start: 6, End: 6}, {Start: 75, End: 118}},
	}
	for path, ranges := range expectedRanges {
		if !slices.Equal(diff.ChangedLines[path], ranges) {
			t.Fatalf("%s changed lines %v, want %v", path, diff.ChangedLines[path], ranges)
		}
	}
	svc := &Service{}
	details := TaskDetails{Task: store.Task{
		IdempotencyKey: new(GitHubReviewKeyPrefix + "acceptance"),
		DiffSummary:    diff, AnalyzePaths: paths, ImportStatus: "ready",
		SourcePath: new(filepath.Join(dir, "source")), SourceDigest: new(snapshot.Digest),
	}, Files: snapshot.Files}
	lease := scanflow.Lease{SnapshotDigest: snapshot.Digest}
	plan, err := svc.executeScanFlowPlan(t.Context(), lease, details, store.Run{}, tools.Scope{Analyze: paths}, workerhost.Config{})
	if err != nil || plan.Failure != nil {
		t.Fatalf("scoped plan requires no model or worker: %v / %v", err, plan.Failure)
	}
	var planned struct {
		Handoffs []struct {
			OpenQuestion string `json:"open_question"`
			Scope        struct {
				FocusFiles []string `json:"focus_files"`
			} `json:"scope"`
		} `json:"handoffs"`
	}
	if err := json.Unmarshal(plan.Result, &planned); err != nil {
		t.Fatal(err)
	}
	if len(planned.Handoffs) != 1 || !slices.Equal(planned.Handoffs[0].Scope.FocusFiles, want) {
		t.Fatalf("initial investigations include unexpected files: %s", plan.Result)
	}
	for _, required := range []string{"73-81", "75-118", "IsCopilotReviewFresh", "调用或数据关系"} {
		if !strings.Contains(planned.Handoffs[0].OpenQuestion, required) {
			t.Fatalf("missing change evidence %q: %s", required, plan.Result)
		}
	}
	t.Logf("已核对 %s 的 %s → %s，GitHub 差异：%v，源码文件数：%d", repository, sample.Base, sample.Head, paths, len(snapshot.Files))
}
