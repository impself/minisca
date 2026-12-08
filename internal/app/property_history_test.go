package app

import (
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"unicode/utf8"

	"github.com/impself/minisca/internal/workspace"
)

// TestPropertySarifChainsAndIncrementalDiffAndThinkingUTF8 属性测试：
// 覆盖历史 Bug (4cda3cd/f3e1daf/fefe687) 及隐藏前提修复：
// 1. sanitizeSarifAttackChains 永远只保留 >=2 个合法且无相邻重复的候选索引；
// 2. diffSnapshots 产出不相交有序集合，能无损还原变更；
// 3. liveThinkingHub 累计超过 64 KiB 中文增量后仍保持有效 UTF-8。
func TestPropertySarifChainsAndIncrementalDiffAndThinkingUTF8(t *testing.T) {
	rng := rand.New(rand.NewSource(202612))

	for range 200 {
		candCount := rng.Intn(10)
		numChains := rng.Intn(6)
		chains := make([]reportAttackChain, numChains)
		for i := range numChains {
			k := rng.Intn(8)
			idxs := make([]int, k)
			for j := range k {
				idxs[j] = rng.Intn(14) - 2
			}
			chains[i] = reportAttackChain{Title: fmt.Sprintf("ch-%d", i), CandidateIndices: idxs}
		}
		got := sanitizeSarifAttackChains(chains, candCount)
		for _, ch := range got {
			if len(ch.CandidateIndices) < 2 {
				t.Fatalf("chain with < 2 nodes leaked: %+v", ch)
			}
			for j, idx := range ch.CandidateIndices {
				if idx < 0 || idx >= candCount {
					t.Fatalf("out-of-bounds index %d for candCount=%d", idx, candCount)
				}
				if j > 0 && ch.CandidateIndices[j-1] == idx {
					t.Fatalf("adjacent duplicate index %d in %+v", idx, ch.CandidateIndices)
				}
			}
		}
	}

	// diffSnapshots 不变量
	for range 150 {
		baseMap := map[string]string{}
		headMap := map[string]string{}
		for i := range 20 {
			p := fmt.Sprintf("f_%02d.go", i)
			if rng.Intn(2) == 0 {
				baseMap[p] = fmt.Sprintf("h%d", rng.Intn(3))
			}
			if rng.Intn(2) == 0 {
				headMap[p] = fmt.Sprintf("h%d", rng.Intn(3))
			}
		}
		var baseFiles, headFiles []workspace.FileEntry
		for p, h := range baseMap {
			baseFiles = append(baseFiles, workspace.FileEntry{Path: p, SHA256: h})
		}
		for p, h := range headMap {
			headFiles = append(headFiles, workspace.FileEntry{Path: p, SHA256: h})
		}
		added, modified, deleted := diffSnapshots(baseFiles, headFiles)
		if !slices.IsSorted(added) || !slices.IsSorted(modified) || !slices.IsSorted(deleted) {
			t.Fatalf("diff slices not sorted")
		}
		reconstructed := map[string]string{}
		for p, h := range baseMap {
			reconstructed[p] = h
		}
		for _, p := range deleted {
			delete(reconstructed, p)
		}
		for _, p := range added {
			reconstructed[p] = headMap[p]
		}
		for _, p := range modified {
			reconstructed[p] = headMap[p]
		}
		if len(reconstructed) != len(headMap) {
			t.Fatalf("reconstructed count %d != head %d", len(reconstructed), len(headMap))
		}
		for p, h := range headMap {
			if reconstructed[p] != h {
				t.Fatalf("hash mismatch for %s: %q vs %q", p, reconstructed[p], h)
			}
		}
	}

	// liveThinkingHub 64 KiB 中文边界截断保 UTF-8 有效性
	svc := &Service{}
	lr := svc.liveRun("s1", "r1", "o1")
	lr.start("investigate")
	chunk := "正在分析权限绕过路径与跨文件数据流。"
	for range 1600 {
		lr.append(chunk)
	}
	snap, _, unsub := svc.SubscribeLiveThinking("s1")
	defer unsub()
	if snap == nil {
		t.Fatal("expected snapshot")
	}
	if len(snap.Delta) > maxLiveThinkingBytes || !utf8.ValidString(snap.Delta) {
		t.Fatalf("thinking snapshot corrupted: len=%d valid=%v", len(snap.Delta), utf8.ValidString(snap.Delta))
	}
}
