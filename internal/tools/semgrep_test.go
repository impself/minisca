package tools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSemgrepFindingsZeroUnsupportedAndFailures(t *testing.T) {
	// 1. 有命中 + 禁止读取内容严格剔除 + 命中不计入已读覆盖。
	files := map[string]string{
		"cli.py":  "import subprocess\nsubprocess.call('ls', shell=True)\n",
		"safe.py": "import subprocess\nsubprocess.call(['ls'], shell=False)\n",
		"deny.py": "import pickle\npickle.loads(b'x')\n",
		"note.md": "# plain markdown\n",
	}
	svc := newTestService(t, files, Scope{DenyRead: []string{"deny.py"}})

	res, err := svc.Semgrep(t.Context(), SemgrepOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "ok" || res.RulesVersion != SemgrepRulesVersion || res.RulesDigest == "" {
		t.Fatalf("期望 status=ok 且携带固定规则版本与摘要：%#v", res)
	}
	if res.SkippedDenied != 1 || res.UnsupportedFiles != 1 || res.ScannedFiles != 2 {
		t.Fatalf("文件统计不符：%#v", res)
	}
	if len(res.Findings) != 1 || res.Findings[0].Path != "cli.py" || !strings.Contains(res.Findings[0].RuleID, "cwe78") {
		t.Fatalf("期望仅命中 cli.py cwe78，实际：%#v", res.Findings)
	}
	for _, cr := range svc.Coverage().Report() {
		if cr.ReadLines != 0 {
			t.Fatalf("Semgrep 不应写入覆盖记录：%#v", cr)
		}
	}

	// 2. 单文件参数校验：禁止文件返回 ErrReadDenied，快照外返回 ErrOutsideSnapshot。
	if _, err := svc.Semgrep(t.Context(), SemgrepOptions{Path: "deny.py"}); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("禁止读取单文件应返回 ErrReadDenied，实际 %v", err)
	}
	if _, err := svc.Semgrep(t.Context(), SemgrepOptions{Path: "missing.py"}); !errors.Is(err, ErrOutsideSnapshot) {
		t.Fatalf("快照外路径应返回 ErrOutsideSnapshot，实际 %v", err)
	}

	// 3. 零告警：安全文件必须明确返回 ok + findings=[]。
	zeroRes, err := svc.Semgrep(t.Context(), SemgrepOptions{Path: "safe.py"})
	if err != nil {
		t.Fatal(err)
	}
	if zeroRes.Status != "ok" || len(zeroRes.Findings) != 0 {
		t.Fatalf("安全文件应返回 ok + 零命中，实际 %#v", zeroRes)
	}

	// 4. 未支持语言：纯 markdown 必须返回 unsupported，不得伪装成 ok。
	unsupRes, err := svc.Semgrep(t.Context(), SemgrepOptions{Path: "note.md"})
	if err != nil {
		t.Fatal(err)
	}
	if unsupRes.Status != "unsupported" {
		t.Fatalf("纯 markdown 应返回 unsupported，实际 %#v", unsupRes)
	}

	// 5. 进程缺失或失败：必须明确返回 failed，绝不返回 ok。
	failRes, err := svc.Semgrep(t.Context(), SemgrepOptions{
		Path:    "cli.py",
		BinPath: "no-such-semgrep-binary-xyz",
	})
	if err != nil {
		t.Fatal(err)
	}
	if failRes.Status != "failed" || failRes.Error == "" {
		t.Fatalf("无效二进制应返回 failed，实际 %#v", failRes)
	}

	// 6. 超时同样归档为 failed。
	ctx, cancel := context.WithTimeout(t.Context(), 1*time.Nanosecond)
	defer cancel()
	time.Sleep(2 * time.Millisecond)
	toRes, err := svc.Semgrep(ctx, SemgrepOptions{Path: "cli.py"})
	if err != nil {
		t.Fatal(err)
	}
	if toRes.Status != "failed" {
		t.Fatalf("超时应返回 failed，实际 %#v", toRes)
	}
}

