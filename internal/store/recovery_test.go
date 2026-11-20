package store

import "testing"

func TestRecoverInterruptedScansAndChat(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	st := &Store{pool: pool}
	ctx := t.Context()
	importing, err := st.CreateTask(ctx, TaskInput{StartPending: true})
	if err != nil {
		t.Fatal(err)
	}
	ready, err := st.CreateTask(ctx, TaskInput{StartPending: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkTaskReady(ctx, ready.ID, "test/source", "ready-digest", 1); err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateAgentSession(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	callID, err := st.StartAgentCall(ctx, session.ID, "回归检查", "pending-1")
	if err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if _, err := st.RecoverInterruptedRuns(ctx); err != nil {
			t.Fatal(err)
		}
		if err := st.RecoverInterruptedAgentCalls(ctx); err != nil {
			t.Fatal(err)
		}
	}
	imported, err := st.GetTask(ctx, importing.ID)
	if err != nil || imported.ImportStatus != "failed" {
		t.Fatalf("导入终态=%q err=%v", imported.ImportStatus, err)
	}
	prepared, err := st.GetTask(ctx, ready.ID)
	if err != nil || prepared.ImportStatus != "ready" || prepared.SourceDigest == nil || *prepared.SourceDigest != "ready-digest" {
		t.Fatalf("应保留已就绪的快照：%+v err=%v", prepared, err)
	}
	events, err := st.ListScanEvents(ctx, ready.ID, 0, 10)
	if err != nil || len(events) != 3 || events[2].Type != "scan.failed" {
		t.Fatalf("应只有一条审查启动失败事件：%+v err=%v", events, err)
	}
	calls, err := st.AgentModelCalls(ctx, session.ID, 10)
	if err != nil || len(calls) != 1 || calls[0].ID != callID || calls[0].Status != "unknown" {
		t.Fatalf("中断的原请求应保留为 unknown：%+v err=%v", calls, err)
	}
	messages, err := st.AgentMessages(ctx, session.ID, 10)
	if err != nil || len(messages) != 2 || messages[1].Status != "failed" {
		t.Fatalf("应只保存一条失败回复：%+v err=%v", messages, err)
	}
}
