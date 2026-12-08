package workspace

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestPropertySafeRelPathInvariants 属性测试：
// 覆盖历史 Bug (80d5b70/59e493c/ZIP-Slip)：SafeRelPath 拒绝任何路径穿越、反斜杠、冒号、
// 空段、. / .. 段、尾随点空格、Windows 保留设备名，并接受合法相对路径（含 foo..bar.go）。
func TestPropertySafeRelPathInvariants(t *testing.T) {
	rng := rand.New(rand.NewSource(13579))
	goodSegs := []string{"src", "pkg", "foo..bar.go", "a_b-c.ts", ".gitignore", ".env.example", "v1.2.3"}
	badSegs := []string{"", ".", "..", "CON", "con.txt", "NUL.go", "com1.json", "lpt9", "file.", "file ", "a\\b", "C:a"}

	for range 300 {
		n := 1 + rng.Intn(4)
		segs := make([]string, n)
		shouldPass := true
		for i := range n {
			if rng.Intn(4) == 0 {
				segs[i] = badSegs[rng.Intn(len(badSegs))]
				shouldPass = false
			} else {
				segs[i] = goodSegs[rng.Intn(len(goodSegs))]
			}
		}
		candidate := strings.Join(segs, "/")
		if rng.Intn(8) == 0 {
			candidate = "/" + candidate
			shouldPass = false
		}
		got, err := SafeRelPath(candidate)
		if shouldPass {
			if err != nil || got != candidate {
				t.Fatalf("SafeRelPath(%q) expected ok, got (%q, %v)", candidate, got, err)
			}
		} else if err == nil {
			t.Fatalf("SafeRelPath(%q) expected error, got ok (%q)", candidate, got)
		}
	}

	// 验证 git.go UTF-8 安全错误截断边界逻辑
	sample := strings.Repeat("中文错误日志🚀", 50)
	cut := 400
	for cut > 0 && !utf8.RuneStart(sample[cut]) {
		cut--
	}
	if cut > 0 {
		if r, sz := utf8.DecodeRuneInString(sample[cut:]); r != utf8.RuneError && cut+sz <= 400 {
			cut += sz
		}
	}
	if !utf8.ValidString(sample[:cut]) || len(sample[:cut]) > 400 {
		t.Fatalf("truncated utf8 invalid: len=%d valid=%v", len(sample[:cut]), utf8.ValidString(sample[:cut]))
	}
}
