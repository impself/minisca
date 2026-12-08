package app

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/jackc/pgx/v5"
)

func TestWorkStageGatewaySubKeyRequestPrefix(t *testing.T) {
	base := &workStageGateway{}
	if got := base.requestPrefix("work-orig-1"); got != "scanflow-work/work-orig-1/" {
		t.Fatalf("unexpected base prefix: %q", got)
	}
	sub1 := &workStageGateway{subKey: "A-1"}
	sub2 := &workStageGateway{subKey: "A-2"}
	p1 := sub1.requestPrefix("work-orig-1")
	p2 := sub2.requestPrefix("work-orig-1")
	if p1 != "scanflow-work/work-orig-1/sub/A-1/" || p2 != "scanflow-work/work-orig-1/sub/A-2/" {
		t.Fatalf("unexpected sub prefixes: %q, %q", p1, p2)
	}
	// 两者互不为前缀，同时都满足 workItemCallsFrom 的 LIKE 'scanflow-work/<origID>/%' 查询。
	if strings.HasPrefix(p1, p2) || strings.HasPrefix(p2, p1) {
		t.Fatalf("sub prefixes must be isolated: %q vs %q", p1, p2)
	}
	for _, p := range []string{p1, p2} {
		if !strings.HasPrefix(p, store.ScanFlowWorkRequestPrefix+"work-orig-1/") {
			t.Fatalf("sub prefix %q must match workItemCallsFrom parent prefix", p)
		}
	}
}

func makeDisputedTestCandidates(n int) []map[string]any {
	cands := make([]map[string]any, 0, n)
	for i := range n {
		path := fmt.Sprintf("pkg/file_%d.go", i+1)
		cands = append(cands, map[string]any{
			"title": fmt.Sprintf("Cand %d", i+1),
			"cwe":   "CWE-89",
			"location": map[string]any{
				"path":  path,
				"start": 10,
				"end":   20,
			},
			"description": fmt.Sprintf("desc %d", i+1),
			"refs": []any{
				map[string]any{"path": path, "start": 10, "end": 20, "evidence_id": fmt.Sprintf("ev-w-%d", i+1)},
			},
			"verification_review": map[string]any{
				"status":           "disputed",
				"worker_verdict":   "candidate",
				"verifier_verdict": "exclude",
				"reason":           fmt.Sprintf("verifier dissent %d", i+1),
			},
		})
	}
	return cands
}

