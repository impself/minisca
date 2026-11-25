package modelgate

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/impself/minisca/internal/store"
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
	// 与应用同一套迁移建表，避免 schema 漂移。
	st, err := store.Connect(t.Context(), dsn+" search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if _, err := st.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var scanID string
	if err := cfgPool.QueryRow(t.Context(),
		`INSERT INTO tasks (goal, import_status) VALUES ('gate 测试', 'ready') RETURNING id::text`).Scan(&scanID); err != nil {
		t.Fatal(err)
	}
	gate := New(cfgPool)
	return gate, scanID
}

func TestAuthorizeRegistersAndSettles(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	var runID string
	if err := gate.pool.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status) VALUES ($1::uuid, 'd', 'm', 'running') RETURNING id::text`,
		scanID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	d1, err := gate.Authorize(ctx, scanID, runID, "same-req", "investigate", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// 登记归属到运行：单次运行导出按 run_id 过滤的依据。
	var attributed *string
	if err := gate.pool.QueryRow(ctx,
		`SELECT run_id::text FROM model_calls WHERE call_id=$1::uuid`, d1.CallID).Scan(&attributed); err != nil {
		t.Fatal(err)
	}
	if attributed == nil || *attributed != runID {
		t.Fatalf("call 应归属运行 %s: %v", runID, attributed)
	}
	d2, err := gate.Authorize(ctx, scanID, runID, "same-req", "investigate", 0, "", "")
	if !errors.Is(err, ErrDuplicateRequest) || d2.CallID != d1.CallID {
		t.Fatalf("重复 request_id 应返回原 call_id: %+v err=%v", d2, err)
	}
	if _, err := gate.Authorize(ctx, scanID, "", "bad-purpose", "unknown", 0, "", ""); err == nil {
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
	// 无发送资格登记 denied；发送失败（结果未知）保留 unknown。
	d3, err := gate.Authorize(ctx, scanID, runID, "no-grant", "investigate", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.MarkDenied(ctx, d3.CallID); err != nil {
		t.Fatal(err)
	}
	d4, err := gate.Authorize(ctx, scanID, runID, "send-failed", "investigate", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.MarkUnknownAfterAuthorize(ctx, d4.CallID); err != nil {
		t.Fatal(err)
	}
	var denied, unknown int
	if err := gate.pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE status='denied'), count(*) FILTER (WHERE status='unknown')
		 FROM model_calls WHERE scan_id=$1::uuid`, scanID).Scan(&denied, &unknown); err != nil {
		t.Fatal(err)
	}
	if denied != 1 || unknown != 1 {
		t.Fatalf("denied/unknown 记录不符: denied=%d unknown=%d", denied, unknown)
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
			d, err := gate.Authorize(ctx, scanID, "", "race-same", "investigate", 0, "", "")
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

func TestBudgetHelperAndPurposes(t *testing.T) {
	for _, p := range []string{"plan", "investigate", "verify", "summarize", "format"} {
		if !purposes[p] {
			t.Fatalf("缺少允许用途 %s", p)
		}
	}
	if budgetExceeded(1, 500, 2, 1000) {
		t.Fatal("未超预算不应触发超限")
	}
	if !budgetExceeded(2, 500, 2, 0) {
		t.Fatal("达到最大调用数应触发超限")
	}
	if !budgetExceeded(1, 1000, 0, 1000) {
		t.Fatal("达到最大 Token 应触发超限")
	}
}

func TestRunBudgetExhaustedIntegration(t *testing.T) {
	baseGate, scanID := newGate(t)
	ctx := t.Context()
	var runID string
	if err := baseGate.pool.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status) VALUES ($1::uuid, 'd', 'm', 'running') RETURNING id::text`,
		scanID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	budgetGate := NewWithBudget(baseGate.pool, 2, 0)
	if _, err := budgetGate.Authorize(ctx, scanID, runID, "b-1", "plan", 0, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := budgetGate.Authorize(ctx, scanID, runID, "b-2", "investigate", 0, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := budgetGate.Authorize(ctx, scanID, runID, "b-3", "verify", 0, "", ""); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("第 3 次请求应触发 ErrBudgetExhausted，实际 %v", err)
	}
}

// TestRunBudgetReservesInputAndCapsOutput：发送前按输入预留 + 允许输出
// 占用预算；完成结算后由真实用量取代预留，结果未知的调用保留预留。
func TestRunBudgetReservesInputAndCapsOutput(t *testing.T) {
	baseGate, scanID := newGate(t)
	ctx := t.Context()
	var runID string
	if err := baseGate.pool.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status) VALUES ($1::uuid, 'd', 'm', 'running') RETURNING id::text`,
		scanID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	gate := NewWithBudget(baseGate.pool, 0, 1000)
	d1, err := gate.Authorize(ctx, scanID, runID, "in-1", "investigate", 300, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if d1.AllowedOutputTokens != 700 {
		t.Fatalf("首次调用允许输出应为 700，实际 %d", d1.AllowedOutputTokens)
	}
	var reserved int
	if err := gate.pool.QueryRow(ctx,
		`SELECT reserved_tokens FROM model_calls WHERE call_id=$1::uuid`, d1.CallID).Scan(&reserved); err != nil {
		t.Fatal(err)
	}
	if reserved != 1000 {
		t.Fatalf("在途预留应登记 1000，实际 %d", reserved)
	}
	// 预留在途占满预算：结算前不得再发新请求。
	if _, err := gate.Authorize(ctx, scanID, runID, "in-2", "investigate", 100, "", ""); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("预留 1000 后应无剩余预算，实际 %v", err)
	}
	// 完成结算后由真实用量（150）取代预留。
	pt, ct := 100, 50
	if err := gate.Complete(ctx, d1.CallID, &pt, &ct); err != nil {
		t.Fatal(err)
	}
	d2, err := gate.Authorize(ctx, scanID, runID, "in-2", "investigate", 100, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if d2.AllowedOutputTokens != 750 {
		t.Fatalf("结算 150 后允许输出应为 750，实际 %d", d2.AllowedOutputTokens)
	}
	// 结果未知：预留继续占用，后续请求被拒。
	if err := gate.MarkUnknownAfterAuthorize(ctx, d2.CallID); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Authorize(ctx, scanID, runID, "in-3", "investigate", 100, "", ""); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("未知调用保留预留后应拒绝第三次请求，实际 %v", err)
	}
}

