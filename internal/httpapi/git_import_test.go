package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func setupLocalBareGitHTTP(t *testing.T, commits []map[string]string) (repoURL string, shas []string) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary not installed")
	}
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	bareDir := filepath.Join(base, "repo.git")
	mustGit := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command(gitBin, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Tester", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Tester", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(workDir, "init", "-b", "main")
	for i, files := range commits {
		for name, content := range files {
			full := filepath.Join(workDir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if content == "" {
				_ = os.Remove(full)
			} else if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		mustGit(workDir, "add", "-A")
		mustGit(workDir, "commit", "-m", "commit-"+string(rune('1'+i)))
		shas = append(shas, mustGit(workDir, "rev-parse", "HEAD"))
	}
	mustGit(base, "clone", "--bare", workDir, bareDir)
	mustGit(bareDir, "update-server-info")
	srv := httptest.NewServer(http.FileServer(http.Dir(base)))
	t.Cleanup(srv.Close)
	return srv.URL + "/repo.git", shas
}

func TestCreateGitScanHTTP(t *testing.T) {
	r, svc := newTestRouter(t)
	repoURL, shas := setupLocalBareGitHTTP(t, []map[string]string{
		{
			"main.go": "package main\nimport \"net/http\"\nfunc main() { http.HandleFunc(\"/health\", nil) }\n",
		},
	})

	// 1. 拒绝非法协议、云元数据与非法引用。
	postJSON(t, r, "/api/scans/git", `{"git_url":"file:///etc/passwd","prompt":"test"}`, http.StatusBadRequest)
	postJSON(t, r, "/api/scans/git", `{"git_url":"http://169.254.169.254/repo.git","prompt":"test"}`, http.StatusBadRequest)
	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "")
	postJSON(t, r, "/api/scans/git", `{"git_url":"`+repoURL+`","prompt":"test"}`, http.StatusBadRequest)

	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "1")
	postJSON(t, r, "/api/scans/git", `{"git_url":"`+repoURL+`","ref":"--upload-pack=x","prompt":"test"}`, http.StatusBadRequest)

	// 2. 合法导入 + 幂等复用 + 同键不同内容冲突。
	req1 := httptest.NewRequest(http.MethodPost, "/api/scans/git", strings.NewReader(`{"git_url":"`+repoURL+`","ref":"main","prompt":"核查 Git 快照"}`))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Idempotency-Key", "git-idem-key-1")
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("POST /api/scans/git = %d, want 202: %s", rec1.Code, rec1.Body.String())
	}
	var created struct {
		ScanID       string `json:"scan_id"`
		ImportStatus string `json:"import_status"`
		GitCommit    string `json:"git_commit"`
	}
	if err := json.Unmarshal(rec1.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ImportStatus != "ready" || created.GitCommit != shas[0] {
		t.Fatalf("unexpected create response: %+v (want commit %s)", created, shas[0])
	}

	// 同键同内容返回原 scan_id。
	req2 := httptest.NewRequest(http.MethodPost, "/api/scans/git", strings.NewReader(`{"git_url":"`+repoURL+`","ref":"main","prompt":"核查 Git 快照"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Idempotency-Key", "git-idem-key-1")
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("idempotent replay = %d, want 202: %s", rec2.Code, rec2.Body.String())
	}
	var replay struct {
		ScanID string `json:"scan_id"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &replay); err != nil || replay.ScanID != created.ScanID {
		t.Fatalf("expected same scan_id %s, got %s", created.ScanID, rec2.Body.String())
	}

	// 同键不同 prompt 返回 409。
	req3 := httptest.NewRequest(http.MethodPost, "/api/scans/git", strings.NewReader(`{"git_url":"`+repoURL+`","ref":"main","prompt":"修改后的需求"}`))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Idempotency-Key", "git-idem-key-1")
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusConflict {
		t.Fatalf("conflict key = %d, want 409: %s", rec3.Code, rec3.Body.String())
	}

	// 3. GET /api/scans/:id 返回 Git 元数据且快照不含 .git/。
	recGet := httptest.NewRecorder()
	r.ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/scans/"+created.ScanID, nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET scan = %d: %s", recGet.Code, recGet.Body.String())
	}
	var detail struct {
		SourceKind string `json:"source_kind"`
		GitURL     string `json:"git_url"`
		GitRef     string `json:"git_ref"`
		GitCommit  string `json:"git_commit"`
		FileCount  int    `json:"file_count"`
	}
	if err := json.Unmarshal(recGet.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.SourceKind != "git" || detail.GitURL != repoURL || detail.GitRef != "main" || detail.GitCommit != shas[0] || detail.FileCount != 1 {
		t.Fatalf("unexpected scan detail: %+v", detail)
	}
	details, err := svc.TaskDetails(t.Context(), created.ScanID)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range details.Files {
		if strings.HasPrefix(f.Path, ".git") {
			t.Fatalf("snapshot must not contain .git files: %s", f.Path)
		}
	}
}
