package scanflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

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

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待%s超过 10 秒", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDispatcherDeliversOutbox 入库事务提交后自动派发：派发方运行期间，经真实入口写入的事件
// 被自动交给 Asynq 并记录派发结果，每条事件对应一条消息，没有重复。
func TestDispatcherDeliversOutbox(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	d := scanflow.NewDispatcher(f.pool, opt)
	t.Cleanup(func() { _ = d.Close() })

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx, 20*time.Millisecond) }()

	run, _, _ := f.toVerifies(t, 2)
	waitUntil(t, "全部事件被派发", func() bool {
		for _, ev := range f.outbox(t, run) {
			if !ev.dispatched {
				return false
			}
		}
		return true
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("停止派发方应返回 context.Canceled，实际 %v", err)
	}

	events := f.outbox(t, run)
	if len(events) != 4 {
		t.Fatalf("应有 4 条派发事件（plan、调查项、两个复核项），实际 %d 条", len(events))
	}
	assertDelivered(t, opt, events)
}

func TestDispatcherDispatchesAtMostOneBatch(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	d := scanflow.NewDispatcher(f.pool, opt)
	t.Cleanup(func() { _ = d.Close() })
	ctx := t.Context()
	run, _, _ := f.toVerifies(t, 100)

	if n, err := d.DispatchOnce(ctx); err != nil || n != 100 {
		t.Fatalf("一轮应派发 100 条，实际 %d 条，err=%v", n, err)
	}
	events := f.outbox(t, run)
	if len(events) != 102 {
		t.Fatalf("应有 102 条派发事件，实际 %d 条", len(events))
	}
	for i, ev := range events {
		if ev.dispatched != (i < 100) {
			t.Errorf("未按序号派发：事件 %d 的派发状态为 %t", ev.seq, ev.dispatched)
		}
	}

	if _, err := scanflow.NewReconciler(d).ReconcileOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for _, ev := range f.outbox(t, run) {
		if !ev.dispatched {
			t.Errorf("后续轮次应派发剩余事件，事件 %d 未派发", ev.seq)
		}
	}
	inspector := asynq.NewInspector(opt)
	defer inspector.Close()
	info, err := inspector.GetQueueInfo(scanflow.TopicWorkReady)
	if err != nil {
		t.Fatal(err)
	}
	if info.Pending != len(events) {
		t.Errorf("队列应有 %d 条消息，实际 %d 条", len(events), info.Pending)
	}
}

// TestReconcilerRedispatchesAfterBlockedDispatch 派发失败时由补偿器补派。Redis 的连接被拒绝期间，
// 新写入的事件派发失败并保持未派发，队列里没有新消息；连接恢复后执行一次补偿，未派发的
// 事件全部补派成功。期间一个执行方失联，它的租约过期：Redis 不可用时补偿失败，但重复补偿
// 不会为它堆积消息。
func TestReconcilerRedispatchesAfterBlockedDispatch(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	direct := redisOpt(t)
	proxy := startRedisProxy(t, direct.Addr)
	d := scanflow.NewDispatcher(f.pool, asynq.RedisClientOpt{Addr: proxy.addr(), DB: direct.DB})
	t.Cleanup(func() { _ = d.Close() })
	r := scanflow.NewReconciler(d)
	allEvents := func(runs ...scanflow.Run) []outboxEvent {
		var events []outboxEvent
		for _, run := range runs {
			events = append(events, f.outbox(t, run)...)
		}
		sort.Slice(events, func(i, j int) bool { return events[i].seq < events[j].seq })
		return events
	}

	// 连接正常：初始的 4 条消息已派发，一个执行方领取了其中一项。
	run, ids, _ := f.toVerifies(t, 2)
	if _, err := d.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Claim(ctx, ids[0], 1, "worker-1", longLease); err != nil {
		t.Fatal(err)
	}

	proxy.setBlocked(true)
	f.expireLease(t, ids[0])
	later := f.startRun(t)
	if _, err := d.DispatchOnce(ctx); err == nil {
		t.Fatal("Redis 连不上时派发应失败")
	}
	if ev := f.outbox(t, later)[0]; ev.dispatched {
		t.Errorf("派发失败后事件 %d 不应被标记为已派发", ev.seq)
	}
	if n := len(queuedMessages(t, direct)); n != 4 {
		t.Errorf("派发失败时队列里不应有新消息，实际 %d 条", n)
	}

	// Redis 不可用：两次补偿都失败，失联的工作项只补了一条，尚未派发出去。
	for i := 1; i <= 2; i++ {
		if _, err := r.ReconcileOnce(ctx); err == nil {
			t.Fatalf("Redis 连不上时第 %d 次补偿应失败", i)
		}
	}
	events := f.outbox(t, run)
	if n := len(events); n != 5 {
		t.Fatalf("Redis 不可用时失联的工作项只应补 1 条事件，运行应共 5 条，实际 %d 条", n)
	}
	if ev := events[4]; ev.dispatched || ev.workID != ids[0] {
		t.Errorf("补写的事件应属于失联的工作项且未派发，实际 %+v", ev)
	}

	// 连接恢复：一次补偿把未派发的事件全部补派。
	proxy.setBlocked(false)
	if _, err := r.ReconcileOnce(ctx); err != nil {
		t.Fatalf("连接恢复后补偿应成功: %v", err)
	}
	assertDelivered(t, direct, allEvents(run, later))
}

