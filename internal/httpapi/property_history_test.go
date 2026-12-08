package httpapi

import (
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyBrowsePathValidation 属性测试：
// 确保 foo..bar.go 这类含双点的合法文件名不被误杀，而真正的路径穿越/反斜杠/空段必被拒绝。
func TestPropertyBrowsePathValidation(t *testing.T) {
	if !isSafeBrowsePath("web/src/foo..bar.ts") || !isSafeBrowsePath("a..b.go") {
		t.Fatal("legitimate double-dot filename was rejected")
	}
	rng := rand.New(rand.NewSource(314159))
	good := []string{"src", "foo..bar.go", ".env", "a_b.py", "v2.0"}
	bad := []string{"", ".", "..", "a\\b"}
	for range 200 {
		n := 1 + rng.Intn(4)
		segs := make([]string, n)
		expectOK := true
		for i := range n {
			if rng.Intn(4) == 0 {
				segs[i] = bad[rng.Intn(len(bad))]
				expectOK = false
			} else {
				segs[i] = good[rng.Intn(len(good))]
			}
		}
		p := strings.Join(segs, "/")
		if rng.Intn(6) == 0 {
			p = "/" + p
			expectOK = false
		}
		if got := isSafeBrowsePath(p); got != expectOK {
			t.Fatalf("isSafeBrowsePath(%q) = %v, want %v", p, got, expectOK)
		}
	}
}
