package store

import (
	"slices"
	"testing"
)

func TestWorkItemTimingMigration(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := t.Context()
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(migrations, func(m migration) bool { return m.Version == 38 })
	if index < 0 {
		t.Fatal("缺少迁移 038")
	}
	if _, err := migrate(ctx, pool, migrations[:index]); err != nil {
		t.Fatal(err)
	}
	st := &Store{pool: pool}
	taskID := insertLegacyTask(t, pool, "迁移前已完成的工作项")
	const digest = "sha256:work-item-timing-migration"
	markLegacyTaskReady(t, pool, taskID, t.TempDir(), digest)
	runID, err := st.StartReview(ctx, taskID, digest, "migration-test", "", "", RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	var workID string
	if err := pool.QueryRow(ctx, `INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status, owner_id, attempt)
		VALUES ($1::uuid, $2::uuid, 'plan', 'plan', 1, 'succeeded', 'prior-worker', 1) RETURNING id::text`,
		taskID, runID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	applied, err := migrate(ctx, pool, migrations[:index+1])
	if err != nil || len(applied) != 1 || applied[0].Version != 38 {
		t.Fatalf("应只应用迁移 038：%+v，%v", applied, err)
	}
	detail, err := st.InspectWorkItem(ctx, taskID, runID, workID)
	if err != nil {
		t.Fatal(err)
	}
	work := detail.WorkItem
	if work.Status != "succeeded" || work.Attempt != 1 || work.OwnerID == nil || *work.OwnerID != "prior-worker" ||
		work.StartedAt != nil || work.FinishedAt != nil {
		t.Fatalf("应保留历史状态和执行者，起止时间保持未知：%+v", work)
	}
	t.Log("037 升级到 038 后保留历史状态、执行者和尝试次数，两个时间字段为 NULL")
}
