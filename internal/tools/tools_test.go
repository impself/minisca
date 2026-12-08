package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/impself/minisca/internal/workspace"
)

// workspaceEntry 是测试里的清单条目别名，缩短构造。
type workspaceEntry = workspace.FileEntry

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// newTestService 把 files 写入临时目录并打开为快照根。内容与摘要真实
// 对应，不使用 mock。
func newTestService(t *testing.T, files map[string]string, scope Scope) *Service {
	t.Helper()
	return newTestServiceAt(t, files, scope, "")
}

// newTestServiceAt 允许指定覆盖持久化路径，测试跨进程累积。
func newTestServiceAt(t *testing.T, files map[string]string, scope Scope, coveragePath string) *Service {
	t.Helper()
	dir := t.TempDir()
	var entries []workspaceEntry
	for _, path := range sortedKeys(files) {
		full := filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(files[path]), 0o644); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(full)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		entries = append(entries, workspaceEntry{Path: path, Bytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:])})
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	svc, err := NewService(root, entries, scope, coveragePath)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func TestTreePaginationAndPrefix(t *testing.T) {
	files := map[string]string{
		"a/one.go": "package a\n", "a/two.go": "package a\n",
		"b/three.go": "package b\n", "c/four.go": "package c\n", "five.md": "# 五\n",
	}
	svc := newTestService(t, files, Scope{})

	first, err := svc.Tree("", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Total != 5 || len(first.Files) != 2 || first.Next != 2 {
		t.Fatalf("第一页不符: total=%d len=%d next=%d", first.Total, len(first.Files), first.Next)
	}
	second, err := svc.Tree("", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Files) != 2 || second.Next != 4 {
		t.Fatalf("第二页不符: %+v", second)
	}
	third, err := svc.Tree("", 4, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Files) != 1 || third.Next != 0 {
		t.Fatalf("末页应只剩 1 条且无继续位置: %+v", third)
	}

	sub, err := svc.Tree("a", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if sub.Total != 2 || sub.Files[0].Path != "a/one.go" {
		t.Fatalf("前缀过滤不符: %+v", sub)
	}
	// 目录自身也算命中条目语义下的前缀；无匹配前缀返回空。
	none, err := svc.Tree("missing", 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if none.Total != 0 || len(none.Files) != 0 {
		t.Fatalf("无匹配前缀应为空: %+v", none)
	}
}

func TestSearchHitsPagingAndSkips(t *testing.T) {
	longLine := strings.Repeat("needle ", 120)
	files := map[string]string{
		"a.go":    "needle one\nplain\nneedle two\n",
		"b.go":    longLine + "\n",
		"c.go":    "needle three\n",
		"bin.dat": "\x00binary needle\n",
	}
	svc := newTestService(t, files, Scope{DenyRead: []string{"c.go"}})

	// 分页：limit=2 后给出继续游标。
	page1, err := svc.Search("needle", "", 0, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page1.Hits) != 2 || !page1.HasMore {
		t.Fatalf("第一页应满页且标记继续: %+v", page1)
	}
	if page1.Hits[0].Path != "a.go" || page1.Hits[0].Line != 1 || page1.Hits[1].Line != 3 {
		t.Fatalf("命中位置不符: %+v", page1.Hits)
	}
	page2, err := svc.Search("needle", page1.NextPath, page1.NextLine, 10)
	if err != nil {
		t.Fatal(err)
	}
	// b.go 长行命中（截断标示），c.go 被 deny 跳过，bin.dat 非 UTF-8 跳过。
	if len(page2.Hits) != 1 || page2.Hits[0].Path != "b.go" || !page2.Hits[0].Truncated {
		t.Fatalf("第二页应只含长行命中: %+v", page2)
	}
	if page2.HasMore || page2.SkippedNonUTF != 1 || page2.SkippedDenied != 1 {
		t.Fatalf("跳过计数不符: %+v", page2)
	}

	// 零命中。
	none, err := svc.Search("not-exist-token", "", 0, 10)
	if err != nil || len(none.Hits) != 0 || none.HasMore {
		t.Fatalf("零命中不符: %+v err=%v", none, err)
	}
}

func TestReadBoundariesAndErrors(t *testing.T) {
	crlf := "line1\r\nline2\r\nlast\r\n"
	svc := newTestService(t, map[string]string{
		"small.go":   crlf,
		"plain.txt":  "only line\n",
		"secret.txt": "s\n",
		"bin.dat":    "\x00 not text\n",
	}, Scope{DenyRead: []string{"secret.txt"}})

	// CRLF 归一与末行读取。
	r, err := svc.Read("small.go", 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if r.TotalLines != 3 || r.Start != 2 || r.End != 3 {
		t.Fatalf("区间不符: %+v", r)
	}
	if r.Lines[0] != "2: line2" || r.Lines[1] != "3: last" {
		t.Fatalf("CRLF 应归一且行号正确: %q", r.Lines)
	}
	if r.Role != RolePrimary {
		t.Fatalf("默认范围应为 primary: %v", r.Role)
	}

	// 单行文件读取末行。
	one, err := svc.Read("plain.txt", 1, 1)
	if err != nil || one.Lines[0] != "1: only line" {
		t.Fatalf("单行读取不符: %+v err=%v", one, err)
	}

	// end 越行钳制到文件末行（small.go 共 3 行）。
	over, err := svc.Read("small.go", 1, 4)
	if err != nil || over.End != 3 || over.TotalLines != 3 {
		t.Fatalf("越行应钳制到末行: %+v err=%v", over, err)
	}

	for _, tc := range []struct {
		name       string
		path       string
		start, end int
		wantErr    error
	}{
		{"start 小于 1", "small.go", 0, 1, ErrLineRange},
		{"start 大于 end", "small.go", 2, 1, ErrLineRange},
		{"快照外", "../escape.go", 1, 1, ErrOutsideSnapshot},
		{"快照外绝对", "no/such.go", 1, 1, ErrOutsideSnapshot},
		{"目录前缀", "small.go/", 1, 1, ErrNotFile},
		{"禁止读取", "secret.txt", 1, 1, ErrReadDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.Read(tc.path, tc.start, tc.end)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("want %v, got %v", tc.wantErr, err)
			}
		})
	}

	if _, err := svc.Read("bin.dat", 1, 1); !errors.Is(err, ErrNotText) {
		t.Fatalf("非 UTF-8 应拒绝: %v", err)
	}
}

func TestSearchWithOptionsRegexContextAndPrefix(t *testing.T) {
	files := map[string]string{
		"src/a.java": "line1\nString sql = \"SELECT * FROM \" + user;\nstmt.executeQuery(sql);\nline4\n",
		"doc/b.txt":  "executeQuery mentioned in docs\n",
	}
	svc := newTestService(t, files, Scope{})

	res, err := svc.SearchWithOptions(SearchOptions{
		Needle:          `execute(query|update)\(`,
		Limit:           10,
		PathPrefix:      "src",
		Regex:           true,
		CaseInsensitive: true,
		ContextLines:    1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 1 || res.Hits[0].Path != "src/a.java" || res.Hits[0].Line != 3 {
		t.Fatalf("正则检索命中不符: %+v", res.Hits)
	}
	if len(res.Hits[0].Before) != 1 || len(res.Hits[0].After) != 1 {
		t.Fatalf("上下文行不符: before=%v after=%v", res.Hits[0].Before, res.Hits[0].After)
	}
	if _, err := svc.SearchWithOptions(SearchOptions{Needle: "[", Limit: 5, Regex: true}); err == nil {
		t.Fatalf("非法正则应返回错误")
	}
}

func TestReadLimitsAndLargeFile(t *testing.T) {
	// 超出 MaxReadLines 行确保触发行数上限；行宽放大触发 ReadMaxBytes 字节上限。
	var many []string
	for i := 1; i <= MaxReadLines+100; i++ {
		many = append(many, strings.Repeat("x", 20))
	}
	wideLen := ReadMaxBytes/4 + 500
	var wide []string
	for i := 1; i <= 5; i++ {
		wide = append(wide, strings.Repeat("w", wideLen))
	}
	// 超过 1 MiB 的文件：约 2.5 万行 × 48B。
	var big []string
	for i := 1; i <= 25000; i++ {
		big = append(big, "big line with fixed width padding 0123456789")
	}
	svc := newTestService(t, map[string]string{
		"many.txt": strings.Join(many, "\n") + "\n",
		"wide.txt": strings.Join(wide, "\n") + "\n",
		"big.txt":  strings.Join(big, "\n") + "\n",
	}, Scope{})

	r, err := svc.Read("many.txt", 1, MaxReadLines+100)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Truncated || r.End != MaxReadLines || r.ContinueLine != MaxReadLines+1 {
		t.Fatalf("行数上限不符: end=%d continue=%d", r.End, r.ContinueLine)
	}
	// 继续读取从 MaxReadLines+1 行开始。
	r2, err := svc.Read("many.txt", r.ContinueLine, MaxReadLines+80)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Start != MaxReadLines+1 || r2.End != MaxReadLines+80 {
		t.Fatalf("分段续读不符: %+v", r2)
	}

	w, err := svc.Read("wide.txt", 1, 5)
	if err != nil {
		t.Fatal(err)
	}
	if !w.Truncated || w.Bytes > ReadMaxBytes || len(w.Lines) != 3 || w.ContinueLine != 4 {
		t.Fatalf("字节上限不符: bytes=%d lines=%d continue=%d", w.Bytes, len(w.Lines), w.ContinueLine)
	}

	b, err := svc.Read("big.txt", 24000, 24000+MaxReadLines)
	if err != nil {
		t.Fatal(err)
	}
	// 请求 MaxReadLines+1 行，返回 MaxReadLines 行并给出继续位置；行宽约 54B 不会触发字节上限。
	if b.End != 24000+MaxReadLines-1 || len(b.Lines) != MaxReadLines || !b.Truncated || b.ContinueLine != 24000+MaxReadLines {
		t.Fatalf("大文件分段不符: end=%d lines=%d truncated=%v continue=%d",
			b.End, len(b.Lines), b.Truncated, b.ContinueLine)
	}
}

func TestReadContentChanged(t *testing.T) {
	dir := t.TempDir()
	full := filepath.Join(dir, "a.go")
	if err := os.WriteFile(full, []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(full)
	sum := sha256.Sum256(data)
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	svc, err := NewService(root, []workspaceEntry{{Path: "a.go", Bytes: 9, SHA256: hex.EncodeToString(sum[:])}}, Scope{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Read("a.go", 1, 1); err != nil {
		t.Fatal(err)
	}
	// 篡改磁盘内容后，摘要不再匹配快照。
	if err := os.WriteFile(full, []byte("tampered\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Read("a.go", 1, 1); !errors.Is(err, ErrContentChanged) {
		t.Fatalf("内容变化应拒绝: %v", err)
	}
}

func TestScopeRoles(t *testing.T) {
	svc := newTestService(t, map[string]string{
		"store/a.go": "x\n", "store/b.go": "x\n", "server.go": "x\n", "secret.go": "x\n",
	}, Scope{Focus: "鉴权", Analyze: []string{"store/"}, DenyRead: []string{"secret.go"}})

	for _, tc := range []struct {
		path    string
		allowed bool
		role    Role
	}{
		{"store/a.go", true, RolePrimary},
		{"server.go", true, RoleAuxiliary},
		{"secret.go", false, RoleDenied},
	} {
		allowed, role := svc.scope.ReadAccess(tc.path)
		if allowed != tc.allowed || role != tc.role {
			t.Fatalf("%s: want %v/%v got %v/%v", tc.path, tc.allowed, tc.role, allowed, role)
		}
	}
	// denied 文件的 Read 结果也带拒绝角色（供覆盖报告标记用户排除）。
	_, err := svc.Read("secret.go", 1, 1)
	if !errors.Is(err, ErrReadDenied) {
		t.Fatalf("deny 应拒绝读取: %v", err)
	}
	// analyze 外文件可读，角色为辅助取证。
	r, err := svc.Read("server.go", 1, 1)
	if err != nil || r.Role != RoleAuxiliary {
		t.Fatalf("辅助取证读取不符: %+v err=%v", r, err)
	}
}

func TestCoverageMergeAndReport(t *testing.T) {
	var hundred []string
	for i := 1; i <= 100; i++ {
		hundred = append(hundred, "l")
	}
	svc := newTestService(t, map[string]string{
		"a.go": strings.Join(hundred, "\n") + "\n",
		"b.go": "one\ntwo\nthree\n",
		"c.go": "x\n",
	}, Scope{Analyze: []string{"a.go", "b.go"}, DenyRead: []string{"c.go"}})

	if _, err := svc.Read("a.go", 1, 40); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Read("a.go", 41, 80); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Read("a.go", 20, 60); err != nil { // 与已读重叠
		t.Fatal(err)
	}
	if _, err := svc.Read("b.go", 1, 2); err != nil {
		t.Fatal(err)
	}

	report := map[string]FileReport{}
	for _, r := range svc.Coverage().Report() {
		report[r.Path] = r
	}
	a := report["a.go"]
	if len(a.Ranges) != 1 || a.Ranges[0] != [2]int{1, 80} {
		t.Fatalf("相邻+重叠应合并为 1-80: %+v", a.Ranges)
	}
	if a.ReadLines != 80 || a.TotalLines != 100 || !a.Partial {
		t.Fatalf("a.go 应为部分读取: read=%d total=%d partial=%v", a.ReadLines, a.TotalLines, a.Partial)
	}
	b := report["b.go"]
	if !b.Partial || b.ReadLines != 2 {
		t.Fatalf("b.go 应为部分读取 2 行: %+v", b)
	}
	c := report["c.go"]
	if c.Role != RoleDenied || c.ReadLines != 0 || c.TotalLines != 0 {
		t.Fatalf("c.go 应为用户排除且未读取: %+v", c)
	}
}

func TestCoverageContainsReadRanges(t *testing.T) {
	var sixty []string
	for i := 1; i <= 60; i++ {
		sixty = append(sixty, "l")
	}
	svc := newTestService(t, map[string]string{
		"a.go": strings.Join(sixty, "\n") + "\n",
		"b.go": "one\n",
	}, Scope{})
	if _, err := svc.Read("a.go", 1, 40); err != nil {
		t.Fatal(err)
	}
	if !svc.Coverage().Contains("a.go", 10, 20) {
		t.Fatal("已读区间内引用应有效")
	}
	if svc.Coverage().Contains("a.go", 30, 50) {
		t.Fatal("跨出已读区间的引用应无效")
	}
	if svc.Coverage().Contains("b.go", 1, 1) {
		t.Fatal("未读文件的引用应无效")
	}
	if svc.Coverage().Contains("no.go", 1, 1) {
		t.Fatal("快照外引用应无效")
	}
}

// TestCoveragePersistsAcrossProcesses 验证覆盖经文件在两个 Service 实例间
// 累积：第一个实例读取，第二个实例的报告含区间与总行数；快照外历史不并入。
func TestCoveragePersistsAcrossProcesses(t *testing.T) {
	var hundred []string
	for i := 1; i <= 100; i++ {
		hundred = append(hundred, "l")
	}
	files := map[string]string{
		"a.go": strings.Join(hundred, "\n") + "\n",
		"b.go": "one\n",
	}
	covPath := filepath.Join(t.TempDir(), "coverage.json")

	first := newTestServiceAt(t, files, Scope{}, covPath)
	if _, err := first.Read("a.go", 1, 40); err != nil {
		t.Fatal(err)
	}

	// 第二个实例（模拟新进程）：读取另一段后，报告应含两段合并。
	second := newTestServiceAt(t, files, Scope{}, covPath)
	if _, err := second.Read("a.go", 41, 80); err != nil {
		t.Fatal(err)
	}
	report := map[string]FileReport{}
	for _, r := range second.Coverage().Report() {
		report[r.Path] = r
	}
	a := report["a.go"]
	if len(a.Ranges) != 1 || a.Ranges[0] != [2]int{1, 80} {
		t.Fatalf("跨实例读取应合并为 1-80: %+v", a.Ranges)
	}
	if a.TotalLines != 100 {
		t.Fatalf("总行数应从持久化恢复: %+v", a)
	}
	if !second.Coverage().Contains("a.go", 10, 20) {
		t.Fatal("第一实例已读区间应支持引用核验")
	}

	// 快照外路径的历史记录不并入当前覆盖。
	if _, err := second.Read("b.go", 1, 1); err != nil {
		t.Fatal(err)
	}
	third := newTestServiceAt(t, map[string]string{"b.go": "one\n"}, Scope{}, covPath)
	for _, r := range third.Coverage().Report() {
		if r.Path == "a.go" {
			t.Fatalf("快照外文件 a.go 不应进入新快照覆盖: %+v", r)
		}
	}
}

// ── 审查回归：7 项发现的直接对应测试 ──

func TestScopeValidateRejectsUnusableEntries(t *testing.T) {
	paths := []string{"store/a.go", "server.go"}
	base := Scope{}

	for _, tc := range []struct{ name, entry string }{
		{"不存在目录", "missing-dir"},
		{"点斜杠前缀", "./store"},
		{"绝对路径", "/store"},
		{"反斜杠", "store\a.go"},
		{"父目录段", "../store"},
		{"纯斜杠", "/"},
		{"空条目", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := base
			scope.DenyRead = []string{tc.entry}
			err := scope.Validate(paths)
			if !errors.Is(err, ErrInvalidScope) {
				t.Fatalf("%s 应拒绝: %v", tc.name, err)
			}
		})
	}
	// 合法形式（含尾随斜杠的目录前缀）通过。
	ok := Scope{Analyze: []string{"store/"}, DenyRead: []string{"server.go"}}
	if err := ok.Validate(paths); err != nil {
		t.Fatalf("合法条目不应拒绝: %v", err)
	}
	// Service 构造同样校验。
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	bad := Scope{DenyRead: []string{"missing-dir"}}
	if _, err := NewService(root, []workspaceEntry{{Path: "a.go", Bytes: 2, SHA256: "x"}}, bad, ""); !errors.Is(err, ErrInvalidScope) {
		t.Fatalf("构造应拒绝无效范围: %v", err)
	}
}

func TestDeniedScopeRejectsReadAccess(t *testing.T) {
	files := map[string]string{"a.go": "one\ntwo\n", "secret.txt": "s\n"}
	// 历史上读过、但当前范围禁止的文件：读取范围按当前 Scope 判定。
	denied := Scope{DenyRead: []string{"a.go"}}
	second := newTestServiceAt(t, files, denied, "")
	if allowed, _ := denied.ReadAccess("a.go"); allowed {
		t.Fatal("当前禁止文件的引用依据应失效")
	}
	if _, err := second.Read("a.go", 1, 1); !errors.Is(err, ErrReadDenied) {
		t.Fatalf("当前禁止读取应拒绝: %v", err)
	}
}

func TestFirstLineOverByteLimitFails(t *testing.T) {
	long := strings.Repeat("l", ReadMaxBytes+1)
	svc := newTestService(t, map[string]string{"long.txt": long + "\n"}, Scope{})
	_, err := svc.Read("long.txt", 1, 1)
	if !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("首行超限应报错: %v", err)
	}
	// 错误路径不得登记覆盖。
	if svc.Coverage().Contains("long.txt", 1, 1) {
		t.Fatal("失败读取不应进入覆盖")
	}
}

func TestSearchFromLineDefaultAndNegative(t *testing.T) {
	svc := newTestService(t, map[string]string{"a.go": "hit\nmiddle\nhit\n"}, Scope{})
	// 缺省 0 与负数都从首行开始，不得 panic。
	for _, from := range []int{0, -1} {
		res, err := svc.Search("hit", "a.go", from, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Hits) != 2 || res.Hits[0].Line != 1 || res.Hits[1].Line != 3 {
			t.Fatalf("from-line=%d 应从头命中两处: %+v", from, res.Hits)
		}
	}
}

func TestLineCountForClamping(t *testing.T) {
	svc := newTestService(t, map[string]string{"three.txt": "1\n2\n3\n"}, Scope{})
	n, err := svc.LineCount("three.txt")
	if err != nil || n != 3 {
		t.Fatalf("行数不符: %d err=%v", n, err)
	}
	if _, err := svc.LineCount("no.go"); !errors.Is(err, ErrOutsideSnapshot) {
		t.Fatalf("快照外应拒绝: %v", err)
	}
}

func TestCorruptedCoverageStopsService(t *testing.T) {
	covPath := filepath.Join(t.TempDir(), "coverage.json")
	if err := os.WriteFile(covPath, []byte("{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	entries := []workspaceEntry{{Path: "a.go", Bytes: 4, SHA256: "x"}}
	_, err = NewService(root, entries, Scope{}, covPath)
	if !errors.Is(err, ErrCoverageState) {
		t.Fatalf("损坏覆盖应阻止构造: %v", err)
	}
	// 损坏文件保持原样，等待人工处理。
	raw, err := os.ReadFile(covPath)
	if err != nil || string(raw) != "{ not json" {
		t.Fatalf("损坏文件不应被改写: %q %v", raw, err)
	}
}

func TestConcurrentReadAndCoverageAtomicSave(t *testing.T) {
	covPath := filepath.Join(t.TempDir(), "coverage.json")
	files := map[string]string{
		"a.go": "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n",
		"b.go": "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n",
	}
	svc := newTestServiceAt(t, files, Scope{}, covPath)

	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			target := "a.go"
			if id%2 == 1 {
				target = "b.go"
			}
			for i := 1; i <= 10; i++ {
				if _, err := svc.Read(target, i, i); err != nil {
					errCh <- err
					return
				}
				_ = svc.Coverage().Report()
				_ = svc.Coverage().Contains(target, i, i)
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent read failed: %v", err)
	}
	loaded, err := LoadCoverage(covPath)
	if err != nil {
		t.Fatalf("coverage.json corrupted after concurrent writes: %v", err)
	}
	if len(loaded.Files["a.go"].Ranges) == 0 || len(loaded.Files["b.go"].Ranges) == 0 {
		t.Fatalf("expected non-empty coverage ranges: %+v", loaded.Files)
	}
}