func TestArbitrateDisputedCandidatesParallelSpeedupAndOrder(t *testing.T) {
	lease := scanflow.Lease{
		WorkKey:        "finalize",
		SnapshotDigest: "snap-arb-test",
	}
	run := store.Run{ComposedGoal: "并行仲裁验证"}

	makeExec := func(delay time.Duration, seenSubKeys *sync.Map, peakConc *atomic.Int32) arbitrationStageRunner {
		var cur atomic.Int32
		return func(ctx context.Context, subKey string, payloadRaw jsonv1.RawMessage) (map[string]jsonv1.RawMessage, error) {
			now := cur.Add(1)
			for {
				prev := peakConc.Load()
				if now <= prev || peakConc.CompareAndSwap(prev, now) {
					break
				}
			}
			defer cur.Add(-1)

			seenSubKeys.Store(subKey, true)
			time.Sleep(delay)

			var req struct {
				Target scanFlowLocation `json:"target_location"`
			}
			if err := json.Unmarshal(payloadRaw, &req); err != nil {
				return nil, err
			}
			decision := "uphold"
			switch subKey {
			case "A-2":
				decision = "reject"
			case "A-4":
				decision = "uncertain"
			}
			arb := scanFlowVerifierVerdict{
				Decision: decision,
				Reason:   "reason-" + subKey,
				Refs: []reportRef{{
					Path:       req.Target.Path,
					Start:      req.Target.Start,
					End:        req.Target.End,
					EvidenceID: "ev-arb-" + subKey,
				}},
			}
			raw, err := json.Marshal(arb)
			if err != nil {
				return nil, err
			}
			return map[string]jsonv1.RawMessage{"arbitration": raw}, nil
		}
	}

	var seqKeys sync.Map
	var seqPeak atomic.Int32
	t0 := time.Now()
	keptSeq, exclSeq, _ := arbitrateDisputedCandidatesWith(
		t.Context(), lease, run, tools.Scope{},
		makeDisputedTestCandidates(4), nil, nil, 1,
		makeExec(50*time.Millisecond, &seqKeys, &seqPeak),
	)
	seqElapsed := time.Since(t0)

	var parKeys sync.Map
	var parPeak atomic.Int32
	t1 := time.Now()
	keptPar, exclPar, _ := arbitrateDisputedCandidatesWith(
		t.Context(), lease, run, tools.Scope{},
		makeDisputedTestCandidates(4), nil, nil, 4,
		makeExec(50*time.Millisecond, &parKeys, &parPeak),
	)
	parElapsed := time.Since(t1)

	if parPeak.Load() < 2 {
		t.Fatalf("expected concurrent arbitration peak >= 2, got %d", parPeak.Load())
	}
	if parElapsed >= seqElapsed*2/3 {
		t.Fatalf("parallel arbitration (%v) should be significantly faster than serial (%v)", parElapsed, seqElapsed)
	}
	if len(keptPar) != 3 || len(exclPar) != 1 {
		t.Fatalf("unexpected counts kept=%d excl=%d", len(keptPar), len(exclPar))
	}
	// 确定性顺序校验：保持 Cand 1 -> Cand 3 -> Cand 4，Cand 2 移入 excluded
	wantTitles := []string{"Cand 1", "Cand 3", "Cand 4"}
	for i, want := range wantTitles {
		if keptPar[i]["title"] != want || keptSeq[i]["title"] != want {
			t.Fatalf("order mismatch at %d: par=%v seq=%v want=%s", i, keptPar[i]["title"], keptSeq[i]["title"], want)
		}
	}
	if exclPar[0]["title"] != "Cand 2" || exclSeq[0]["title"] != "Cand 2" {
		t.Fatalf("unexpected excluded: par=%v seq=%v", exclPar[0]["title"], exclSeq[0]["title"])
	}
	for _, key := range []string{"A-1", "A-2", "A-3", "A-4"} {
		if _, ok := parKeys.Load(key); !ok {
			t.Fatalf("missing subKey %s", key)
		}
	}
	t.Logf("4 条仲裁串行 %v vs 4 路并行 %v (峰值并发 %d，加速 %.2fx)", seqElapsed, parElapsed, parPeak.Load(), float64(seqElapsed)/float64(parElapsed))
}