// TestSemgrepPartialScanCountsActualPaths：错误与命中并存记 partial，
// scanned_files 按实际扫描路径计数；零命中零扫描的错误仍记 failed。
func TestSemgrepPartialScanCountsActualPaths(t *testing.T) {
	files := map[string]string{
		"cli.py":    "import subprocess\nsubprocess.call('ls', shell=True)\n",
		"safe.py":   "import subprocess\nsubprocess.call(['ls'], shell=False)\n",
		"broken.py": "def (:\n",
	}
	svc := newTestService(t, files, Scope{})
	fileLines := map[string][]string{
		"cli.py":  {"import subprocess", "subprocess.call('ls', shell=True)"},
		"safe.py": {"import subprocess", "subprocess.call(['ls'], shell=False)"},
	}

	// 个别文件解析失败但其余文件完成扫描：partial 而非「成功零告警」。
	res := SemgrepResult{Findings: []SemgrepFinding{}, ScannedFiles: 3}
	svc.applySemgrepJSON(&res, []byte(`{
		"version": "1.171.0",
		"results": [{"check_id": "minisca.python.audit-shell.subprocess-call",
		             "path": "cli.py", "start": {"line": 2}, "end": {"line": 2},
		             "extra": {"message": "shell=True", "severity": "WARNING",
		                       "metadata": {"cwe": "CWE-78"}}}],
		"errors": [{"message": "Parse error: broken.py"}],
		"paths": {"scanned": ["cli.py", "safe.py"]}
	}`), fileLines, 50)
	if res.Status != "partial" || res.Error == "" {
		t.Fatalf("部分失败应记 partial 并保留错误：%#v", res)
	}
	if res.ScannedFiles != 2 {
		t.Fatalf("scanned_files 应按实际扫描路径计 2：%d", res.ScannedFiles)
	}
	if len(res.Findings) != 1 || res.Findings[0].Path != "cli.py" || res.Findings[0].Snippet == "" {
		t.Fatalf("部分失败下命中线索应保留并带片段：%#v", res.Findings)
	}

	// 无命中且无扫描路径的错误仍是整体失败，不得伪装成零告警。
	res2 := SemgrepResult{Findings: []SemgrepFinding{}, ScannedFiles: 1}
	svc.applySemgrepJSON(&res2, []byte(`{"errors": [{"message": "Fatal: rules missing"}]}`), fileLines, 50)
	if res2.Status != "failed" || len(res2.Findings) != 0 {
		t.Fatalf("零命中零扫描的错误应记 failed：%#v", res2)
	}

	// 显式空列表 paths.scanned：实际扫描数为零，不保留待扫描数；
	// 输出缺少该字段（nil）时才保留待扫描数。
	res3 := SemgrepResult{Findings: []SemgrepFinding{}, ScannedFiles: 3}
	svc.applySemgrepJSON(&res3, []byte(`{"results": [], "paths": {"scanned": []}}`), fileLines, 50)
	if res3.Status != "ok" || res3.ScannedFiles != 0 {
		t.Fatalf("显式空扫描列表应记零：%#v", res3)
	}
	res4 := SemgrepResult{Findings: []SemgrepFinding{}, ScannedFiles: 3}
	svc.applySemgrepJSON(&res4, []byte(`{"results": []}`), fileLines, 50)
	if res4.Status != "ok" || res4.ScannedFiles != 3 {
		t.Fatalf("缺少 paths.scanned 字段应保留待扫描数：%#v", res4)
	}
}

func TestSemgrepChildEnvBlocksSecrets(t *testing.T) {
	t.Setenv("MINISCA_GATEWAY_TOKEN", "gw-secret-token")
	t.Setenv("MINISCA_REDIS_ADDR", "redis:6379")
	t.Setenv("MINISCA_API_KEY", "sk-secret")
	t.Setenv("MINISCA_PG_DSN", "postgres://user:pass@db/minisca")

	env, cleanup := semgrepChildEnv()
	defer cleanup()
	joined := strings.Join(env, "\n")
	for _, secret := range []string{"MINISCA_GATEWAY_TOKEN", "gw-secret-token", "MINISCA_REDIS_ADDR", "MINISCA_API_KEY", "MINISCA_PG_DSN"} {
		if strings.Contains(joined, secret) {
			t.Fatalf("semgrepChildEnv leaked %q", secret)
		}
	}
}