// TestCompleteWithoutUsageKeepsReservation：回复成功但供应商未返回 usage
// 时（Complete(nil,nil)），调用已完成、用量未确认，预留不释放。
func TestCompleteWithoutUsageKeepsReservation(t *testing.T) {
	baseGate, scanID := newGate(t)
	ctx := t.Context()
	var runID string
	if err := baseGate.pool.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status) VALUES ($1::uuid, 'd', 'm', 'running') RETURNING id::text`,
		scanID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	gate := NewWithBudget(baseGate.pool, 0, 1000)
	d1, err := gate.Authorize(ctx, scanID, runID, "no-usage", "investigate", 300, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(ctx, d1.CallID, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Authorize(ctx, scanID, runID, "next", "investigate", 100, "", ""); !errors.Is(err, ErrBudgetExhausted) {
		t.Fatalf("用量未确认应保留预留并拒绝后续请求，实际 %v", err)
	}
}

// TestAuthorizeRecordsModelAttribution 每次调用登记实际使用的模型与配置
// 编号：运行中途切换模型后，用量按调用记录归属汇总。
func TestAuthorizeRecordsModelAttribution(t *testing.T) {
	gate, scanID := newGate(t)
	ctx := t.Context()
	var runID string
	if err := gate.pool.QueryRow(ctx,
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status) VALUES ($1::uuid, 'd', 'model-a', 'running') RETURNING id::text`,
		scanID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	var profileID string
	if err := gate.pool.QueryRow(ctx,
		`INSERT INTO model_profiles (name, model) VALUES ('归属测试', 'model-b') RETURNING id::text`).Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Authorize(ctx, scanID, runID, "attr-1", "investigate", 0, "model-a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := gate.Authorize(ctx, scanID, runID, "attr-2", "investigate", 0, "model-b", profileID); err != nil {
		t.Fatal(err)
	}
	rows, err := gate.pool.Query(ctx,
		`SELECT model_name, COALESCE(model_profile_id::text, '') FROM model_calls
		 WHERE run_id=$1::uuid ORDER BY request_id`, runID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got [][2]string
	for rows.Next() {
		var name, profile string
		if err := rows.Scan(&name, &profile); err != nil {
			t.Fatal(err)
		}
		got = append(got, [2]string{name, profile})
	}
	if len(got) != 2 || got[0] != [2]string{"model-a", ""} ||
		got[1] != [2]string{"model-b", profileID} {
		t.Fatalf("调用登记应记录实际使用的模型与配置编号: %+v", got)
	}
}
