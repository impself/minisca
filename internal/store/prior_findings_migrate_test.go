package store

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// insertRunWithGoal 按 027 时代列写入历史运行。
func insertRunWithGoal(t *testing.T, pool *pgxpool.Pool, taskID, composedGoal string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status, composed_goal, finished_at)
		 VALUES ($1::uuid, 'digest-legacy', 'legacy', 'completed', $2, now())
		 RETURNING id::text`, taskID, composedGoal).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestPriorFindingsColumnUpgrade 模拟迁移 028 的升级路径：迁移只新增
// prior_findings 列，不改写任何历史执行目标——composed_goal 里出现线索
// 标题无法区分是旧版线索还是用户自己引用（如把上一轮线索当作需求约束），
// 用户原文及其后的约束必须原样保留，否则恢复后独立复核会漏掉这些要求。
func TestPriorFindingsColumnUpgrade(t *testing.T) {
	pool := newSchemaPool(t)
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	idx28 := slices.IndexFunc(ms, func(m migration) bool { return m.Version == 28 })
	if idx28 < 0 {
		t.Fatal("migration 028 missing")
	}
	ctx := context.Background()
	if _, err := migrate(ctx, pool, ms[:idx28]); err != nil {
		t.Fatalf("apply migrations before 028: %v", err)
	}
	st := &Store{pool: pool}

	task, err := st.CreateTask(ctx, TaskInput{Goal: "线索拆分测试"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.MarkTaskReady(ctx, task.ID, "data/tasks/p/source", "digest-prior", 1); err != nil {
		t.Fatal(err)
	}
	// 用户原文引用了线索标题：标记之后是用户自己的约束。
	quoted := insertRunWithGoal(t, pool, task.ID,
		"检查登录接口 [上一轮审查线索] 之后的内容也要查，且必须核对鉴权中间件")
	// 开发期按旧口径拼接的线索段：同样原样保留，新列为空。
	spliced := insertRunWithGoal(t, pool, task.ID,
		"目标原文\n\n[上一轮审查线索]\n以下是上一轮审查在同一快照上得到的候选与待核查事项\n1. 「注入」 a.go:1-2")
	plain := insertRunWithGoal(t, pool, task.ID, "只有目标")

	if _, err := migrate(ctx, pool, ms); err != nil {
		t.Fatalf("apply migration 028: %v", err)
	}

	for _, tc := range []struct {
		name, runID, original string
	}{
		{"用户引用标题", quoted, "检查登录接口 [上一轮审查线索] 之后的内容也要查，且必须核对鉴权中间件"},
		{"旧口径拼接线索", spliced, "目标原文\n\n[上一轮审查线索]\n以下是上一轮审查在同一快照上得到的候选与待核查事项\n1. 「注入」 a.go:1-2"},
		{"无标记", plain, "只有目标"},
	} {
		var goal, prior string
		if err := pool.QueryRow(ctx,
			`SELECT composed_goal, prior_findings FROM review_runs WHERE id=$1::uuid`, tc.runID,
		).Scan(&goal, &prior); err != nil {
			t.Fatal(err)
		}
		if goal != tc.original {
			t.Fatalf("%s：迁移不得改写历史执行目标\nwant %q\ngot  %q", tc.name, tc.original, goal)
		}
		if prior != "" {
			t.Fatalf("%s：迁移不得凭空生成线索列: %q", tc.name, prior)
		}
	}
}
