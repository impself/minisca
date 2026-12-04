package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestBackfillRunEvidenceUpgrade 模拟迁移 022 的升级路径：迁移前的运行已
// 读取源码并保存检查点（RecordEvidence 不带运行编号时不写关联，与旧
// 行为一致）；应用 022 后仅补录检查点有记录证明且快照摘要一致的关联，
// 无效编号、摘要不符与无运行编号的检查点不产生关联。
func TestBackfillRunEvidenceUpgrade(t *testing.T) {
	pool := newSchemaPool(t)
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	idx22 := slices.IndexFunc(ms, func(m migration) bool { return m.Version == 22 })
	if idx22 < 0 {
		t.Fatal("migration 022 missing")
	}
	ctx := context.Background()
	// 只应用 022 之前的迁移，构造升级前的数据形态。
	if _, err := migrate(ctx, pool, ms[:idx22]); err != nil {
		t.Fatalf("apply migrations before 022: %v", err)
	}
	st := &Store{pool: pool}

	taskID := insertLegacyTask(t, pool, "回填测试")
	markLegacyTaskReady(t, pool, taskID, "data/tasks/h/source", "digest-hist")
	runID := insertLegacyRun(t, pool, taskID, "digest-hist")
	// 升级前的读取登记：不带运行编号，不写 run_evidence（旧口径）。
	// 直接写 evidence_reads——当前 RecordEvidence 的 SQL 引用了 024 的
	// 归属列，不能跑在冻结的升级前 schema 上。
	evGood := insertLegacyEvidence(t, pool, "digest-hist", "a.go", 1, 5, "aa")
	evWrong := insertLegacyEvidence(t, pool, "digest-other", "b.go", 1, 2, "bb")
	// 检查点：同一运行的读取记录里混入有效编号、非法编号与摘要不符的
	// 编号；另存一个无运行编号的检查点（不得产生任何关联）。
	if _, err := st.SaveCheckpoint(ctx, Checkpoint{ScanID: taskID, RunID: runID, Version: "1",
		State: json.RawMessage(`{"investigation":{"read_spans":[
			{"path":"a.go","start":1,"end":5,"role":"primary","evidence_id":"` + evGood + `"},
			{"path":"a.go","start":1,"end":5,"role":"primary","evidence_id":"not-a-uuid"},
			{"path":"b.go","start":1,"end":2,"role":"primary","evidence_id":"` + evWrong + `"}
		]}}`)}); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}
	if _, err := st.SaveCheckpoint(ctx, Checkpoint{ScanID: taskID, RunID: "", Version: "1",
		State: json.RawMessage(`{"investigation":{"read_spans":[
			{"path":"a.go","start":1,"end":5,"role":"primary","evidence_id":"` + evGood + `"}
		]}}`)}); err != nil {
		t.Fatalf("save runless checkpoint: %v", err)
	}

	// 升级：第二次全量 migrate 会跳过已应用的 1–21，执行 022。
	if _, err := migrate(ctx, pool, ms); err != nil {
		t.Fatalf("apply migration 022: %v", err)
	}

	// 有记录证明的读取补录成功，可按运行回查。
	if _, err := st.GetEvidence(ctx, taskID, runID, evGood); err != nil {
		t.Fatalf("回填后有证明的读取应可回查: %v", err)
	}
	// 摘要不符与不存在的编号保持缺失。
	if _, err := st.GetEvidence(ctx, taskID, runID, evWrong); !errors.Is(err, ErrEvidenceNotFound) {
		t.Fatalf("摘要不符的证据不得回填: %v", err)
	}
	if _, err := st.GetEvidence(ctx, taskID, runID, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrEvidenceNotFound) {
		t.Fatalf("不存在的编号应保持缺失: %v", err)
	}
}

// insertLegacyTask 按迁移 040 之前的基础列写入历史会话：冻结旧 schema 的升级测试不能调用
// CreateTask——它会写 040 才添加的 source_kind 等列。
func insertLegacyTask(t *testing.T, pool *pgxpool.Pool, goal string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO tasks (goal, import_status) VALUES ($1, 'importing') RETURNING id::text`,
		goal).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// markLegacyTaskReady 按迁移 040 之前的列将历史会话标记为就绪。
func markLegacyTaskReady(t *testing.T, pool *pgxpool.Pool, taskID, sourcePath, digest string) {
	t.Helper()
	if _, err := pool.Exec(context.Background(),
		`UPDATE tasks SET import_status='ready', source_path=$2, source_digest=$3 WHERE id=$1::uuid`,
		taskID, sourcePath, digest); err != nil {
		t.Fatal(err)
	}
}

// insertLegacyRun 按迁移 021 时代的列写入历史运行：升级测试不能调用
// StartReview——它会写 025 才添加的 composed_goal，在冻结的旧 schema 上
// 直接因缺列失败。
func insertLegacyRun(t *testing.T, pool *pgxpool.Pool, taskID, digest string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status, focus)
		 VALUES ($1::uuid, $2, 'legacy', 'running', '')
		 RETURNING id::text`, taskID, digest).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// insertLegacyEvidence 按升级前的旧口径登记读取：只写 evidence_reads，
// 不产生 run_evidence 关联。
func insertLegacyEvidence(t *testing.T, pool *pgxpool.Pool, digest, path string, start, end int, sha string) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(),
		`INSERT INTO evidence_reads (snapshot_digest, path, start_line, end_line, content_sha256)
		 VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (snapshot_digest, path, start_line, end_line)
		 DO UPDATE SET content_sha256 = EXCLUDED.content_sha256
		 RETURNING evidence_id::text`, digest, path, start, end, sha).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}