// TestReconcilerRedispatchesExpiredLease 租约过期后由补偿器补派：执行方因为收到了消息才去领取，
// 领取后失联，补偿器为它写入一条新的派发事件并派发。同一次租约过期只补一条；运行被暂停或
// 已结束时不补；重新领取后再次过期会再补。
func TestReconcilerRedispatchesExpiredLease(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	d := scanflow.NewDispatcher(f.pool, opt)
	t.Cleanup(func() { _ = d.Close() })
	r := scanflow.NewReconciler(d)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 2)
	a, b := ids[0], ids[1]
	// 初始的 4 条消息都已派发，两个执行方各领取一项后都没有提交。
	if _, err := d.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, err := f.svc.Claim(ctx, id, 1, "worker-1", longLease); err != nil {
			t.Fatal(err)
		}
	}
	eventsOf := func(workID string) []outboxEvent {
		var evs []outboxEvent
		for _, ev := range f.outbox(t, run) {
			if ev.workID == workID {
				evs = append(evs, ev)
			}
		}
		return evs
	}
	reconcile := func(what string, want int) {
		t.Helper()
		n, err := r.ReconcileOnce(ctx)
		if err != nil || n != want {
			t.Fatalf("%s：应补派 %d 条，实际 %d 条，err=%v", what, want, n, err)
		}
	}

	reconcile("租约未过期时", 0)
	if got := len(f.outbox(t, run)); got != 4 {
		t.Fatalf("租约未过期时不应新增派发事件，实际共 %d 条", got)
	}

	// 租约已过期，但运行被暂停：不补。
	f.expireLease(t, a)
	if _, err := f.pool.Exec(ctx, `UPDATE review_runs SET control_state = 'paused' WHERE id = $1::uuid`, run.RunID); err != nil {
		t.Fatal(err)
	}
	reconcile("运行被暂停时", 0)

	// 运行恢复执行：为 A 补一条并派发。
	if _, err := f.pool.Exec(ctx, `UPDATE review_runs SET control_state = 'active' WHERE id = $1::uuid`, run.RunID); err != nil {
		t.Fatal(err)
	}
	reconcile("租约过期且运行在执行时", 1)
	if got := len(eventsOf(a)); got != 2 {
		t.Fatalf("A 应有 2 条派发事件，实际 %d 条", got)
	}
	assertDelivered(t, opt, f.outbox(t, run))

	// 同一次租约过期只补一条。
	reconcile("同一次租约过期被重复补偿时", 0)
	if got := len(eventsOf(a)); got != 2 {
		t.Fatalf("重复补偿不应新增派发事件，A 实际 %d 条", got)
	}

	// 另一个执行方重新领取后再次失联：再补一条。
	if _, err := f.svc.Claim(ctx, a, 1, "worker-2", longLease); err != nil {
		t.Fatal(err)
	}
	reconcile("重新领取后租约未过期时", 0)
	f.expireLease(t, a)
	reconcile("重新领取后再次过期时", 1)

	// 运行已结束：B 的租约即使过期也不补。
	f.expireLease(t, b)
	if _, err := f.st.FinishRunReport(ctx, run.RunID, "failed", []byte(`{}`), nil); err != nil {
		t.Fatal(err)
	}
	reconcile("运行已结束时", 0)
	if got := len(eventsOf(b)); got != 1 {
		t.Fatalf("运行已结束后不应为 B 新增派发事件，实际 %d 条", got)
	}
}

type blockDispatchUpdateTracer struct {
	once      sync.Once
	writeback chan struct{}
	resume    chan struct{}
}

