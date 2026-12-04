package scanflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// killAndWaitSubprocess 返回一个幂等的强杀并回收子进程函数，供成功路径与 t.Cleanup 共用，
// 防止前置断言失败时只 Kill 未 Wait 留下孤儿/僵尸进程。
func killAndWaitSubprocess(cmd *exec.Cmd) func() error {
	var once sync.Once
	var waitErr error
	return func() error {
		once.Do(func() {
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
				waitErr = cmd.Wait()
			}
		})
		return waitErr
	}
}

// TestFaultS11DispatcherSubprocess 供 TestFaultS11CrashBeforeDispatch 以独立 OS 进程运行。
// 直接执行生产 Dispatcher.DispatchOnce，使父进程可在其读库后、写入 Redis 前发起强杀。
func TestFaultS11DispatcherSubprocess(t *testing.T) {
	if os.Getenv("MINISCA_S11_HELPER") != "1" {
		t.Skip("仅由 TestFaultS11CrashBeforeDispatch 作为子进程触发")
	}
	dsn := os.Getenv("MINISCA_S11_DSN")
	redisAddr := os.Getenv("MINISCA_S11_REDIS")
	redisDB, err := strconv.Atoi(os.Getenv("MINISCA_S11_REDIS_DB"))
	if err != nil {
		t.Fatalf("parse MINISCA_S11_REDIS_DB: %v", err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pg: %v", err)
	}
	defer pool.Close()

	d := scanflow.NewDispatcher(pool, asynq.RedisClientOpt{Addr: redisAddr, DB: redisDB})
	defer func() { _ = d.Close() }()
	_, _ = d.DispatchOnce(ctx)
}

// TestFaultS11CrashBeforeDispatch 验证 V3-S11（故障试验 A：派发前崩溃）：
// 事务提交 ready 工作项与 outbox 记录后，独立 Dispatcher 子进程在读库后、尚未向 Redis
// 投递消息前被强杀；重启补偿后 Reconciler 补发并由双 Worker 完成整条 DAG，
// 有效报告数 = 1、重复生效结果 = 0，并记录恢复耗时。
func TestFaultS11CrashBeforeDispatch(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	ctx := t.Context()

	run := f.startRun(t)

	// 1. 强杀前先通过拦截 TCP 监听卡住独立 Dispatcher 进程向 Redis 的首次连接（零字节转发给真实 Redis）。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen intercept proxy: %v", err)
	}
	defer ln.Close()

	reachedRedisAttempt := make(chan struct{})
	var signalOnce sync.Once
	var heldConnsMu sync.Mutex
	var heldConns []net.Conn
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			heldConnsMu.Lock()
			heldConns = append(heldConns, conn)
			heldConnsMu.Unlock()
			signalOnce.Do(func() { close(reachedRedisAttempt) })
		}
	}()
	t.Cleanup(func() {
		heldConnsMu.Lock()
		for _, c := range heldConns {
			_ = c.Close()
		}
		heldConnsMu.Unlock()
	})

	subDSN := os.Getenv("MINISCA_TEST_PG_DSN") + " search_path=" + f.app
	cmd := exec.Command(os.Args[0], "-test.run=^TestFaultS11DispatcherSubprocess$")
	cmd.Env = append(os.Environ(),
		"MINISCA_S11_HELPER=1",
		"MINISCA_S11_DSN="+subDSN,
		"MINISCA_S11_REDIS="+ln.Addr().String(),
		"MINISCA_S11_REDIS_DB="+strconv.Itoa(opt.DB),
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start dispatcher subprocess: %v", err)
	}
	killSubprocess := killAndWaitSubprocess(cmd)
	t.Cleanup(func() { _ = killSubprocess() })

	// 等子进程完成 DB 查询并触达 Redis 连接点（此时仍未向真实 Redis 发送任何消息）。
	select {
	case <-reachedRedisAttempt:
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for dispatcher subprocess to read outbox and attempt Redis enqueue")
	}

	// 2. 中止 Dispatcher 前的关键断言：DB 已提交 ready 工作项与未派发 outbox，同时 Redis 尚未收到消息。
	var readyCount int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*) FROM work_items WHERE run_id = $1::uuid AND kind = 'plan' AND status = 'ready' AND attempt = 0`,
		run.RunID).Scan(&readyCount); err != nil {
		t.Fatal(err)
	}
	if readyCount != 1 {
		t.Fatalf("中止前应存在 1 条 ready plan 工作项，实际 %d", readyCount)
	}
	eventsBeforeKill := f.outbox(t, run)
	if len(eventsBeforeKill) != 1 || eventsBeforeKill[0].dispatched {
		t.Fatalf("中止前应存在 1 条未派发 outbox 记录，实际 %+v", eventsBeforeKill)
	}
	if msgs := queuedMessages(t, opt); len(msgs) != 0 {
		t.Fatalf("中止前真实 Redis 不应收到任何对应消息，实际 %+v", msgs)
	}

	// 3. 强杀独立 Dispatcher 进程（模拟派发前崩溃）。
	if killErr := killSubprocess(); killErr == nil {
		t.Fatal("预期被强杀的 Dispatcher 子进程返回非零退出状态")
	}
	_ = ln.Close()

	// 强杀后再次确认 DB 仍未派发且 Redis 仍无消息。
	if evs := f.outbox(t, run); len(evs) != 1 || evs[0].dispatched {
		t.Fatalf("强杀后 outbox 仍应保持未派发，实际 %+v", evs)
	}
	if msgs := queuedMessages(t, opt); len(msgs) != 0 {
		t.Fatalf("强杀后真实 Redis 仍不应收到消息，实际 %+v", msgs)
	}

	// 4. 启动补偿与双 Worker 恢复整条 3 级 DAG（plan -> investigate -> 2×verify -> finalize），记录恢复耗时。
	recoverStart := time.Now()
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	execute := func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
		switch lease.Kind {
		case "plan":
			return scanflow.Execution{
				Result: []byte(`{"investigations":1}`),
				Next: func(ctx context.Context, tx pgx.Tx) error {
					return scanflow.ExpandPlan(ctx, tx, lease.Run, []scanflow.Item{{Key: "I1", Payload: []byte(`{}`)}})
				},
			}, nil
		case "investigate":
			return scanflow.Execution{
				Result: []byte(`{"candidates":2}`),
				Next: func(ctx context.Context, tx pgx.Tx) error {
					return scanflow.ExpandInvestigate(ctx, tx, lease.Run, lease.WorkKey, [][]byte{
						[]byte(`{"path":"a.go"}`),
						[]byte(`{"path":"b.go"}`),
					})
				},
			}, nil
		case "verify":
			return scanflow.Execution{
				Result: lease.Payload,
				Next: func(ctx context.Context, tx pgx.Tx) error {
					return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
				},
			}, nil
		case "finalize":
			report, _ := json.Marshal(map[string]any{"kind": "fault-s11", "verified": 2})
			return scanflow.Execution{
				Result: report,
				Next: func(ctx context.Context, tx pgx.Tx) error {
					_, err := store.FinishRunReportTx(ctx, tx, lease.Run.RunID, "completed", report, nil)
					return err
				},
			}, nil
		default:
			return scanflow.Execution{Failure: errors.New("unexpected kind: " + lease.Kind)}, nil
		}
	}

	workerErrs := make(chan error, 2)
	for _, owner := range []string{"worker-1", "worker-2"} {
		go func(id string) {
			workerErrs <- scanflow.RunWorker(runCtx, f.pool, opt, id, execute)
		}(owner)
	}

	var outboxRecoveredAt time.Time
	var completedAt time.Time
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if outboxRecoveredAt.IsZero() {
			var dispatched bool
			if err := f.pool.QueryRow(ctx,
				`SELECT dispatched_at IS NOT NULL FROM outbox_events WHERE seq = $1`,
				eventsBeforeKill[0].seq).Scan(&dispatched); err == nil && dispatched {
				outboxRecoveredAt = time.Now()
			}
		}
		var status string
		if err := f.pool.QueryRow(ctx,
			`SELECT status FROM review_runs WHERE id = $1::uuid`, run.RunID).Scan(&status); err == nil {
			if status == "completed" {
				completedAt = time.Now()
				break
			}
			if status == "failed" {
				t.Fatalf("运行意外进入 failed 状态")
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	cancelRun()
	for range 2 {
		if err := <-workerErrs; err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("worker exit error: %v", err)
		}
	}
	if completedAt.IsZero() {
		t.Fatal("超时等待 Reconciler 补发并完成运行")
	}

	// 5. 恢复后全部硬断言：有效报告 = 1、终态事件唯一、重复生效结果 = 0。
	var totalWork, succeededWork, maxAttempt int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE status = 'succeeded'), COALESCE(max(attempt), 0)
		 FROM work_items WHERE run_id = $1::uuid`, run.RunID).Scan(&totalWork, &succeededWork, &maxAttempt); err != nil {
		t.Fatal(err)
	}
	if totalWork != 5 || succeededWork != 5 || maxAttempt != 1 {
		t.Fatalf("期望 5/5 succeeded 且 attempt=1，实际 total=%d succeeded=%d max_attempt=%d", totalWork, succeededWork, maxAttempt)
	}

	var effectCount, distinctWorkEffects int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*), count(DISTINCT work_id) FROM work_effects WHERE run_id = $1::uuid`,
		run.RunID).Scan(&effectCount, &distinctWorkEffects); err != nil {
		t.Fatal(err)
	}
	if effectCount != 5 || distinctWorkEffects != 5 {
		t.Fatalf("重复生效结果应为 0（期望 5/5 唯一生效），实际 count=%d distinct=%d", effectCount, distinctWorkEffects)
	}

	var undispatchedOutbox int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*) FROM outbox_events WHERE run_id = $1::uuid AND dispatched_at IS NULL`,
		run.RunID).Scan(&undispatchedOutbox); err != nil {
		t.Fatal(err)
	}
	if undispatchedOutbox != 0 {
		t.Fatalf("恢复后不应残留未派发 outbox 事件，实际 %d", undispatchedOutbox)
	}

	var finishedTotal int
	var finishedStatus string
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*), COALESCE(min(payload->>'status'), '')
		 FROM scan_events WHERE scan_id = $1::uuid AND type = 'run.finished' AND payload->>'run_id' = $2`,
		run.ScanID, run.RunID).Scan(&finishedTotal, &finishedStatus); err != nil {
		t.Fatal(err)
	}
	if finishedTotal != 1 || finishedStatus != "completed" {
		t.Fatalf("期望唯一 run.finished(completed)，实际 total=%d status=%q", finishedTotal, finishedStatus)
	}

	var conflicts, reclaims int64
	if err := f.pool.QueryRow(ctx,
		`SELECT COALESCE(sum(total) FILTER (WHERE name = 'effect_conflicts'), 0),
		        COALESCE(sum(total) FILTER (WHERE name = 'lease_reclaims'), 0)
		 FROM scanflow_work_counters`).Scan(&conflicts, &reclaims); err != nil {
		t.Fatal(err)
	}
	if conflicts != 0 || reclaims != 0 {
		t.Fatalf("期望 conflicts=0 reclaims=0，实际 conflicts=%d reclaims=%d", conflicts, reclaims)
	}

	t.Logf("S11 recovery: outbox_dispatched=%s run_completed=%s",
		outboxRecoveredAt.Sub(recoverStart).Round(time.Millisecond),
		completedAt.Sub(recoverStart).Round(time.Millisecond))
}
