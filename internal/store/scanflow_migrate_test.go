package store

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestScanflowMigrationUpgrade 模拟迁移 029 的升级路径：V2.5 时代的运行保持
// 原状并补上任务代次与控制面状态，超预算暂停的运行映射为控制面暂停；
// 每个运行代次只能有一个汇总项；删除会话时 V3 新表的数据随运行一并删除。
func TestScanflowMigrationUpgrade(t *testing.T) {
	pool := newSchemaPool(t)
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	idx29 := slices.IndexFunc(ms, func(m migration) bool { return m.Version == 29 })
	if idx29 < 0 {
		t.Fatal("migration 029 missing")
	}
	ctx := context.Background()
	if _, err := migrate(ctx, pool, ms[:idx29]); err != nil {
		t.Fatalf("apply migrations before 029: %v", err)
	}
	st := &Store{pool: pool}

	// 直接使用 028 的列，历史数据的准备不依赖当前版本的运行字段。
	insertRun := func(taskID, digest string) string {
		t.Helper()
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO review_runs
			(task_id,snapshot_digest,model,status,focus,composed_goal,max_calls,max_tokens)
			VALUES ($1,$2,'glm-test','running','查注入','goal+focus',4,1000) RETURNING id`,
			taskID, digest).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	pausedTask, err := st.CreateTask(ctx, TaskInput{Goal: "迁移前超预算暂停的运行"})
	if err != nil {
		t.Fatal(err)
	}
	const pausedDigest = "sha256:scanflow-paused"
	if err := st.MarkTaskReady(ctx, pausedTask.ID, "/tmp/src-paused", pausedDigest, 1); err != nil {
		t.Fatal(err)
	}
	pausedRun := insertRun(pausedTask.ID, pausedDigest)
	if _, err := pool.Exec(ctx, `UPDATE review_runs
		SET status='paused', pause_reason='budget_exhausted', report='{"stop_reason":"budget_exhausted"}'::jsonb
		WHERE id=$1::uuid`, pausedRun); err != nil {
		t.Fatalf("pause run before 029: %v", err)
	}

	doneTask, err := st.CreateTask(ctx, TaskInput{Goal: "迁移前已完成的运行"})
	if err != nil {
		t.Fatal(err)
	}
	const doneDigest = "sha256:scanflow-done"
	if err := st.MarkTaskReady(ctx, doneTask.ID, "/tmp/src-done", doneDigest, 1); err != nil {
		t.Fatal(err)
	}
	doneRun := insertRun(doneTask.ID, doneDigest)
	if _, err := st.FinishRunReport(ctx, doneRun, "completed", []byte(`{}`), nil); err != nil {
		t.Fatal(err)
	}

	if _, err := migrate(ctx, pool, ms[:idx29+1]); err != nil {
		t.Fatalf("apply migration 029: %v", err)
	}

	for _, tc := range []struct {
		name, runID, status, reason, control string
	}{
		{"超预算暂停的运行", pausedRun, "paused", "budget_exhausted", "paused"},
		{"已完成的运行", doneRun, "completed", "", "active"},
	} {
		var status, reason string
		var maxCalls, generation int
		var control string
		if err := pool.QueryRow(ctx,
			`SELECT status, pause_reason, max_calls, generation, control_state
			 FROM review_runs WHERE id=$1::uuid`, tc.runID,
		).Scan(&status, &reason, &maxCalls, &generation, &control); err != nil {
			t.Fatal(err)
		}
		if status != tc.status || reason != tc.reason || maxCalls != 4 || generation != 1 || control != tc.control {
			t.Errorf("%s：迁移后应为 status=%s pause_reason=%q max_calls=4 generation=1 control_state=%s，实际 status=%s pause_reason=%q max_calls=%d generation=%d control_state=%s",
				tc.name, tc.status, tc.reason, tc.control, status, reason, maxCalls, generation, control)
		}
	}

	// 每个运行代次只有一个汇总项：同一代再插入 finalize 被拒绝，新代可以有自己的。
	var finalID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status)
		 VALUES ($1::uuid, $2::uuid, 'finalize', 'finalize', 1, 'waiting_deps') RETURNING id::text`,
		pausedTask.ID, pausedRun).Scan(&finalID); err != nil {
		t.Fatalf("insert finalize of generation 1: %v", err)
	}
	_, err = pool.Exec(ctx,
		`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status)
		 VALUES ($1::uuid, $2::uuid, 'finalize', 'finalize', 1, 'waiting_deps')`, pausedTask.ID, pausedRun)
	if err == nil || !strings.Contains(err.Error(), "work_items_run_generation_key_uidx") {
		t.Fatalf("want unique violation on the second finalize of one generation, got %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status)
		 VALUES ($1::uuid, $2::uuid, 'finalize', 'finalize', 2, 'waiting_deps')`, pausedTask.ID, pausedRun); err != nil {
		t.Fatalf("insert finalize of generation 2: %v", err)
	}

	// 删除会话时，V3 新表中属于该运行的数据一并删除。
	var planID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status)
		 VALUES ($1::uuid, $2::uuid, 'plan', 'plan', 1, 'succeeded') RETURNING id::text`,
		pausedTask.ID, pausedRun).Scan(&planID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO work_deps (run_id, generation, upstream_id, downstream_id)
		 VALUES ($1::uuid, 1, $2::uuid, $3::uuid)`, pausedRun, planID, finalID); err != nil {
		t.Fatal(err)
	}
	var eventSeq int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO outbox_events (work_id, run_id, generation, topic, dispatched_at)
		 VALUES ($1::uuid, $2::uuid, 1, 'work.ready', now()) RETURNING seq`,
		finalID, pausedRun).Scan(&eventSeq); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO work_effects (effect_id, work_id, run_id, fencing_token, payload_digest)
		 VALUES ('scanflow-migrate-plan', $1::uuid, $2::uuid, 1, 'digest')`, planID, pausedRun); err != nil {
		t.Fatal(err)
	}

	if _, err := migrate(ctx, pool, ms); err != nil {
		t.Fatalf("upgrade outbox after migration 029: %v", err)
	}
	var dispatched, original bool
	if err := pool.QueryRow(ctx,
		`SELECT dispatched_at IS NOT NULL, lease_fencing_token IS NULL
		 FROM outbox_events WHERE seq = $1 AND work_id = $2::uuid`, eventSeq, finalID,
	).Scan(&dispatched, &original); err != nil {
		t.Fatalf("read existing outbox event: %v", err)
	}
	if !dispatched || !original {
		t.Errorf("已有事件应保持已派发，且没有补偿标识：dispatched=%t original=%t", dispatched, original)
	}

	if err := st.DeleteTask(ctx, pausedTask.ID); err != nil {
		t.Fatalf("delete task with V3 rows: %v", err)
	}
	if _, err := st.GetTask(ctx, pausedTask.ID); !errors.Is(err, ErrTaskNotFound) {
		t.Fatalf("task should be gone, got err=%v", err)
	}
	for _, table := range []string{"work_items", "work_deps", "outbox_events", "work_effects"} {
		var n int
		if err := pool.QueryRow(ctx,
			"SELECT count(*) FROM "+table+" WHERE run_id=$1::uuid", pausedRun).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s：运行删除后应为 0 行，实际 %d 行 err=%v", table, n, err)
		}
	}

	applied, err := migrate(ctx, pool, ms)
	if err != nil {
		t.Fatalf("re-run migrations: %v", err)
	}
	if len(applied) != 0 {
		t.Fatalf("re-run should apply nothing, got %+v", applied)
	}
}
