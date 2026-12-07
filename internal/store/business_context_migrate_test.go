package store

import (
	"testing"
)

func TestBusinessContextMigrationPreservesTechnicalRun(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := t.Context()
	migrateUpTo(t, pool, 36)
	s := &Store{pool: pool}
	taskID := insertLegacyTask(t, pool, "旧技术运行")
	var id string
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_runs(task_id,snapshot_digest,model,status,report,finished_at)
		VALUES ($1,'digest','historical','completed','{"marker":"original"}',now()) RETURNING id`, taskID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := s.GetRun(ctx, taskID, id)
	if err != nil {
		t.Fatal(err)
	}
	if run.BusinessContext != nil || run.Status != "completed" || string(run.Report) != `{"marker": "original"}` {
		t.Fatalf("旧技术运行的规则或报告被改动：%+v, %s", run, run.Report)
	}
}
