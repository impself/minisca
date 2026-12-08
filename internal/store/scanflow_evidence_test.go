package store

import (
	"strings"
	"testing"
	"time"
)

func TestWorkItemEvidenceFromSQLGuardsPrefixCollisions(t *testing.T) {
	if !strings.Contains(workItemEvidenceFrom, "starts_with(re.work_id, w.work_key || '/')") {
		t.Fatalf("workItemEvidenceFrom must match sub-work prefix safely: %s", workItemEvidenceFrom)
	}
	if !strings.Contains(workItemEvidenceFrom, "NOT EXISTS") {
		t.Fatalf("workItemEvidenceFrom must guard against independent child work_items collisions: %s", workItemEvidenceFrom)
	}
}

func TestEventHubIsolatesScanAndAgentChannels(t *testing.T) {
	var hub eventHub
	scanCh, unsubScan := hub.subscribe(nil, "scan:same-id")
	agentCh, unsubAgent := hub.subscribe(nil, "agent:same-id")
	defer unsubScan()
	defer unsubAgent()

	hub.notify("agent:same-id")
	select {
	case <-agentCh:
	case <-time.After(time.Second):
		t.Fatal("agent subscriber should receive agent notification")
	}
	select {
	case <-scanCh:
		t.Fatal("scan subscriber must not receive agent notification")
	default:
	}

	// notifyAll 用于 LISTEN 首次建连或断线重连后唤醒全部订阅者，防止建连窗口漏事件。
	hub.notifyAll()
	select {
	case <-scanCh:
	case <-time.After(time.Second):
		t.Fatal("notifyAll should wake scan subscriber")
	}
	select {
	case <-agentCh:
	case <-time.After(time.Second):
		t.Fatal("notifyAll should wake agent subscriber")
	}
	hub.close()
}

// TestWorkItemEvidenceFromPrefixIntegrationPG 在真实 PostgreSQL 下验证：
// 1. finalize 检视器能聚合 finalize/A-1 与 finalize/A-2 的仲裁证据；
// 2. I1 检视器只统计 I1 自身证据，绝不误匹配 I1/V-C1、I1/S1 或 I10。
func TestWorkItemEvidenceFromPrefixIntegrationPG(t *testing.T) {
	st := newTestStore(t)
	ctx := t.Context()

	task, err := st.CreateTask(ctx, TaskInput{Goal: "证据归属前缀验证"})
	if err != nil {
		t.Fatal(err)
	}
	snapDigest := "snap-ev-prefix-test"
	if err := st.MarkTaskReady(ctx, task.ID, "/tmp/snap", snapDigest, 1); err != nil {
		t.Fatal(err)
	}
	runID, err := st.StartReviewWithBudget(ctx, ReviewRunInput{
		TaskID:         task.ID,
		Model:          "test-model",
		SnapshotDigest: snapDigest,
		ComposedGoal:   "证据归属前缀验证",
	})
	if err != nil {
		t.Fatal(err)
	}

	insertWork := func(kind, key string) string {
		t.Helper()
		var id string
		err := st.pool.QueryRow(ctx,
			`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status, pending_deps, payload)
			 VALUES ($1::uuid, $2::uuid, $3, $4, 1, 'succeeded', 0, '{}'::jsonb) RETURNING id::text`,
			task.ID, runID, kind, key).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	idI1 := insertWork("investigate", "I1")
	idI1V := insertWork("verify", "I1/V-C1")
	idI1S := insertWork("investigate", "I1/S1")
	idI10 := insertWork("investigate", "I10")
	idFin := insertWork("finalize", "finalize")

	recordEv := func(path string, start int, role, workID string) {
		t.Helper()
		if _, err := st.RecordEvidence(ctx, runID, Evidence{
			SnapshotDigest: snapDigest,
			Path:           path,
			StartLine:      start,
			EndLine:        start + 5,
			ContentSHA256:  "sha-" + path,
			Role:           role,
			WorkID:         workID,
		}); err != nil {
			t.Fatal(err)
		}
	}
	recordEv("i1.go", 1, "worker", "I1")
	recordEv("i1_v.go", 1, "verifier", "I1/V-C1")
	recordEv("i1_s.go", 1, "worker", "I1/S1")
	recordEv("i10.go", 1, "worker", "I10")
	recordEv("arb1.go", 10, "arbiter", "finalize/A-1")
	recordEv("arb2.go", 20, "arbiter", "finalize/A-2")

	check := func(workID string, wantPaths ...string) {
		t.Helper()
		detail, err := st.InspectWorkItem(ctx, task.ID, runID, workID)
		if err != nil {
			t.Fatal(err)
		}
		if detail.WorkItem.EvidenceCount != len(wantPaths) || len(detail.Evidence) != len(wantPaths) {
			t.Fatalf("work %s (%s) evidence count=%d items=%+v, want %v",
				detail.WorkItem.WorkKey, workID, detail.WorkItem.EvidenceCount, detail.Evidence, wantPaths)
		}
		for i, want := range wantPaths {
			if detail.Evidence[i].Path != want {
				t.Fatalf("work %s evidence[%d].Path = %q, want %q", detail.WorkItem.WorkKey, i, detail.Evidence[i].Path, want)
			}
		}
	}

	check(idI1, "i1.go")
	check(idI1V, "i1_v.go")
	check(idI1S, "i1_s.go")
	check(idI10, "i10.go")
	check(idFin, "arb1.go", "arb2.go")
}
