package store

import (
	"strings"
	"testing"
)

func newEventStore(t *testing.T) *Store {
	t.Helper()
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	return &Store{pool: pool}
}

// TestImportEventsWithTransitions 验证三个导入事件与状态变更同事务写入：
// 顺序 1→2、类型与 payload 正确；ListScanEvents 的 afterSeq 过滤生效。
func TestImportEventsWithTransitions(t *testing.T) {
	st := newEventStore(t)
	ctx := t.Context()

	task, err := st.CreateTask(ctx, TaskInput{Goal: "事件顺序验证"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkTaskReady(ctx, task.ID, "data/tasks/x/source", "digest-x", 7); err != nil {
		t.Fatal(err)
	}

	events, err := st.ListScanEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 {
		t.Fatalf("应有 started+completed 两条事件，得到 %d", len(events))
	}
	if events[0].Seq != 1 || events[0].Type != EventImportStarted {
		t.Fatalf("第一条事件不符: %+v", events[0])
	}
	if events[1].Seq != 2 || events[1].Type != EventImportCompleted {
		t.Fatalf("第二条事件不符: %+v", events[1])
	}
	if !strings.Contains(string(events[1].Payload), `"file_count": 7`) ||
		!strings.Contains(string(events[1].Payload), "digest-x") {
		t.Fatalf("completed payload 缺字段: %s", events[1].Payload)
	}

	// afterSeq 游标续传：只返回 seq>1。
	tail, err := st.ListScanEvents(ctx, task.ID, 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(tail) != 1 || tail[0].Seq != 2 {
		t.Fatalf("游标过滤后应只剩 seq=2: %+v", tail)
	}
}

// TestImportFailedEvent 验证失败路径同事务写入 import.failed 与原因。
func TestImportFailedEvent(t *testing.T) {
	st := newEventStore(t)
	ctx := t.Context()

	task, err := st.CreateTask(ctx, TaskInput{Goal: "失败事件"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkTaskFailed(ctx, task.ID, `zip entry "a/../b" escapes`); err != nil {
		t.Fatal(err)
	}
	events, err := st.ListScanEvents(ctx, task.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[1].Type != EventImportFailed {
		t.Fatalf("应有 started+failed 两条: %+v", events)
	}
	if !strings.Contains(string(events[1].Payload), "escapes") {
		t.Fatalf("failed payload 缺原因: %s", events[1].Payload)
	}
}

// TestEventSeqPerScanIsolation 验证多会话的 seq 互不干扰。
func TestEventSeqPerScanIsolation(t *testing.T) {
	st := newEventStore(t)
	ctx := t.Context()

	first, err := st.CreateTask(ctx, TaskInput{Goal: "会话 A"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateTask(ctx, TaskInput{Goal: "会话 B"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{first.ID, second.ID} {
		events, err := st.ListScanEvents(ctx, id, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		if len(events) != 1 || events[0].Seq != 1 {
			t.Fatalf("会话 %s 的事件序号应独立从 1 开始: %+v", id, events)
		}
	}
}