func (b *blockDispatchUpdateTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.Contains(data.SQL, "UPDATE outbox_events") {
		b.once.Do(func() {
			close(b.writeback)
			select {
			case <-b.resume:
			case <-ctx.Done():
			}
		})
	}
	return ctx
}

func (b *blockDispatchUpdateTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {
}

func TestReconcilerRedispatchesAfterLateDispatchRecord(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	ctx := t.Context()
	writeback := make(chan struct{})
	resume := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	cfg := f.pool.Config()
	// Redis 已接收消息，派发方在事务内准备写回 dispatched_at 之前暂停。
	cfg.ConnConfig.Tracer = &blockDispatchUpdateTracer{writeback: writeback, resume: resume}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	defer unblock()
	d := scanflow.NewDispatcher(pool, opt)
	t.Cleanup(func() { _ = d.Close() })
	r := scanflow.NewReconciler(d)
	run := f.startRun(t)
	event := f.outbox(t, run)[0]

	done := make(chan error, 1)
	go func() {
		_, err := d.DispatchOnce(ctx)
		done <- err
	}()
	await(t, writeback, "派发方准备写回时间")
	if msgs := queuedMessages(t, opt); len(msgs) != 1 || msgs[0].Seq != event.seq {
		t.Fatalf("数据库尚未记录派发时间时，队列中应已有原始消息，实际 %+v", msgs)
	}
	if _, err := f.svc.Claim(ctx, event.workID, event.generation, "worker-1", longLease); err != nil {
		t.Fatal(err)
	}
	f.expireLease(t, event.workID)
	unblock()
	if err := await(t, done, "原始事件写回派发时间"); err != nil {
		t.Fatal(err)
	}

	n, err := r.ReconcileOnce(ctx)
	if err != nil || n != 1 {
		t.Fatalf("原始消息延迟写回后仍应补偿 1 条，实际 %d 条，err=%v", n, err)
	}
	events := f.outbox(t, run)
	if len(events) != 2 {
		t.Fatalf("应有原始事件和补偿事件各 1 条，实际 %+v", events)
	}
	assertDelivered(t, opt, events)
}

func TestConcurrentReconcilerCreatesOneRecoveryEvent(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	d := scanflow.NewDispatcher(f.pool, opt)
	t.Cleanup(func() { _ = d.Close() })
	ctx := t.Context()
	run := f.startRun(t)
	event := f.outbox(t, run)[0]
	if _, err := d.DispatchOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Claim(ctx, event.workID, event.generation, "worker-1", longLease); err != nil {
		t.Fatal(err)
	}
	f.expireLease(t, event.workID)

	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `LOCK TABLE outbox_events IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	type result struct {
		count int
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		r := scanflow.NewReconciler(d)
		go func() {
			n, err := r.ReconcileOnce(ctx)
			results <- result{count: n, err: err}
		}()
	}
	f.waitForLockWaiters(t, 2)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	total := 0
	for range 2 {
		res := await(t, results, "并发补偿结束")
		if res.err != nil {
			t.Fatal(res.err)
		}
		total += res.count
	}
	events := f.outbox(t, run)
	if total != 1 || len(events) != 2 || events[1].workID != event.workID || !events[1].dispatched {
		t.Fatalf("两个补偿器应只增加 1 条已派发的补偿事件，实际新增 %d 条，事件 %+v", total, events)
	}
}

// redisProxy 在测试与真实 Redis 之间转发连接。阻断期间，已有的连接被关闭、新建的连接被
// 立即关闭，客户端得到的是真实的连接错误，而不是伪造的应答。
type redisProxy struct {
	listener net.Listener
	target   string
	mu       sync.Mutex
	blocked  bool
	active   map[net.Conn]struct{}
}

func startRedisProxy(t *testing.T, target string) *redisProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &redisProxy{listener: ln, target: target, active: map[net.Conn]struct{}{}}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(conn)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

func (p *redisProxy) addr() string { return p.listener.Addr().String() }

func (p *redisProxy) setBlocked(blocked bool) {
	p.mu.Lock()
	p.blocked = blocked
	var conns []net.Conn
	if blocked {
		for c := range p.active {
			conns = append(conns, c)
		}
	}
	p.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (p *redisProxy) serve(conn net.Conn) {
	defer conn.Close()
	p.mu.Lock()
	if p.blocked {
		p.mu.Unlock()
		return
	}
	p.active[conn] = struct{}{}
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.active, conn)
		p.mu.Unlock()
	}()
	upstream, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer upstream.Close()
	go func() {
		_, _ = io.Copy(upstream, conn)
		_ = upstream.Close()
	}()
	_, _ = io.Copy(conn, upstream)
}
