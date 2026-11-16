package modelgate

import (
	"errors"
	"os"
	"strings"
	"sync"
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

func TestAuthorizeRegistersAndSettles(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	d1, err := gate.Authorize(ctx, scanID, "same-req", "investigate")
	if err != nil {
		t.Fatal(err)
	}
	d2, err := gate.Authorize(ctx, scanID, "same-req", "investigate")
	if !errors.Is(err, ErrDuplicateRequest) || d2.CallID != d1.CallID {
		t.Fatalf("重复 request_id 应返回原 call_id: %+v err=%v", d2, err)
	}
	if _, err := gate.Authorize(ctx, scanID, "bad-purpose", "unknown"); err == nil {
		t.Fatal("未知 purpose 应报错")
	}
	// completed 结算与重复结算拒绝。
	pt, ct := 10, 20
	if err := gate.Complete(ctx, d1.CallID, &pt, &ct); err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(ctx, d1.CallID, &pt, &ct); err == nil {
		t.Fatal("重复结算应失败")
	}
	// 无发送资格的登记保留为 unknown。
	d3, err := gate.Authorize(ctx, scanID, "no-grant", "investigate")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.MarkUnknownAfterAuthorize(ctx, d3.CallID); err != nil {
		t.Fatal(err)
	}
}

// TestConcurrentSameRequestIDRegistersOnce：并发重复编号靠唯一索引兜底，
// 账本只落一条记录；胜出者正常登记，其余报错或拿到同一编号。
func TestConcurrentSameRequestIDRegistersOnce(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	var wg sync.WaitGroup
	ids := make(chan string, 6)
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, err := gate.Authorize(ctx, scanID, "race-same", "investigate")
			if err != nil && !errors.Is(err, ErrDuplicateRequest) {
				t.Errorf("意外错误: %v", err)
				return
			}
			ids <- d.CallID
		}()
	}
	wg.Wait()
	close(ids)
	first := <-ids
	for id := range ids {
		if id != first {
			t.Fatalf("并发同编号应映射同一 call_id: %s vs %s", id, first)
		}
	}
	var count int
	if err := gate.pool.QueryRow(ctx,
		`SELECT count(*) FROM model_calls WHERE scan_id=$1::uuid AND request_id='race-same'`,
		scanID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("账本应恰好一条记录: %d", count)
	}
}
