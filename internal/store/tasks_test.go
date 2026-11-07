package store

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestTaskLifecycleIntegration 在真实 PostgreSQL 上验证 Task 的状态流转与
// 状态守卫：importing → ready/failed 单向流转，重复提交被拒绝。
func TestTaskLifecycleIntegration(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	st := &Store{pool: pool}
	ctx := context.Background()

	t.Run("create starts importing", func(t *testing.T) {
		task, err := st.CreateTask(ctx, "审计示例仓库的 SQL 注入")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if task.ID <= 0 || task.ImportStatus != "importing" {
			t.Fatalf("want positive id + importing, got %+v", task)
		}
		if task.SourcePath != nil || task.SourceDigest != nil || task.ImportError != nil {
			t.Errorf("importing 阶段三个可空字段应为 NULL: %+v", task)
		}
	})

	t.Run("ready transition fills fields once", func(t *testing.T) {
		task, err := st.CreateTask(ctx, "goal")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if err := st.MarkTaskReady(ctx, task.ID, "data/tasks/1/source", "digest-1"); err != nil {
			t.Fatalf("MarkTaskReady: %v", err)
		}
		got, err := st.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		if got.ImportStatus != "ready" || *got.SourcePath != "data/tasks/1/source" || *got.SourceDigest != "digest-1" {
			t.Fatalf("ready 字段不符: %+v", got)
		}
		// 重复 ready 必须被拒绝，防止覆盖后续状态。
		if err := st.MarkTaskReady(ctx, task.ID, "other", "other"); err == nil ||
			!strings.Contains(err.Error(), "not in importing state") {
			t.Errorf("want state-guard error on double ready, got %v", err)
		}
	})

	t.Run("failed transition records reason once", func(t *testing.T) {
		task, err := st.CreateTask(ctx, "goal")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if err := st.MarkTaskFailed(ctx, task.ID, "zip entry escapes"); err != nil {
			t.Fatalf("MarkTaskFailed: %v", err)
		}
		got, err := st.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		if got.ImportStatus != "failed" || got.ImportError == nil || *got.ImportError != "zip entry escapes" {
			t.Fatalf("failed 字段不符: %+v", got)
		}
		// failed 后不能再改回 ready：失败原因不可被覆盖。
		if err := st.MarkTaskReady(ctx, task.ID, "p", "d"); err == nil {
			t.Error("ready after failed must be rejected, got nil")
		}
	})

	t.Run("long multibyte error is rune-truncated", func(t *testing.T) {
		task, err := st.CreateTask(ctx, "goal")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		// 2500 rune 的多字节消息（7500 字节）：超过 2000 rune 阈值触发截断；
		// 若按字节截断会切断 UTF-8 序列，PostgreSQL 会拒绝写入。
		long := strings.Repeat("错", 2500)
		if err := st.MarkTaskFailed(ctx, task.ID, long); err != nil {
			t.Fatalf("MarkTaskFailed with multibyte message: %v", err)
		}
		got, err := st.GetTask(ctx, task.ID)
		if err != nil {
			t.Fatalf("GetTask: %v", err)
		}
		if got.ImportStatus != "failed" || len([]rune(*got.ImportError)) != 2000 {
			t.Fatalf("want failed + 2000-rune error, got status=%s len=%d",
				got.ImportStatus, len([]rune(*got.ImportError)))
		}
	})

	t.Run("list returns tasks in id order", func(t *testing.T) {
		first, err := st.CreateTask(ctx, "list-a")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		second, err := st.CreateTask(ctx, "list-b")
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		tasks, err := st.ListTasks(ctx)
		if err != nil {
			t.Fatalf("ListTasks: %v", err)
		}
		if len(tasks) < 2 {
			t.Fatalf("want at least 2 tasks, got %d", len(tasks))
		}
		for i := 1; i < len(tasks); i++ {
			if tasks[i-1].ID >= tasks[i].ID {
				t.Errorf("tasks not in ascending id order: %d then %d", tasks[i-1].ID, tasks[i].ID)
			}
		}
		// 断言相对顺序而不是"全表最后两行"，避免后续子测试再建 Task 时误报。
		idx := map[int64]int{}
		for i, t := range tasks {
			idx[t.ID] = i
		}
		if idx[first.ID] >= idx[second.ID] {
			t.Errorf("task %d should be listed before %d", first.ID, second.ID)
		}
	})

	t.Run("get missing task returns ErrTaskNotFound", func(t *testing.T) {
		_, err := st.GetTask(ctx, 999999)
		if err == nil || !errors.Is(err, ErrTaskNotFound) {
			t.Errorf("want ErrTaskNotFound, got %v", err)
		}
	})
}
