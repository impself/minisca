package scanflow_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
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

// longLease 足够覆盖一次测试的执行时间。
const longLease = time.Hour

// toVerifies 中调查项提交的生效记录编号与结果。重放必须使用完全相同的字节。
const invEffectID = "inv-1:1"

var invResult = []byte(`{"candidates":[1,2,3]}`)

// finishPlan 让 plan 经真实的领取与生效完成，并展开 n 段调查。
func (f fixture) finishPlan(t *testing.T, run scanflow.Run, n int) {
	t.Helper()
	ctx := t.Context()
	plan := f.load(t, run).items["plan"]
	lease, err := f.svc.Claim(ctx, plan.id, 1, "worker-plan", longLease)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.svc.CommitEffect(ctx, lease, "plan:1", []byte(`{"questions":["q1"]}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, run, investigates(n))
	})
	if err != nil {
		t.Fatal(err)
	}
}

// toVerifies 准备一条走到复核阶段的运行：plan 与调查都经真实的领取与生效完成，调查
// 产生 n 个候选，n 个复核项均为 ready。返回复核项的工作项编号与调查项的领取凭证。
func (f fixture) toVerifies(t *testing.T, n int) (scanflow.Run, []string, scanflow.Lease) {
	t.Helper()
	ctx := t.Context()
	run := f.startRun(t)
	f.finishPlan(t, run, 1)
	inv := f.load(t, run).items["inv-1"]
	lease, err := f.svc.Claim(ctx, inv.id, 1, "worker-inv", longLease)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = f.svc.CommitEffect(ctx, lease, invEffectID, invResult, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, run, "inv-1", payloads(n))
	})
	if err != nil {
		t.Fatal(err)
	}
	g := f.load(t, run)
	ids := make([]string, n)
	for i := range n {
		ids[i] = g.items[fmt.Sprintf("inv-1/V-C%d", i+1)].id
	}
	return run, ids, lease
}

func (f fixture) itemStatus(t *testing.T, id string) string {
	t.Helper()
	var status string
	if err := f.pool.QueryRow(t.Context(), `SELECT status FROM work_items WHERE id = $1::uuid`, id).Scan(&status); err != nil {
		t.Fatal(err)
	}
	return status
}

// expireLease 把工作项的租约截止时间设为它最近一次被领取的时间，表示领取后租约已到期。
// 不依赖计时。真实运行中执行方先收到消息才去领取，所以这个时间一定晚于之前消息的派发时间。
func (f fixture) expireLease(t *testing.T, workID string) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(),
		`UPDATE work_items SET lease_until = updated_at WHERE id = $1::uuid`, workID); err != nil {
		t.Fatal(err)
	}
}

// setOnlyAttempt 把工作项的最大尝试次数改为 1，使下一次失败就是最终失败。
func (f fixture) setOnlyAttempt(t *testing.T, ids ...string) {
	t.Helper()
	if _, err := f.pool.Exec(t.Context(),
		`UPDATE work_items SET max_attempts = 1 WHERE id = ANY($1::uuid[])`, ids); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) effectCount(t *testing.T, workID string) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM work_effects WHERE work_id = $1::uuid`, workID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// runState 是运行的当前状态与 run.finished 事件数。事件的运行编号保存在 payload 中。
type runState struct {
	status, failure, control, report string
	finished                         bool
	finishedEvents                   int
}

func (f fixture) runState(t *testing.T, run scanflow.Run) runState {
	t.Helper()
	var s runState
	if err := f.pool.QueryRow(t.Context(),
		`SELECT status, COALESCE(failure, ''), control_state, COALESCE(report::text, ''),
		   finished_at IS NOT NULL,
		   (SELECT count(*) FROM scan_events
		    WHERE scan_id = $1::uuid AND type = 'run.finished' AND payload->>'run_id' = $2)
		 FROM review_runs WHERE id = $2::uuid`, run.ScanID, run.RunID,
	).Scan(&s.status, &s.failure, &s.control, &s.report, &s.finished, &s.finishedEvents); err != nil {
		t.Fatal(err)
	}
	return s
}

// assertRunEndedBy 断言运行已因 workKey 最终失败而结束：汇总项为 skipped 并记录该工作项，
// 没有汇总的派发事件，运行 failed 且 control_state 不变，只有一条 run.finished。
func (f fixture) assertRunEndedBy(t *testing.T, run scanflow.Run, workKey string) {
	t.Helper()
	g := f.load(t, run)
	final := g.items["finalize"]
	if final.status != "skipped" || !strings.Contains(final.result, workKey) {
		t.Errorf("汇总项应因 %s 被跳过并记录该工作项，实际 status=%s result=%s", workKey, final.status, final.result)
	}
	if n := g.outbox["finalize"]; n != 0 {
		t.Errorf("汇总项不应有派发事件，实际 %d 条", n)
	}
	state := f.runState(t, run)
	if state.status != "failed" || !state.finished || state.finishedEvents != 1 || state.control != "active" {
		t.Errorf("运行应 failed、只有一条 run.finished 且 control_state 不变，实际 %+v", state)
	}
	if !strings.Contains(state.failure, workKey) {
		t.Errorf("运行的 failure 应包含失败的 work_key %s，实际 %q", workKey, state.failure)
	}
}

// redisAddr 返回专用测试 Redis 的地址；未设置时跳过依赖真实 Redis 的用例。
// 这个 Redis 必须是专门用于测试的实例：用例会清空自己使用的逻辑库。
func redisAddr(t *testing.T) string {
	t.Helper()
	addr := os.Getenv("MINISCA_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("设置 MINISCA_TEST_REDIS_ADDR 后执行依赖真实 Redis 的集成测试")
	}
	return addr
}

// redisDBCounter 为每个用例分配一个 Redis 逻辑库，避免同一进程内的用例之间消息混在一起。
var redisDBCounter atomic.Int32

// redisOpt 返回连接专用测试 Redis 某个逻辑库的选项，并先清空这个逻辑库。逻辑库只有 16 个，
// 编号循环使用；清空之后，同一个 Redis 可以被反复用于多次运行而不会残留上一次的消息。
func redisOpt(t *testing.T) asynq.RedisClientOpt {
	t.Helper()
	addr := redisAddr(t)
	db := int((redisDBCounter.Add(1)-1)%14) + 1
	client := redis.NewClient(&redis.Options{Addr: addr, DB: db})
	defer client.Close()
	if err := client.FlushDB(t.Context()).Err(); err != nil {
		t.Fatalf("清空专用 Redis 逻辑库 %d: %v", db, err)
	}
	return asynq.RedisClientOpt{Addr: addr, DB: db}
}

// outboxEvent 是一条派发事件：seq 与 work_id 标识它，dispatched 表示是否已派发。
type outboxEvent struct {
	seq        int64
	workID     string
	generation int
	dispatched bool
}

func (f fixture) outbox(t *testing.T, run scanflow.Run) []outboxEvent {
	t.Helper()
	rows, err := f.pool.Query(t.Context(),
		`SELECT seq, work_id::text, generation, dispatched_at IS NOT NULL FROM outbox_events
		 WHERE run_id = $1::uuid AND generation = $2 ORDER BY seq`, run.RunID, run.Generation)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var events []outboxEvent
	for rows.Next() {
		var ev outboxEvent
		if err := rows.Scan(&ev.seq, &ev.workID, &ev.generation, &ev.dispatched); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}

// queuedMessages 返回 Asynq 队列中等待执行的消息，按派发序号排序。每条消息的类型必须是
// work.ready，内容必须只有派发序号、工作项编号与任务代次三个字段。
func queuedMessages(t *testing.T, opt asynq.RedisClientOpt) []scanflow.Message {
	t.Helper()
	inspector := asynq.NewInspector(opt)
	defer inspector.Close()
	tasks, err := inspector.ListPendingTasks(scanflow.TopicWorkReady)
	if errors.Is(err, asynq.ErrQueueNotFound) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var msgs []scanflow.Message
	for _, task := range tasks {
		if task.Type != scanflow.TopicWorkReady {
			t.Errorf("消息类型应为 %s，实际 %s", scanflow.TopicWorkReady, task.Type)
		}
		var fields map[string]json.RawMessage
		var m scanflow.Message
		if err := json.Unmarshal(task.Payload, &fields); err != nil {
			t.Fatalf("消息内容不是 JSON 对象: %v", err)
		}
		if err := json.Unmarshal(task.Payload, &m); err != nil {
			t.Fatalf("消息内容不是预期的结构: %v", err)
		}
		if len(fields) != 3 {
			t.Errorf("消息只应带三个编号字段，实际 %d 个: %s", len(fields), task.Payload)
		}
		msgs = append(msgs, m)
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
	return msgs
}

// assertDelivered 断言队列中的消息与 Outbox 中已派发的事件一一对应，且每条事件都已派发。
func assertDelivered(t *testing.T, opt asynq.RedisClientOpt, events []outboxEvent) {
	t.Helper()
	for _, ev := range events {
		if !ev.dispatched {
			t.Errorf("派发事件 %d（%s）应已派发", ev.seq, ev.workID)
		}
	}
	msgs := queuedMessages(t, opt)
	if len(msgs) != len(events) {
		t.Fatalf("队列中应有 %d 条消息，实际 %d 条", len(events), len(msgs))
	}
	for i, ev := range events {
		if msgs[i].Seq != ev.seq || msgs[i].WorkID != ev.workID || msgs[i].Generation != ev.generation {
			t.Errorf("第 %d 条消息应为 {%d %s %d}，实际 {%d %s %d}",
				i+1, ev.seq, ev.workID, ev.generation, msgs[i].Seq, msgs[i].WorkID, msgs[i].Generation)
		}
	}
}

// pollUntil 每隔 10ms 轮询一次 cond 直到成立；超过期限调用 fail 报告失败并停止等待。
func pollUntil(t *testing.T, timeout time.Duration, cond func() bool, fail func()) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			fail()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	pollUntil(t, 10*time.Second, cond, func() { t.Fatalf("等待%s超过 10 秒", what) })
}

// lockWaiters 返回本测试的连接中正在等待锁的会话数。
func (f fixture) lockWaiters(t *testing.T) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM pg_stat_activity WHERE application_name = $1 AND wait_event_type = 'Lock'`,
		f.app).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// waitForLockWaiters 等到正在等待锁的会话数等于 want。超出期限说明预期中的阻塞没有发生。
func (f fixture) waitForLockWaiters(t *testing.T, want int) {
	t.Helper()
	var n int
	pollUntil(t, 10*time.Second, func() bool { n = f.lockWaiters(t); return n == want }, func() {
		t.Fatalf("正在等待锁的会话数应为 %d，实际 %d", want, n)
	})
}

// holdRun 在测试自己的事务里锁住运行行，让其他事务停在锁运行行这一步，直到调用方提交。
func (f fixture) holdRun(t *testing.T, run scanflow.Run) pgx.Tx {
	t.Helper()
	tx, err := f.pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), `SELECT 1 FROM review_runs WHERE id = $1::uuid FOR UPDATE`, run.RunID); err != nil {
		t.Fatal(err)
	}
	return tx
}

// assertNoDeadlock 把数据库以死锁为由中止事务的情况单独报出来。
func assertNoDeadlock(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), "deadlock") {
			t.Errorf("事务被数据库以死锁中止: %v", err)
		}
	}
}

// await 等待一个结果；超过期限报告失败并返回零值，避免用例卡住。
func await[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(10 * time.Second):
		t.Errorf("等待%s超过 10 秒", what)
		var zero T
		return zero
	}
}

// assertReplayAfterRun 断言运行结束后，对已经生效的结果再次提交仍返回原结果，不调用 next。
func assertReplayAfterRun(t *testing.T, f fixture, lease scanflow.Lease, effectID string, result []byte) {
	t.Helper()
	var nextCalls atomic.Int32
	saved, replayed, err := f.svc.CommitEffect(t.Context(), lease, effectID, result, func(ctx context.Context, tx pgx.Tx) error {
		nextCalls.Add(1)
		return nil
	})
	if !replayed || err != nil || !sameJSON(string(saved), string(result)) || nextCalls.Load() != 0 {
		t.Errorf("运行结束后重放已生效的结果应返回原结果且不调用 next: replayed=%v saved=%s err=%v next=%d",
			replayed, saved, err, nextCalls.Load())
	}
}
