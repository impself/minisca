package scanflow_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sync"
	"testing"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type fixture struct {
	svc  *scanflow.Service
	pool *pgxpool.Pool
	st   *store.Store
	app  string // 连接池的 application_name，并发用例据此只统计本测试的连接
}

// newFlow 在独立 schema 中应用全部迁移，返回同一 schema 的 Worker 入口、连接池与存储入口。
func newFlow(t *testing.T) fixture {
	t.Helper()
	dsn := os.Getenv("MINISCA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("设置 MINISCA_TEST_PG_DSN 后执行真实 PostgreSQL 集成测试")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })

	var seed [4]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatal(err)
	}
	schema := "minisca_flow_" + hex.EncodeToString(seed[:])
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	// t.Context() 在 Cleanup 运行前已被取消，用它执行 DROP 会让测试 schema 留在测试库里。
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })

	// 与应用同一套迁移建表，避免 schema 漂移。
	st, err := store.Connect(ctx, dsn+" search_path="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// 连接带 application_name，并发用例按它在 pg_stat_activity 中识别本测试的会话。
	pool, err := pgxpool.New(ctx, dsn+" search_path="+schema+" application_name="+schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return fixture{svc: scanflow.New(pool), pool: pool, st: st, app: schema}
}

// startRun 经真实入口建立一条进行中的运行，并登记它的 plan 工作项。
func (f fixture) startRun(t *testing.T) scanflow.Run {
	t.Helper()
	ctx := t.Context()
	task, err := f.st.CreateTask(ctx, store.TaskInput{Goal: "ScanFlow 建图测试"})
	if err != nil {
		t.Fatal(err)
	}
	const digest = "sha256:scanflow-graph"
	if err := f.st.MarkTaskReady(ctx, task.ID, "/tmp/src-scanflow", digest, 1); err != nil {
		t.Fatal(err)
	}
	runID, err := f.st.StartReviewWithBudget(ctx, store.ReviewRunInput{TaskID: task.ID, SnapshotDigest: digest,
		Model: "glm-test", Focus: "查注入", ComposedGoal: "goal+focus", MaxCalls: 4, MaxTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	run := scanflow.Run{ScanID: task.ID, RunID: runID, Generation: 1}
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.EnqueuePlan(ctx, tx, run, []byte(`{"goal":"goal+focus"}`))
	})
	return run
}

// commit 让建图入口各自在一个真实事务里执行，对应 CommitEffect 的事务边界。
func (f fixture) commit(t *testing.T, fn func(ctx context.Context, tx pgx.Tx) error) {
	t.Helper()
	ctx := t.Context()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := fn(ctx, tx); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
}

func investigates(n int) []scanflow.Item {
	items := make([]scanflow.Item, n)
	for i := range n {
		items[i] = scanflow.Item{Key: fmt.Sprintf("inv-%d", i+1), Payload: []byte(fmt.Sprintf(`{"question":"q%d"}`, i+1))}
	}
	return items
}

func payloads(n int) [][]byte {
	out := make([][]byte, n)
	for i := range n {
		out[i] = []byte(fmt.Sprintf(`{"candidate":%d}`, i+1))
	}
	return out
}

type workItem struct {
	id, kind, status, payload, result string
	pending                           int
}

// graph 是从数据库读回的一次运行代次：工作项按 work_key 索引，依赖边为
// 上游到下游，派发事件按 work_key 计数。
type graph struct {
	items  map[string]workItem
	edges  [][2]string
	outbox map[string]int
}

func (f fixture) load(t *testing.T, run scanflow.Run) graph {
	t.Helper()
	ctx := t.Context()
	g := graph{items: map[string]workItem{}, outbox: map[string]int{}}

	rows, err := f.pool.Query(ctx,
		`SELECT id::text, work_key, kind, status, pending_deps, payload::text, COALESCE(result::text, '')
		 FROM work_items WHERE run_id=$1::uuid AND generation=$2`, run.RunID, run.Generation)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var it workItem
		var key string
		if err := rows.Scan(&it.id, &key, &it.kind, &it.status, &it.pending, &it.payload, &it.result); err != nil {
			t.Fatal(err)
		}
		g.items[key] = it
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()

	rows, err = f.pool.Query(ctx,
		`SELECT up.work_key, down.work_key FROM work_deps d
		 JOIN work_items up ON up.id = d.upstream_id
		 JOIN work_items down ON down.id = d.downstream_id
		 WHERE d.run_id=$1::uuid AND d.generation=$2`, run.RunID, run.Generation)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var edge [2]string
		if err := rows.Scan(&edge[0], &edge[1]); err != nil {
			t.Fatal(err)
		}
		g.edges = append(g.edges, edge)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()

	rows, err = f.pool.Query(ctx,
		`SELECT w.work_key, count(*) FROM outbox_events o
		 JOIN work_items w ON w.id = o.work_id
		 WHERE o.run_id=$1::uuid AND o.generation=$2
		 GROUP BY w.work_key`, run.RunID, run.Generation)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var key string
		var n int
		if err := rows.Scan(&key, &n); err != nil {
			t.Fatal(err)
		}
		g.outbox[key] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	rows.Close()
	return g
}

// stage 是固定阶段模板的阶段顺序。
var stage = map[string]int{"plan": 0, "investigate": 1, "verify": 2, "finalize": 3}

// assertTemplate 断言依赖边全部由固定阶段模板生成：每条边都指向汇总项，并且从较早
// 阶段指向较晚阶段；每个调查项和复核项恰好一条。所有边都向前，沿边走不可能回到起点。
func assertTemplate(t *testing.T, g graph) {
	t.Helper()
	for _, e := range g.edges {
		if e[1] != "finalize" || stage[g.items[e[0]].kind] >= stage[g.items[e[1]].kind] {
			t.Errorf("依赖边 %s → %s 不符合固定阶段模板", e[0], e[1])
		}
	}
	want := 0
	for _, it := range g.items {
		if it.kind == "investigate" || it.kind == "verify" {
			want++
		}
	}
	if len(g.edges) != want {
		t.Errorf("调查项与复核项共 %d 个，应有同样数量的依赖边，实际 %d 条", want, len(g.edges))
	}
}

// assertFinalize 断言汇总项的前置数与就绪状态：上游未全部完成时它仍在等待且没有
// 派发事件；全部完成后它为 ready、前置数为 0，派发事件恰好一条。
func assertFinalize(t *testing.T, g graph, wantPending int, done bool) {
	t.Helper()
	final := g.items["finalize"]
	got := fmt.Sprintf("status=%s pending_deps=%d outbox=%d", final.status, final.pending, g.outbox["finalize"])
	if done && (final.status != "ready" || final.pending != 0 || g.outbox["finalize"] != 1) {
		t.Errorf("汇总项应已就绪且派发事件恰好一条，实际 %s", got)
	}
	if !done && (final.status != "waiting_deps" || final.pending != wantPending || g.outbox["finalize"] != 0) {
		t.Errorf("汇总项应在等待，前置数应为 %d 且没有派发事件，实际 %s", wantPending, got)
	}
}

// assertPayload 断言工作项保存的载荷与传入的一致。
func assertPayload(t *testing.T, g graph, key string, want []byte) {
	t.Helper()
	if !sameJSON(g.items[key].payload, string(want)) {
		t.Errorf("%s 的载荷应为 %s，实际 %s", key, want, g.items[key].payload)
	}
}

// sameJSON 比较解析后的 JSON 值。jsonb 会规范空白并重排键，不能按文本比较。
func sameJSON(a, b string) bool {
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

// TestFixedTemplate 调用真实建图入口，覆盖单调查、多调查、零候选与多候选：每一步之后
// 依赖边都符合固定阶段模板，载荷原样保存，汇总项的前置数等于未完成的调查数与已创建
// 但未完成的复核数之和，上游未全部完成时它不进入 ready、没有派发事件。
// 工作项自身的状态流转由 V3-S03 的 CommitEffect 负责，这里以建图入口被调用来表示上游完成。
func TestFixedTemplate(t *testing.T) {
	f := newFlow(t)
	for _, tc := range []struct {
		name         string
		investigates int
		candidates   []int // 每段调查完成时产生的候选数，按完成顺序
	}{
		{"单调查", 1, []int{2}},
		{"多调查", 3, []int{1, 0, 2}},
		{"零候选", 2, []int{0, 0}},
		{"多候选", 1, []int{4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.startRun(t)
			g := f.load(t, run)
			if p := g.items["plan"]; p.kind != "plan" || p.status != "ready" || g.outbox["plan"] != 1 {
				t.Fatalf("plan 工作项应为 ready 且有 1 条派发事件，实际 %+v outbox=%d", p, g.outbox["plan"])
			}

			items := investigates(tc.investigates)
			f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
				return scanflow.ExpandPlan(ctx, tx, run, items)
			})
			g = f.load(t, run)
			assertTemplate(t, g)
			assertFinalize(t, g, tc.investigates, false)
			for _, it := range items {
				assertPayload(t, g, it.Key, it.Payload)
			}

			pending := tc.investigates
			for i, m := range tc.candidates {
				inv := fmt.Sprintf("inv-%d", i+1)
				cands := payloads(m)
				f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
					return scanflow.ExpandInvestigate(ctx, tx, run, inv, cands)
				})
				g = f.load(t, run)
				assertTemplate(t, g)
				for j, payload := range cands {
					key := fmt.Sprintf("%s/V-C%d", inv, j+1)
					if it := g.items[key]; it.kind != "verify" || it.status != "ready" || it.pending != 0 {
						t.Errorf("复核项 %s 应为 ready 且无前置，实际 %+v", key, it)
					}
					assertPayload(t, g, key, payload)
				}
				pending += m - 1
				assertFinalize(t, g, pending, pending == 0)
				for range m {
					f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
						return scanflow.ReleaseFinalize(ctx, tx, run)
					})
					pending--
					g = f.load(t, run)
					assertTemplate(t, g)
					assertFinalize(t, g, pending, pending == 0)
				}
			}
		})
	}
}

