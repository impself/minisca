package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/impself/minisca/internal/workspace"
)

// TestPropertyReadClampingAndCoverageInvariants 属性测试：
// 覆盖历史 Bug (f1356af/6550e9b/4358cf7)：Read 越界钳制/倒置拒绝、Coverage 区间不变量与 Contains 边界、日志持久化等价性。
func TestPropertyReadClampingAndCoverageInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(20261209))
	dir := t.TempDir()
	covPath := filepath.Join(dir, "coverage.json")

	files := map[string]string{
		"empty.go": "",
		"one.go":   "line1\n",
		"ten.go":   "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n",
		"crlf.py":  "a\r\nb\r\nc\r\nd\r\n",
	}
	snapDir := filepath.Join(dir, "src")
	var entries []workspace.FileEntry
	for _, p := range sortedKeys(files) {
		full := filepath.Join(snapDir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(files[p]), 0o644); err != nil {
			t.Fatal(err)
		}
		raw := []byte(files[p])
		sum := sha256.Sum256(raw)
		entries = append(entries, workspace.FileEntry{
			Path: p, Bytes: int64(len(raw)), SHA256: hex.EncodeToString(sum[:]),
		})
	}

	root, err := os.OpenRoot(snapDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	svc, err := NewService(root, entries, Scope{}, covPath)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 参考模型：记录每个文件实际读到的行号集合
	refRead := map[string]map[int]bool{
		"empty.go": {}, "one.go": {}, "ten.go": {}, "crlf.py": {},
	}
	lineCounts := map[string]int{"empty.go": 0, "one.go": 1, "ten.go": 10, "crlf.py": 4}
	paths := []string{"empty.go", "one.go", "ten.go", "crlf.py"}

	for range 250 {
		p := paths[rng.Intn(len(paths))]
		total := lineCounts[p]
		start := rng.Intn(16) - 3 // [-3, 12]
		end := rng.Intn(18) - 2   // [-2, 15]

		res, rerr := svc.Read(p, start, end)
		valid := start >= 1 && end >= start && start <= total
		if !valid {
			if !errors.Is(rerr, ErrLineRange) {
				t.Fatalf("Read(%q, %d, %d) total=%d expected ErrLineRange, got %v", p, start, end, total, rerr)
			}
		} else {
			if rerr != nil {
				t.Fatalf("Read(%q, %d, %d) total=%d unexpected err: %v", p, start, end, total, rerr)
			}
			wantEnd := min(end, total)
			if res.Start != start || res.End != wantEnd || len(res.Lines) != wantEnd-start+1 {
				t.Fatalf("Read(%q, %d, %d) got [%d,%d] len=%d want [%d,%d]", p, start, end, res.Start, res.End, len(res.Lines), start, wantEnd)
			}
			for ln := res.Start; ln <= res.End; ln++ {
				refRead[p][ln] = true
			}
		}

		// 检查 Coverage.Contains 与参考模型完全一致（含倒置区间、负数、零区间）
		qStart := rng.Intn(14) - 2
		qEnd := rng.Intn(14) - 2
		wantContains := qStart >= 1 && qEnd >= qStart
		if wantContains {
			for ln := qStart; ln <= qEnd; ln++ {
				if !refRead[p][ln] {
					wantContains = false
					break
				}
			}
		}
		if got := svc.Coverage().Contains(p, qStart, qEnd); got != wantContains {
			t.Fatalf("Contains(%q, %d, %d) = %v, want %v (read=%v)", p, qStart, qEnd, got, wantContains, refRead[p])
		}
	}

	// 检查 Report 区间有序且互不重叠、不邻接
	for _, fr := range svc.Coverage().Report() {
		for i := range fr.Ranges {
			if fr.Ranges[i][0] < 1 || fr.Ranges[i][1] < fr.Ranges[i][0] {
				t.Fatalf("invalid range in %s: %v", fr.Path, fr.Ranges[i])
			}
			if i > 0 && fr.Ranges[i-1][1]+1 >= fr.Ranges[i][0] {
				t.Fatalf("non-disjoint/unmerged ranges in %s: %v", fr.Path, fr.Ranges)
			}
		}
	}

	// 验证 journal 回放 + Close 压缩后跨进程完全等价
	beforeReport := svc.Coverage().Report()
	loadedMid, err := LoadCoverage(covPath)
	if err != nil {
		t.Fatalf("mid LoadCoverage: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close compact: %v", err)
	}
	root2, err := os.OpenRoot(snapDir)
	if err != nil {
		t.Fatal(err)
	}
	defer root2.Close()
	svc2, err := NewService(root2, entries, Scope{}, covPath)
	if err != nil {
		t.Fatalf("reopen after compact: %v", err)
	}
	defer svc2.Close()
	afterReport := svc2.Coverage().Report()
	if len(beforeReport) != len(afterReport) {
		t.Fatalf("report length mismatch: %d vs %d", len(beforeReport), len(afterReport))
	}
	for i := range beforeReport {
		if !slices.Equal(beforeReport[i].Ranges, afterReport[i].Ranges) ||
			beforeReport[i].TotalLines != afterReport[i].TotalLines {
			t.Fatalf("persisted mismatch at %s: %+v vs %+v (mid=%+v)",
				beforeReport[i].Path, beforeReport[i], afterReport[i], loadedMid.Files[beforeReport[i].Path])
		}
	}
}

