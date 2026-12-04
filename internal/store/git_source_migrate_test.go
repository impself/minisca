package store

import (
	"slices"
	"testing"
)

func TestGitSourceAndDiffMigration(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := t.Context()
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	index := slices.IndexFunc(migrations, func(m migration) bool { return m.Version == 40 })
	if index < 0 {
		t.Fatal("缺少迁移 040")
	}
	if _, err := migrate(ctx, pool, migrations[:index]); err != nil {
		t.Fatalf("migrate 001..039 failed: %v", err)
	}

	var legacyID string
	if err := pool.QueryRow(ctx,
		`INSERT INTO tasks (goal, import_status) VALUES ('legacy zip task', 'ready') RETURNING id::text`,
	).Scan(&legacyID); err != nil {
		t.Fatalf("insert legacy task: %v", err)
	}

	applied, err := migrate(ctx, pool, migrations[:index+1])
	if err != nil || len(applied) != 1 || applied[0].Version != 40 {
		t.Fatalf("expected migration 040 applied once, got applied=%+v err=%v", applied, err)
	}
	again, err := migrate(ctx, pool, migrations[:index+1])
	if err != nil || len(again) != 0 {
		t.Fatalf("expected idempotent Migrate, got applied=%+v err=%v", again, err)
	}

	st := &Store{pool: pool}
	legacy, err := st.GetTask(ctx, legacyID)
	if err != nil {
		t.Fatalf("GetTask(legacy): %v", err)
	}
	if legacy.SourceKind != "zip" || legacy.GitURL != nil || legacy.BaseTaskID != nil || legacy.DiffSummary != nil {
		t.Fatalf("unexpected legacy task fields: %+v", legacy)
	}

	// 新建 Git 任务并写入 diff_summary，验证往返读写。
	gitURL := "https://example.com/org/repo.git"
	gitRef := "main"
	gitCommit := "0123456789abcdef0123456789abcdef01234567"
	created, err := st.CreateTask(ctx, TaskInput{
		Goal:       "git incremental task",
		SourceKind: "git",
		GitURL:     &gitURL,
		GitRef:     &gitRef,
		GitCommit:  &gitCommit,
		BaseTaskID: &legacyID,
	})
	if err != nil {
		t.Fatalf("CreateTask(git): %v", err)
	}
	diff := &SnapshotDiffSummary{
		BaseTaskID: legacyID,
		HeadCommit: gitCommit,
		Added:      []string{"auth.go"},
		Modified:   []string{"main.go"},
		Deleted:    []string{},
	}
	if err := st.MarkTaskReadyWithDiff(ctx, created.ID, "data/tasks/"+created.ID+"/source", "digest-git-1", 2, []string{"auth.go", "main.go"}, diff); err != nil {
		t.Fatalf("MarkTaskReadyWithDiff: %v", err)
	}
	loaded, err := st.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatalf("GetTask(git): %v", err)
	}
	if loaded.SourceKind != "git" || loaded.GitURL == nil || *loaded.GitURL != gitURL ||
		loaded.GitCommit == nil || *loaded.GitCommit != gitCommit ||
		loaded.BaseTaskID == nil || *loaded.BaseTaskID != legacyID ||
		loaded.DiffSummary == nil || len(loaded.DiffSummary.Added) != 1 || loaded.DiffSummary.Added[0] != "auth.go" {
		t.Fatalf("unexpected git task round-trip: %+v", loaded)
	}
	if len(loaded.AnalyzePaths) != 2 {
		t.Fatalf("expected analyze_paths updated to 2 files, got %v", loaded.AnalyzePaths)
	}

	// 验证 minisca_worker_role 无 tasks 写权限。
	var roleExists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'minisca_worker_role')`).Scan(&roleExists); err != nil {
		t.Fatal(err)
	}
	if roleExists {
		for _, priv := range []string{"INSERT", "UPDATE", "DELETE"} {
			var granted bool
			if err := pool.QueryRow(ctx, `SELECT has_table_privilege('minisca_worker_role', 'tasks', $1)`, priv).Scan(&granted); err != nil {
				t.Fatal(err)
			}
			if granted {
				t.Fatalf("minisca_worker_role must not have %s on tasks", priv)
			}
		}
	}
}
