package store

import (
	"slices"
	"testing"
)

func TestBusinessContextMigrationPreservesTechnicalRun(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := t.Context()
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(migrations, func(m migration) bool { return m.Version == 36 })
	if i < 0 {
		t.Fatal("缺少迁移 036")
	}
	if _, err := migrate(ctx, pool, migrations[:i]); err != nil {
		t.Fatal(err)
	}
	s := &Store{pool: pool}
	task, err := s.CreateTask(ctx, TaskInput{Goal: "旧技术运行"})
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := pool.QueryRow(ctx, `
		INSERT INTO review_runs(task_id,snapshot_digest,model,status,report,finished_at)
		VALUES ($1,'digest','historical','completed','{"marker":"original"}',now()) RETURNING id`, task.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	run, err := s.GetRun(ctx, task.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	if run.BusinessContext != nil || run.Status != "completed" || string(run.Report) != `{"marker": "original"}` {
		t.Fatalf("旧技术运行的规则或报告被改动：%+v, %s", run, run.Report)
	}
}