// TestFinalizeWaitsForSlowInvestigate 是规格 3.1 节的交错用例：两段调查的初值为 2；
// 第一段产生三个复核后为 4，三个复核全部完成而第二段未完成时为 1；第二段产生一个
// 复核后仍为 1，最后一个复核完成后才为 0。此前属于汇总项的派发事件为零条，此后恰好一条。
func TestFinalizeWaitsForSlowInvestigate(t *testing.T) {
	f := newFlow(t)
	run := f.startRun(t)
	release := func() {
		f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ReleaseFinalize(ctx, tx, run)
		})
	}
	expand := func(key string, n int) {
		f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandInvestigate(ctx, tx, run, key, payloads(n))
		})
	}

	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, run, investigates(2))
	})
	assertFinalize(t, f.load(t, run), 2, false)

	expand("inv-1", 3)
	assertFinalize(t, f.load(t, run), 4, false)
	for range 3 {
		release()
	}
	assertFinalize(t, f.load(t, run), 1, false)

	expand("inv-2", 1)
	assertFinalize(t, f.load(t, run), 1, false)
	release()
	assertFinalize(t, f.load(t, run), 0, true)
}

// TestConcurrentReleaseReadyOnce 以两个 goroutine 同时完成汇总项的最后两个前置：汇总项
// 只进入 ready 一次，派发事件恰好一条；此后的重复完成被拒绝，不改动结果。
func TestConcurrentReleaseReadyOnce(t *testing.T) {
	f := newFlow(t)
	run := f.startRun(t)
	ctx := t.Context()
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, run, investigates(1))
	})
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, run, "inv-1", payloads(2))
	})
	assertFinalize(t, f.load(t, run), 2, false)

	release := func() error {
		tx, err := f.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if err := scanflow.ReleaseFinalize(ctx, tx, run); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if err := release(); err != nil {
				t.Errorf("并发完成前置: %v", err)
			}
		}()
	}
	close(start)
	wg.Wait()
	assertFinalize(t, f.load(t, run), 0, true)

	// 汇总项已经就绪：迟到的重复完成不能把计数减成负数，也不能再产生派发事件。
	if err := release(); err == nil {
		t.Fatal("汇总项不再等待时，重复完成应返回错误")
	}
	assertFinalize(t, f.load(t, run), 0, true)
}
