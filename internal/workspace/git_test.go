package workspace

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateGitURLAndRef(t *testing.T) {
	ctx := context.Background()
	badURLs := []string{
		"",
		"file:///etc/passwd",
		"ssh://git@github.com/org/repo.git",
		"git://github.com/org/repo.git",
		"ext::sh -c id",
		"https://user:pass@github.com/org/repo.git",
		"https://github.com/org/repo.git#frag",
		"http://169.254.169.254/latest/meta-data",
		"http://0.0.0.0/repo.git",
		"http://127.0.0.1:8080/repo.git",
		"http://10.0.0.1/repo.git",
	}
	for _, raw := range badURLs {
		if _, err := ValidateGitURL(ctx, raw); !errors.Is(err, ErrInvalidGitURL) {
			t.Errorf("ValidateGitURL(%q) = %v, want ErrInvalidGitURL", raw, err)
		}
	}

	// 链路本地元数据地址即使开启私网放行也必须始终拒绝。
	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "1")
	if _, err := ValidateGitURL(ctx, "http://169.254.169.254/repo.git"); !errors.Is(err, ErrInvalidGitURL) {
		t.Fatalf("metadata address must always be blocked, got %v", err)
	}
	if _, err := ValidateGitURL(ctx, "http://127.0.0.1:18080/repo.git"); err != nil {
		t.Fatalf("loopback should be allowed when MINISCA_ALLOW_PRIVATE_GIT=1, got %v", err)
	}

	badRefs := []string{
		"--upload-pack=evil",
		"-v",
		"main..dev",
		"refs/heads/a@{0}",
		"a b",
		"feat/foo.lock",
		"/leading",
		"trailing/",
		"bad:ref",
	}
	for _, ref := range badRefs {
		if _, err := ValidateGitRef(ref); !errors.Is(err, ErrInvalidGitRef) {
			t.Errorf("ValidateGitRef(%q) = %v, want ErrInvalidGitRef", ref, err)
		}
	}
	for _, ref := range []string{"", "main", "v1.0.0", "feature/auth-fix", "0123456789abcdef"} {
		if _, err := ValidateGitRef(ref); err != nil {
			t.Errorf("ValidateGitRef(%q) unexpected error: %v", ref, err)
		}
	}
}

func TestExportGitArchiveLocalHTTP(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git binary not installed")
	}

	// 1. 构造本地工作仓库（两次提交 + 一个分支），导出为支持 dumb HTTP 的裸仓库。
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	bareDir := filepath.Join(base, "demo.git")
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
	if err := os.WriteFile(filepath.Join(workDir, "app.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(workDir, "add", "app.go")
	mustGit(workDir, "commit", "-m", "v1")
	commit1 := mustGit(workDir, "rev-parse", "HEAD")

	mustGit(workDir, "checkout", "-b", "feature/v2")
	if err := os.WriteFile(filepath.Join(workDir, "auth.go"), []byte("package main\nfunc check() bool { return true }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(workDir, "add", "auth.go")
	mustGit(workDir, "commit", "-m", "v2")
	commit2 := mustGit(workDir, "rev-parse", "HEAD")

	mustGit(base, "clone", "--bare", workDir, bareDir)
	mustGit(bareDir, "update-server-info")

	srv := httptest.NewServer(http.FileServer(http.Dir(base)))
	defer srv.Close()
	repoURL := srv.URL + "/demo.git"

	// 默认拒绝回环地址。
	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "")
	outZip := filepath.Join(t.TempDir(), "out.zip")
	if _, err := ExportGitArchive(t.Context(), repoURL, "", outZip, DefaultLimits()); !errors.Is(err, ErrInvalidGitURL) {
		t.Fatalf("expected loopback blocked without MINISCA_ALLOW_PRIVATE_GIT, got %v", err)
	}

	// 放行本地测试 HTTP 后，分别导出默认分支、指定分支与历史提交。
	t.Setenv("MINISCA_ALLOW_PRIVATE_GIT", "1")
	res1, err := ExportGitArchive(t.Context(), repoURL, "", outZip, DefaultLimits())
	if err != nil {
		t.Fatalf("ExportGitArchive default failed: %v", err)
	}
	if res1.Commit != commit1 && res1.Commit != commit2 {
		t.Fatalf("unexpected commit %q", res1.Commit)
	}

	// 导出 feature/v2 并交给 ImportZip 验证快照不含 .git/。
	zipV2 := filepath.Join(t.TempDir(), "v2.zip")
	res2, err := ExportGitArchive(t.Context(), repoURL, "feature/v2", zipV2, DefaultLimits())
	if err != nil {
		t.Fatalf("ExportGitArchive feature/v2 failed: %v", err)
	}
	if res2.Commit != commit2 {
		t.Fatalf("got commit %q, want %q", res2.Commit, commit2)
	}
	snap, err := ImportZip(zipV2, filepath.Join(t.TempDir(), "stage"), DefaultLimits())
	if err != nil {
		t.Fatalf("ImportZip(git archive) failed: %v", err)
	}
	if len(snap.Files) != 2 {
		t.Fatalf("expected 2 files in feature/v2 snapshot, got %+v", snap.Files)
	}
	for _, f := range snap.Files {
		if strings.HasPrefix(f.Path, ".git") {
			t.Fatalf("snapshot must not contain .git files: %s", f.Path)
		}
	}

	// 指定历史 Commit SHA。
	zipV1 := filepath.Join(t.TempDir(), "v1.zip")
	resCommit, err := ExportGitArchive(t.Context(), repoURL, commit1, zipV1, DefaultLimits())
	if err != nil {
		t.Fatalf("ExportGitArchive commit1 failed: %v", err)
	}
	if resCommit.Commit != commit1 {
		t.Fatalf("got commit %q, want %q", resCommit.Commit, commit1)
	}

	// 归档体积超限应拒绝并返回 ErrInvalidArchive。
	tinyLim := DefaultLimits()
	tinyLim.MaxZipBytes = 10
	if _, err := ExportGitArchive(t.Context(), repoURL, "feature/v2", filepath.Join(t.TempDir(), "tiny.zip"), tinyLim); !errors.Is(err, ErrInvalidArchive) {
		t.Fatalf("expected ErrInvalidArchive for oversized git archive, got %v", err)
	}
}
