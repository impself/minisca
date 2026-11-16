package modelgate

import (
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func newGate(t *testing.T) (*Service, string) {
	t.Helper()
	dsn := os.Getenv("MINISCA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("设置 MINISCA_TEST_PG_DSN 后执行真实 PostgreSQL 集成测试")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	// schema 隔离
	admin, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(t.Context()) })
	schema := "minisca_gate_" + strings.ToLower(strings.ReplaceAll(t.Name(), "/", "_"))
	_, err = admin.Exec(t.Context(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(t.Context(), "DROP SCHEMA "+schema+" CASCADE")
	})
	cfgPool, err := pgxpool.New(t.Context(), dsn+" search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cfgPool.Close)
	// 建表（与应用迁移一致；store.Migrate 需要 embed FS，这里直接执行迁移 SQL）
	for _, ddl := range []string{
		`CREATE TABLE tasks (id UUID PRIMARY KEY DEFAULT uuidv7(), goal TEXT NOT NULL DEFAULT '',
		    import_status TEXT NOT NULL DEFAULT 'ready', source_path TEXT, source_digest TEXT,
		    import_error TEXT, idempotency_key TEXT, content_digest TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`,
		`CREATE TABLE review_runs (id uuid PRIMARY KEY DEFAULT uuidv7(), task_id uuid REFERENCES tasks(id),
		    snapshot_digest text, model text, status text, report jsonb, failure text,
		    started_at timestamptz DEFAULT now(), finished_at timestamptz)`,
		`CREATE TABLE scan_events (scan_id UUID REFERENCES tasks(id), seq BIGINT, run_id UUID, type TEXT,
		    payload JSONB DEFAULT '{}', created_at TIMESTAMPTZ DEFAULT now(), PRIMARY KEY (scan_id, seq))`,
		`CREATE TABLE evidence_reads (evidence_id UUID PRIMARY KEY DEFAULT uuidv7(), snapshot_digest TEXT NOT NULL,
		    path TEXT NOT NULL, start_line INT NOT NULL, end_line INT NOT NULL, content_sha256 TEXT NOT NULL,
		    created_at TIMESTAMPTZ DEFAULT now(), UNIQUE (snapshot_digest, path, start_line, end_line))`,
		`CREATE TABLE model_calls (call_id UUID PRIMARY KEY DEFAULT uuidv7(), scan_id UUID REFERENCES tasks(id),
		    request_id TEXT NOT NULL, purpose TEXT NOT NULL, status TEXT NOT NULL,
		    prompt_tokens INT, completion_tokens INT, created_at TIMESTAMPTZ DEFAULT now())`,
		`CREATE INDEX model_calls_scan_idx ON model_calls(scan_id, created_at)`,
		`CREATE UNIQUE INDEX model_calls_request_uidx ON model_calls(scan_id, request_id)`,
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL)`,
	} {
		if _, err := cfgPool.Exec(t.Context(), ddl); err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	var scanID string
	if err := cfgPool.QueryRow(t.Context(),
		`INSERT INTO tasks (goal) VALUES ('gate 测试') RETURNING id::text`).Scan(&scanID); err != nil {
		t.Fatal(err)
	}
	gate := New(cfgPool)
	return gate, scanID
}

func TestAuthorizeDeniedWhenExhausted(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	if err := gate.SetRoundBudget(ctx, 2); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		d, err := gate.Authorize(ctx, scanID, "req-"+string(rune('a'+i)), "investigate")
		if err != nil || !d.Granted {
			t.Fatalf("第 %d 次应授权: %+v err=%v", i+1, d, err)
		}
	}
	d, err := gate.Authorize(ctx, scanID, "req-c", "investigate")
	if !errors.Is(err, ErrNoQuota) || d.Granted {
		t.Fatalf("超预算应拒绝: %+v err=%v", d, err)
	}
	// 拒绝也登记（denied 状态），但重复同 request_id 返回原记录。
	d2, err := gate.Authorize(ctx, scanID, "req-c", "investigate")
	if !errors.Is(err, ErrNoQuota) || d2.CallID != d.CallID {
		t.Fatalf("同 request_id 应幂等返回原 call_id: %+v vs %+v", d2, d)
	}
}

func TestAuthorizeConcurrentLastSlot(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	if err := gate.SetRoundBudget(ctx, 1); err != nil {
		t.Fatal(err)
	}
	var granted atomic.Int32
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := gate.Authorize(ctx, scanID, "race-"+string(rune('a'+i)), "investigate")
			if err == nil && d.Granted {
				granted.Add(1)
			} else if err != nil && !errors.Is(err, ErrNoQuota) && !errors.Is(err, ErrDuplicateRequest) {
				t.Errorf("意外错误: %v", err)
			}
		}(i)
	}
	wg.Wait()
	if granted.Load() != 1 {
		t.Fatalf("最后一次授权只能被一个请求取得: granted=%d", granted.Load())
	}
}

func TestAuthorizeIdempotentRequestID(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	if err := gate.SetRoundBudget(ctx, 5); err != nil {
		t.Fatal(err)
	}
	d1, err := gate.Authorize(ctx, scanID, "same-req", "investigate")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := gate.Authorize(ctx, scanID, "same-req", "investigate")
	if !errors.Is(err, ErrDuplicateRequest) || d2.CallID != d1.CallID {
		t.Fatalf("重复 request_id 应返回原 call_id: %+v err=%v", d2, err)
	}
	// completed 结算。
	pt, ct := 10, 20
	if err := gate.Complete(ctx, d1.CallID, &pt, &ct); err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(ctx, d1.CallID, &pt, &ct); err == nil {
		t.Fatal("重复结算应失败")
	}
}

// TestCrossScanBudgetEnforced 审查回归 H01：轮次预算是全局额度，
// 跨会话不得超额取得。
func TestCrossScanBudgetEnforced(t *testing.T) {
	gate, scanA := newGate(t)
	ctx := t.Context()
	if err := gate.SetRoundBudget(ctx, 1); err != nil {
		t.Fatal(err)
	}
	// 第二个会话：插入另一 tasks 行。
	var scanB string
	if err := gate.pool.QueryRow(ctx,
		`INSERT INTO tasks (goal) VALUES ('gate 会话 B') RETURNING id::text`).Scan(&scanB); err != nil {
		t.Fatal(err)
	}
	if d, err := gate.Authorize(ctx, scanA, "a-1", "investigate"); err != nil || !d.Granted {
		t.Fatalf("会话 A 应授权: %+v err=%v", d, err)
	}
	if d, err := gate.Authorize(ctx, scanB, "b-1", "investigate"); !errors.Is(err, ErrNoQuota) {
		t.Fatalf("会话 B 应被拒绝（全局额度已用尽）: %+v err=%v", d, err)
	}
}

// TestConcurrentLastSlotOnSeparateConns 审查回归 H01：已建立的独立连接
// 并发申请最后一次授权，只能成功一次。
func TestConcurrentLastSlotOnSeparateConns(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	if err := gate.SetRoundBudget(ctx, 1); err != nil {
		t.Fatal(err)
	}
	// 按池容量预热连接并在启动并发前归还：测试进程持有的连接不能
	// 挤占 Authorize 需要的池位（复核中6——小池容量下会死锁）。
	warmCount := min(6, int(gate.pool.Config().MaxConns))
	conns := make([]pgxpool.Conn, 0, warmCount)
	for range warmCount {
		conn, err := gate.pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, *conn)
	}
	for i := range conns {
		conns[i].Release()
	}
	conns = nil
	var granted atomic.Int32
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := gate.Authorize(ctx, scanID, "conn-"+string(rune('a'+i)), "investigate")
			if err == nil && d.Granted {
				granted.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if granted.Load() != 1 {
		t.Fatalf("并发独立连接下授权数应恰好为 1: %d", granted.Load())
	}
}