// TestPropertyScopeCompiledEquivalence 属性测试：
// 验证编译后的 Scope 与线性参考实现在任意路径/分析集/禁读集下完全等价，且 DenyRead 始终优先。
func TestPropertyScopeCompiledEquivalence(t *testing.T) {
	rng := rand.New(rand.NewSource(991122))
	pool := []string{
		"main.go", "go.mod",
		"pkg/a/handler.go", "pkg/a/sub/util.go", "pkg/b/db.go",
		"web/src/app.ts", "web/src/foo..bar.ts",
	}
	candidates := []string{
		"main.go", "pkg", "pkg/", "pkg/a", "pkg/a/", "pkg/a/sub", "pkg/b/db.go", "web/src",
	}
	for range 200 {
		var analyze, deny []string
		for _, c := range candidates {
			if rng.Intn(3) == 0 {
				analyze = append(analyze, c)
			}
			if rng.Intn(4) == 0 {
				deny = append(deny, c)
			}
		}
		sc := Scope{Analyze: analyze, DenyRead: deny}
		cs := sc.compile()
		if err := sc.Validate(pool); err != nil {
			t.Fatalf("valid scope rejected: %v (analyze=%v deny=%v)", err, analyze, deny)
		}
		for _, p := range pool {
			a1, r1 := sc.ReadAccess(p)
			a2, r2 := cs.readAccess(p)
			if a1 != a2 || r1 != r2 {
				t.Fatalf("ReadAccess(%q) mismatch: ref=(%v,%v) compiled=(%v,%v)", p, a1, r1, a2, r2)
			}
		}
	}
}

// TestPropertySearchPaginationAndCaseInsensitiveClip 属性测试：
// 覆盖历史 Bug (afc94cb/4358cf7) 与新发现的 CaseInsensitive clipLine 偏移 Bug：
// 分页续查必与全量无遗漏无重复等价，且超长行不区分大小写匹配片段必包含匹配文本。
func TestPropertySearchPaginationAndCaseInsensitiveClip(t *testing.T) {
	rng := rand.New(rand.NewSource(424242))
	files := map[string]string{}
	for i := range 12 {
		var b strings.Builder
		for ln := 1; ln <= 15; ln++ {
			if rng.Intn(3) == 0 {
				pad := strings.Repeat("x", rng.Intn(260))
				token := "SecretCall"
				if rng.Intn(2) == 0 {
					token = "secretcall"
				}
				fmt.Fprintf(&b, "%s%s_%d()\n", pad, token, ln)
			} else {
				fmt.Fprintf(&b, "noop_line_%d\n", ln)
			}
		}
		files[fmt.Sprintf("dir_%d/f_%02d.go", i%3, i)] = b.String()
	}
	svc := newTestService(t, files, Scope{})

	full, err := svc.SearchWithOptions(SearchOptions{
		Needle:          "SECRETCALL",
		Limit:           500,
		CaseInsensitive: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range full.Hits {
		if !strings.Contains(strings.ToLower(h.Snippet), "secretcall") {
			t.Fatalf("CaseInsensitive clipLine missed match in %s:%d: %q", h.Path, h.Line, h.Snippet)
		}
	}

	for limit := 1; limit <= 5; limit++ {
		var collected []SearchHit
		fromPath, fromLine := "", 0
		for steps := 0; steps < 200; steps++ {
			page, err := svc.SearchWithOptions(SearchOptions{
				Needle:          "SECRETCALL",
				FromPath:        fromPath,
				FromLine:        fromLine,
				Limit:           limit,
				CaseInsensitive: true,
			})
			if err != nil {
				t.Fatal(err)
			}
			collected = append(collected, page.Hits...)
			if !page.HasMore {
				break
			}
			fromPath, fromLine = page.NextPath, page.NextLine
		}
		if len(collected) != len(full.Hits) {
			t.Fatalf("limit=%d paginated count %d != full %d", limit, len(collected), len(full.Hits))
		}
		for i := range full.Hits {
			if collected[i].Path != full.Hits[i].Path || collected[i].Line != full.Hits[i].Line {
				t.Fatalf("limit=%d mismatch at %d: %+v vs %+v", limit, i, collected[i], full.Hits[i])
			}
		}
	}
}

// TestPropertyUTF8TruncationAndSemgrepRelativeRoot 属性测试：
// 证明 TruncateUTF8Bytes 永不损坏多字节 UTF-8，且相对路径 root 下 Semgrep 路径归一正确。
func TestPropertyUTF8TruncationAndSemgrepRelativeRoot(t *testing.T) {
	rng := rand.New(rand.NewSource(778899))
	alphabet := []rune{'a', 'B', '中', '文', '安', '全', '🚀', '\n', ' '}
	for range 300 {
		var b strings.Builder
		for range rng.Intn(80) {
			b.WriteRune(alphabet[rng.Intn(len(alphabet))])
		}
		s := b.String()
		maxB := rng.Intn(100)
		got := TruncateUTF8Bytes(s, maxB)
		if len(got) > maxB {
			t.Fatalf("len=%d exceeds maxB=%d", len(got), maxB)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 produced: %q", got)
		}
		if !strings.HasPrefix(s, got) {
			t.Fatalf("not a prefix: %q of %q", got, s)
		}
	}

	// 同盘符相对路径 snapDir 对绝对路径的归一化
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	relRoot := filepath.Join("tmp_rel_root")
	absTarget := filepath.Join(wd, relRoot, "pkg", "handler.go")
	if got := normalizeSemgrepPath(relRoot, absTarget); got != "pkg/handler.go" {
		t.Fatalf("normalizeSemgrepPath(%q, %q) = %q, want pkg/handler.go", relRoot, absTarget, got)
	}
}