// TestWorkStageGatewaySubKeyParallelAuthorizePG 在真实 PostgreSQL 下验证同一 finalize 工作项的
// 多个 subKey 可并发授权不冲突、同 subKey 未结算仍防重发、过期 fencing_token 仍被拒绝且
// InspectWorkItem 正确聚合所有子作用域模型调用。
func TestWorkStageGatewaySubKeyParallelAuthorizePG(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	archive := writeProbeArchive(t, "00-denied.go")
	imported, err := s.ImportTask(ctx, archive, ScanInput{Goal: "并行仲裁子作用域授权验证"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{
		TaskID:         imported.Task.ID,
		Model:          "arbiter-test-model",
		SnapshotDigest: *imported.Task.SourceDigest,
		ComposedGoal:   "并行仲裁子作用域授权验证",
	})
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(s.Store.Pool())
	planLease, ok, err := flow.ClaimNext(ctx, "test-worker", time.Minute, runID)
	if err != nil || !ok {
		t.Fatalf("claim plan failed: ok=%v err=%v", ok, err)
	}
	if _, _, err := flow.CommitEffect(ctx, planLease, "plan:"+planLease.WorkID, []byte(`{}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, planLease.Run, []scanflow.Item{{Key: "I1", Payload: []byte(`{}`)}})
	}); err != nil {
		t.Fatal(err)
	}
	invLease, ok, err := flow.ClaimNext(ctx, "test-worker", time.Minute, runID)
	if err != nil || !ok {
		t.Fatalf("claim investigate failed: ok=%v err=%v", ok, err)
	}
	if _, _, err := flow.CommitEffect(ctx, invLease, "inv:"+invLease.WorkID, []byte(`{}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, invLease.Run, invLease.WorkKey, nil)
	}); err != nil {
		t.Fatal(err)
	}
	finLease, ok, err := flow.ClaimNext(ctx, "test-worker", time.Minute, runID)
	if err != nil || !ok || finLease.Kind != "finalize" {
		t.Fatalf("claim finalize failed: ok=%v kind=%s err=%v", ok, finLease.Kind, err)
	}

	gate := modelgate.New(s.Store.Pool())
	gw1 := &workStageGateway{service: s, lease: finLease, gate: gate, subKey: "A-1"}
	gw2 := &workStageGateway{service: s, lease: finLease, gate: gate, subKey: "A-2"}

	// 两个不同 subKey 可同时存在未结算调用（不互相阻塞）
	d1, err := gw1.authorize(ctx, imported.Task.ID, runID, "req-1", "arbitrate", 100, "test-m", "")
	if err != nil || d1.CallID == "" {
		t.Fatalf("subKey A-1 authorize failed: %+v err=%v", d1, err)
	}
	d2, err := gw2.authorize(ctx, imported.Task.ID, runID, "req-1", "arbitrate", 120, "test-m", "")
	if err != nil || d2.CallID == "" {
		t.Fatalf("subKey A-2 authorize should succeed concurrently with A-1: %+v err=%v", d2, err)
	}
	// 同 subKey 未结算时仍禁止重发
	if _, err := gw1.authorize(ctx, imported.Task.ID, runID, "req-2", "arbitrate", 100, "test-m", ""); err == nil {
		t.Fatal("same subKey A-1 with unsettled call must reject duplicate send")
	}

	p1, c1, p2, c2 := 100, 20, 120, 30
	if err := gate.Complete(ctx, d1.CallID, &p1, &c1, nil); err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(ctx, d2.CallID, &p2, &c2, nil); err != nil {
		t.Fatal(err)
	}

	// 过期 fencing_token 校验不回归
	staleLease := finLease
	staleLease.FencingToken--
	staleGW := &workStageGateway{service: s, lease: staleLease, gate: gate, subKey: "A-3"}
	if _, err := staleGW.authorize(ctx, imported.Task.ID, runID, "req-stale", "arbitrate", 50, "test-m", ""); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("stale fencing_token must be rejected, got %v", err)
	}

	// InspectWorkItem 必须聚合 finalize 下所有子作用域模型调用
	detail, err := s.Store.InspectWorkItem(ctx, imported.Task.ID, runID, finLease.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.WorkItem.CallCount != 2 || detail.WorkItem.TotalTokens != 270 || len(detail.ModelCalls) != 2 {
		t.Fatalf("finalize inspection must aggregate subKey calls: %+v", detail)
	}
}

func BenchmarkArbitrateSerialVsParallel(b *testing.B) {
	lease := scanflow.Lease{WorkKey: "finalize", SnapshotDigest: "snap-bench"}
	run := store.Run{ComposedGoal: "仲裁并发基准"}
	exec := func(ctx context.Context, subKey string, payloadRaw jsonv1.RawMessage) (map[string]jsonv1.RawMessage, error) {
		time.Sleep(15 * time.Millisecond)
		var req struct {
			Target scanFlowLocation `json:"target_location"`
		}
		_ = json.Unmarshal(payloadRaw, &req)
		raw, _ := json.Marshal(scanFlowVerifierVerdict{
			Decision: "uphold",
			Reason:   "confirmed",
			Refs:     []reportRef{{Path: req.Target.Path, Start: req.Target.Start, End: req.Target.End, EvidenceID: "ev-" + subKey}},
		})
		return map[string]jsonv1.RawMessage{"arbitration": raw}, nil
	}

	b.Run("Serial_1Worker_4Candidates", func(b *testing.B) {
		for b.Loop() {
			arbitrateDisputedCandidatesWith(b.Context(), lease, run, tools.Scope{},
				makeDisputedTestCandidates(4), nil, nil, 1, exec)
		}
	})

	b.Run("Parallel_4Workers_4Candidates", func(b *testing.B) {
		for b.Loop() {
			arbitrateDisputedCandidatesWith(b.Context(), lease, run, tools.Scope{},
				makeDisputedTestCandidates(4), nil, nil, 4, exec)
		}
	})
}
