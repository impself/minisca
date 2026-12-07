package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/tools"
)

func TestIncrementalReviewGitAndZip(t *testing.T) {
	r, svc := newTestRouter(t)
	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "1")

	repo := setupLocalBareGitHTTP(t, []map[string]string{
		{
			"helper.go": "package main\nfunc verifyToken(t string) bool { return t != \"\" }\n",
			"main.go":   "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/v1/ping\", nil) }\n",
			"old.go":    "package main\nfunc obsolete() {}\n",
		},
		{
			"main.go":   "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/v1/ping\", nil); http.HandleFunc(\"/v2/pay\", payHandler) }\n",
			"pay.go":    "package main\nimport \"net/http\"\nfunc payHandler(w http.ResponseWriter, r *http.Request) { _ = verifyToken(r.Header.Get(\"X-Token\")) }\n",
			"old.go":    "", // deleted in commit 2
			"secret.go": "package main\nfunc secretRoute() {}\n",
		},
	})
	repoURL, shas := repo.url, repo.commits

	// 1. 导入基线提交 commit1。
	body1 := postJSON(t, r, "/api/scans/git", `{"git_url":"`+repoURL+`","ref":"`+shas[0]+`","prompt":"基线审查"}`, http.StatusAccepted)
	var baseResp struct {
		ScanID string `json:"scan_id"`
	}
	if err := json.Unmarshal([]byte(body1), &baseResp); err != nil {
		t.Fatal(err)
	}

	// 2. 基于 commit1 导入 commit2（增量复审，同时禁止读取 secret.go）。
	body2 := postJSON(t, r, "/api/scans/git",
		`{"git_url":"`+repoURL+`","ref":"`+shas[1]+`","base_task_id":"`+baseResp.ScanID+`","deny_read_paths":["secret.go"],"prompt":"增量审查"}`,
		http.StatusAccepted)
	var headResp struct {
		ScanID string `json:"scan_id"`
	}
	if err := json.Unmarshal([]byte(body2), &headResp); err != nil {
		t.Fatal(err)
	}

	// 3. 核对 GET /api/scans/:id 返回的 diff_summary 与自动限定的 analyze_paths。
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/scans/"+headResp.ScanID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET scan = %d: %s", rec.Code, rec.Body.String())
	}
	var detail struct {
		BaseTaskID    string   `json:"base_task_id"`
		AnalyzePaths  []string `json:"analyze_paths"`
		DenyReadPaths []string `json:"deny_read_paths"`
		DiffSummary   *struct {
			BaseTaskID          string   `json:"base_task_id"`
			BaseCommit          string   `json:"base_commit"`
			HeadCommit          string   `json:"head_commit"`
			Added               []string `json:"added"`
			Modified            []string `json:"modified"`
			Deleted             []string `json:"deleted"`
			AffectedEntrypoints []struct {
				Path  string `json:"path"`
				Route string `json:"route"`
			} `json:"affected_entrypoints"`
			AffectedEntrypointsStatus string `json:"affected_entrypoints_status"`
		} `json:"diff_summary"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.BaseTaskID != baseResp.ScanID || detail.DiffSummary == nil {
		t.Fatalf("missing base_task_id or diff_summary: %s", rec.Body.String())
	}
	if detail.DiffSummary.BaseCommit != shas[0] || detail.DiffSummary.HeadCommit != shas[1] {
		t.Fatalf("unexpected diff commits: %+v", detail.DiffSummary)
	}
	if !slices.Equal(detail.DiffSummary.Added, []string{"pay.go", "secret.go"}) ||
		!slices.Equal(detail.DiffSummary.Modified, []string{"main.go"}) ||
		!slices.Equal(detail.DiffSummary.Deleted, []string{"old.go"}) {
		t.Fatalf("unexpected diff lists: %+v", detail.DiffSummary)
	}
	if !slices.Equal(detail.AnalyzePaths, []string{"main.go", "pay.go", "secret.go"}) {
		t.Fatalf("expected analyze_paths = changed files, got %v", detail.AnalyzePaths)
	}
	if len(detail.DiffSummary.AffectedEntrypoints) == 0 {
		t.Fatalf("expected affected_entrypoints on modified main.go, got none")
	}
	if detail.DiffSummary.AffectedEntrypointsStatus != "incomplete" {
		t.Fatalf("expected denied changed file to make the entrypoint list incomplete, got %q", detail.DiffSummary.AffectedEntrypointsStatus)
	}
	for _, ep := range detail.DiffSummary.AffectedEntrypoints {
		if ep.Path == "secret.go" {
			t.Fatalf("denied file secret.go must not appear in affected_entrypoints")
		}
	}

	// 4. 核对真实只读工具：变更文件为 primary，未变更 helper.go 为 auxiliary 可回读，secret.go 被拒绝。
	srcTools, err := svc.SourceTools(t.Context(), headResp.ScanID, tools.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer srcTools.Close()
	payRead, err := srcTools.Read("pay.go", 1, 10)
	if err != nil || payRead.Role != tools.RolePrimary {
		t.Fatalf("changed pay.go should be primary, got role=%q err=%v", payRead.Role, err)
	}
	helperRead, err := srcTools.Read("helper.go", 1, 10)
	if err != nil || helperRead.Role != tools.RoleAuxiliary {
		t.Fatalf("unchanged helper.go should remain readable as auxiliary, got role=%q err=%v", helperRead.Role, err)
	}
	if _, err := srcTools.Read("secret.go", 1, 10); err == nil {
		t.Fatalf("denied secret.go must be rejected")
	}

	// 5. 零变更拦截：commit2 相对自身做增量复审必须返回 400 no_changes。
	noChangeBody := postJSON(t, r, "/api/scans/git",
		`{"git_url":"`+repoURL+`","ref":"`+shas[1]+`","base_task_id":"`+headResp.ScanID+`","prompt":"空变更"}`,
		http.StatusBadRequest)
	if !strings.Contains(noChangeBody, `"no_changes"`) {
		t.Fatalf("expected no_changes error code, got %s", noChangeBody)
	}

	// 6. ZIP 上传同样支持 base_task_id 增量复审。
	v3Zip := writeMultiFileZip(t, map[string]string{
		"helper.go": "package main\nfunc verifyToken(t string) bool { return t != \"\" }\n",
		"main.go":   "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/v1/ping\", nil); http.HandleFunc(\"/v2/pay\", payHandler) }\n",
		"pay.go":    "package main\nimport \"net/http\"\nfunc payHandler(w http.ResponseWriter, r *http.Request) { /* patched */ }\n",
		"secret.go": "package main\nfunc secretRoute() {}\n",
	})
	zipBytes, err := os.ReadFile(v3Zip)
	if err != nil {
		t.Fatal(err)
	}
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	fw, err := mw.CreateFormFile("archive", "v3.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	_ = mw.WriteField("prompt", "ZIP 增量复审")
	_ = mw.WriteField("base_task_id", headResp.ScanID)
	_ = mw.Close()

	reqZip := httptest.NewRequest(http.MethodPost, "/api/scans", &mp)
	reqZip.Header.Set("Content-Type", mw.FormDataContentType())
	recZip := httptest.NewRecorder()
	r.ServeHTTP(recZip, reqZip)
	if recZip.Code != http.StatusAccepted {
		t.Fatalf("POST /api/scans incremental = %d: %s", recZip.Code, recZip.Body.String())
	}
	var zipResp struct {
		ScanID string `json:"scan_id"`
	}
	if err := json.Unmarshal(recZip.Body.Bytes(), &zipResp); err != nil {
		t.Fatal(err)
	}
	recZipGet := httptest.NewRecorder()
	r.ServeHTTP(recZipGet, httptest.NewRequest(http.MethodGet, "/api/scans/"+zipResp.ScanID, nil))
	if !strings.Contains(recZipGet.Body.String(), `"modified":["pay.go"]`) {
		t.Fatalf("expected ZIP incremental diff modified=[pay.go], got %s", recZipGet.Body.String())
	}
}
