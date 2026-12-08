package scanflow_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestClaimNextTerminatesExhaustedZombieRun 回归测试：纯 PostgreSQL 模式下，
// 当工作项到达最后一次尝试（attempt == max_attempts）且租约过期时，ClaimNext 必须
// 能发现并通过 endRunForExhaustedWork 将运行终结为 failed，避免 Run 永久僵尸卡死。
func TestClaimNextTerminatesExhaustedZombieRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)

	// 模拟最后一次尝试已领取但 Worker 崩溃导致租约过期。
	if _, err := f.pool.Exec(ctx,
		`UPDATE work_items
		 SET status = 'running', attempt = max_attempts, fencing_token = max_attempts,
		     owner_id = 'dead-worker', lease_until = now() - interval '5 seconds'
		 WHERE run_id = $1::uuid AND work_key = 'plan'`, run.RunID); err != nil {
		t.Fatal(err)
	}

	lease, ok, err := f.svc.ClaimNext(ctx, "live-worker", time.Minute, run.RunID)
	if err != nil {
		t.Fatalf("ClaimNext unexpected error: %v", err)
	}
	if ok || lease.WorkID != "" {
		t.Fatalf("exhausted work item must not be claimed: ok=%v lease=%+v", ok, lease)
	}

	var runStatus, workStatus string
	if err := f.pool.QueryRow(ctx, `SELECT status FROM review_runs WHERE id = $1::uuid`, run.RunID).Scan(&runStatus); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT status FROM work_items WHERE run_id = $1::uuid AND work_key = 'plan'`, run.RunID).Scan(&workStatus); err != nil {
		t.Fatal(err)
	}
	if runStatus != "failed" || workStatus != "failed" {
		t.Fatalf("zombie run must be terminated: runStatus=%q workStatus=%q", runStatus, workStatus)
	}
}

// TestClaimNextTerminatesZombieAndClaimsHealthyRun 回归测试：队列头存在租约过期且尝试耗尽的僵尸 Run 时，
// ClaimNext 应先终结僵尸 Run，并在同一次调用中继续领取后续正常 Run 的 ready 工作项，不得饿死正常任务。
func TestClaimNextTerminatesZombieAndClaimsHealthyRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	zombieRun := f.startRun(t)
	healthyRun := f.startRun(t)

	if _, err := f.pool.Exec(ctx,
		`UPDATE work_items
		 SET status = 'running', attempt = max_attempts, fencing_token = max_attempts,
		     owner_id = 'dead-worker', lease_until = now() - interval '5 seconds'
		 WHERE run_id = $1::uuid AND work_key = 'plan'`, zombieRun.RunID); err != nil {
		t.Fatal(err)
	}

	lease, ok, err := f.svc.ClaimNext(ctx, "live-worker", time.Minute, "")
	if err != nil {
		t.Fatalf("ClaimNext unexpected error: %v", err)
	}
	if !ok || lease.Run.RunID != healthyRun.RunID {
		t.Fatalf("expected ClaimNext to terminate zombie run and claim healthy run %s, got ok=%v lease=%+v", healthyRun.RunID, ok, lease)
	}

	var zombieStatus string
	if err := f.pool.QueryRow(ctx, `SELECT status FROM review_runs WHERE id = $1::uuid`, zombieRun.RunID).Scan(&zombieStatus); err != nil {
		t.Fatal(err)
	}
	if zombieStatus != "failed" {
		t.Fatalf("expected zombie run failed, got %q", zombieStatus)
	}
}

// TestLocalPoolNotifyWakeLatencyAndRace 验证单连接 PG LISTEN/NOTIFY 唤醒延迟远低于 5s 兜底周期，
// 且多 Worker 并发领取（FOR UPDATE SKIP LOCKED）在 -race 下无竞态、可干净退出。
func TestLocalPoolNotifyWakeLatencyAndRace(t *testing.T) {
	f := newFlow(t)
	poolCtx, cancelPool := context.WithCancel(t.Context())
	defer cancelPool()

	var executed atomic.Int32
	doneCh := make(chan time.Time, 1)
	poolErr := make(chan error, 1)

	// 使用 5s 兜底轮询启动本地池：若 NOTIFY 未生效，领取延迟将接近 5s；生效则应在毫秒级唤醒。
	go func() {
		poolErr <- scanflow.RunLocalPool(poolCtx, f.pool, "wake-test", 4, 5*time.Second,
			func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				if executed.Add(1) == 1 {
					select {
					case doneCh <- time.Now():
					default:
					}
				}
				return scanflow.Execution{Result: []byte(`{"ok":true}`)}, nil
			})
	}()

	// 等待 LISTEN 连接建立并进入空闲等待态。
	time.Sleep(150 * time.Millisecond)

	enqueuedAt := time.Now()
	_ = f.startRun(t)

	select {
	case wokeAt := <-doneCh:
		latency := wokeAt.Sub(enqueuedAt)
		t.Logf("PG LISTEN/NOTIFY wake-to-execute latency: %v", latency)
		if latency > time.Second {
			t.Fatalf("expected LISTEN/NOTIFY wake well below 5s fallback, got %v", latency)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for LISTEN/NOTIFY wake in local pool")
	}

	cancelPool()
	select {
	case err := <-poolErr:
		if err != nil {
			t.Fatalf("RunLocalPool returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunLocalPool did not exit cleanly after cancel")
	}
}

// listenWorkChannel 使用独立数据库连接订阅 WorkNotifyChannel，不占用也不污染测试连接池。
func listenWorkChannel(t *testing.T, f fixture) *pgx.Conn {
	t.Helper()
	cfg := f.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = f.app + "_observer"
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	if _, err := conn.Exec(t.Context(), "LISTEN "+scanflow.WorkNotifyChannel); err != nil {
		t.Fatal(err)
	}
	return conn
}

func waitWorkNotify(t *testing.T, conn *pgx.Conn, wantRunID string, timeout time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	for {
		msg, err := conn.WaitForNotification(ctx)
		if err != nil {
			t.Fatalf("expected pg_notify on %s for run %s: %v", scanflow.WorkNotifyChannel, wantRunID, err)
		}
		if msg != nil && msg.Payload == wantRunID {
			return
		}
	}
}

func assertNoWorkNotify(t *testing.T, conn *pgx.Conn, forbiddenRunID string, wait time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	for {
		msg, err := conn.WaitForNotification(ctx)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return
			}
			t.Fatalf("unexpected error waiting for absence of pg_notify: %v", err)
		}
		if msg != nil && msg.Payload == forbiddenRunID {
			t.Fatalf("unexpected pg_notify on %s for run %s", scanflow.WorkNotifyChannel, forbiddenRunID)
		}
	}
}

// waitForWorkListener 等待本测试连接池内的 workNotifier 已完成 LISTEN 建连并进入空闲等待。
func waitForWorkListener(t *testing.T, f fixture) {
	t.Helper()
	waitUntil(t, "workNotifier LISTEN 就绪", func() bool {
		var n int
		err := f.pool.QueryRow(t.Context(),
			`SELECT count(*) FROM pg_stat_activity
			 WHERE application_name = $1 AND state = 'idle' AND query = $2`,
			f.app, "LISTEN "+scanflow.WorkNotifyChannel).Scan(&n)
		return err == nil && n >= 1
	})
}

// TestRunSingleRunLocalFastExitOnFinalizeAndFailRun 回归测试：验证 CommitEffect 提交 finalize
// （即使自定义 Next 未调用 store.FinishRunReportTx）以及 Fail/endRunForExhaustedWork 走 failRun
// 终结 Run 时，均会通过 WorkNotifyChannel 发送 pg_notify，使 RunSingleRunLocal 毫秒级退出，
// 不必等待 5s 兜底轮询。
func TestRunSingleRunLocalFastExitOnFinalizeAndFailRun(t *testing.T) {
	t.Run("finalize_custom_next", func(t *testing.T) {
		f := newFlow(t)
		run := f.startRun(t)
		observer := listenWorkChannel(t, f)

		var finalizeAt atomic.Int64
		status, err := scanflow.RunSingleRunLocal(t.Context(), f.pool, "fast-finalize", run.RunID, 2,
			func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				switch lease.Kind {
				case "plan":
					return scanflow.Execution{
						Result: []byte(`{"ok":true}`),
						Next: func(ctx context.Context, tx pgx.Tx) error {
							return scanflow.ExpandPlan(ctx, tx, lease.Run, []scanflow.Item{
								{Key: "I1", Payload: []byte(`{"work_id":"I1"}`)},
							})
						},
					}, nil
				case "investigate":
					return scanflow.Execution{
						Result: []byte(`{"done":true}`),
						Next: func(ctx context.Context, tx pgx.Tx) error {
							return scanflow.ExpandInvestigate(ctx, tx, lease.Run, lease.WorkKey, nil)
						},
					}, nil
				case "finalize":
					waitForWorkListener(t, f)
					// 排空建连及前置阶段的通知，确保后续收到的 NOTIFY 严格来自 finalize 提交。
					drainNotifications(observer)
					return scanflow.Execution{
						Result: []byte(`{"done":true}`),
						Next: func(ctx context.Context, tx pgx.Tx) error {
							finalizeAt.Store(time.Now().UnixNano())
							_, err := tx.Exec(ctx, `UPDATE review_runs SET status = 'completed', finished_at = now() WHERE id = $1::uuid`, lease.Run.RunID)
							return err
						},
					}, nil
				default:
					return scanflow.Execution{Failure: errors.New("unexpected work kind")}, nil
				}
			})
		if err != nil {
			t.Fatalf("RunSingleRunLocal failed: %v", err)
		}
		if status != "completed" {
			t.Fatalf("want completed, got %q", status)
		}
		latency := time.Since(time.Unix(0, finalizeAt.Load()))
		t.Logf("RunSingleRunLocal exit latency after custom finalize commit: %v", latency)
		if latency > 1500*time.Millisecond {
			t.Fatalf("expected fast NOTIFY exit after finalize (<1.5s), got %v", latency)
		}
		waitWorkNotify(t, observer, run.RunID, time.Second)
	})

	t.Run("fail_run_exhausted", func(t *testing.T) {
		f := newFlow(t)
		run := f.startRun(t)
		planID := f.load(t, run).items["plan"].id
		f.setOnlyAttempt(t, planID)
		observer := listenWorkChannel(t, f)

		var failedAt atomic.Int64
		status, err := scanflow.RunSingleRunLocal(t.Context(), f.pool, "fast-fail", run.RunID, 2,
			func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				waitForWorkListener(t, f)
				drainNotifications(observer)
				failedAt.Store(time.Now().UnixNano())
				return scanflow.Execution{Failure: errors.New("fatal stage failure")}, nil
			})
		if err != nil {
			t.Fatalf("RunSingleRunLocal failed: %v", err)
		}
		if status != "failed" {
			t.Fatalf("want failed, got %q", status)
		}
		latency := time.Since(time.Unix(0, failedAt.Load()))
		t.Logf("RunSingleRunLocal exit latency after failRun: %v", latency)
		if latency > 1500*time.Millisecond {
			t.Fatalf("expected fast NOTIFY exit after failRun (<1.5s), got %v", latency)
		}
		waitWorkNotify(t, observer, run.RunID, time.Second)
	})

	t.Run("fail_run_expired_exhausted_notify", func(t *testing.T) {
		f := newFlow(t)
		ctx := t.Context()
		run := f.startRun(t)

		if _, err := f.pool.Exec(ctx,
			`UPDATE work_items
			 SET status = 'running', attempt = max_attempts, fencing_token = max_attempts,
			     owner_id = 'dead-worker', lease_until = now() - interval '5 seconds'
			 WHERE run_id = $1::uuid AND work_key = 'plan'`, run.RunID); err != nil {
			t.Fatal(err)
		}

		observer := listenWorkChannel(t, f)
		if _, ok, err := f.svc.ClaimNext(ctx, "live-worker", time.Minute, run.RunID); err != nil || ok {
			t.Fatalf("expected exhausted work to end run without claim: ok=%v err=%v", ok, err)
		}
		waitWorkNotify(t, observer, run.RunID, 2*time.Second)
	})
}

func drainNotifications(conn *pgx.Conn) {
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_, err := conn.WaitForNotification(ctx)
		cancel()
		if err != nil {
			return
		}
	}
}

// TestCommitEffectFinalizeNotifySemantics 验证 CommitEffect(finalize) 的通知事务语义：
// next 返回错误触发回滚时不投递 NOTIFY；首次提交成功时投递一次 NOTIFY；幂等重放不重复投递 NOTIFY。
func TestCommitEffectFinalizeNotifySemantics(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)
	f.finishPlan(t, run, 1)

	invID := f.load(t, run).items["inv-1"].id
	invLease, err := f.svc.Claim(ctx, invID, 1, "worker-inv", longLease)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, invLease, "inv-1:done", []byte(`{}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, run, "inv-1", nil)
	}); err != nil {
		t.Fatal(err)
	}

	finalID := f.load(t, run).items["finalize"].id
	finalLease, err := f.svc.Claim(ctx, finalID, 1, "worker-final", longLease)
	if err != nil {
		t.Fatal(err)
	}

	observer := listenWorkChannel(t, f)
	drainNotifications(observer)

	// 1. next 返回错误触发事务回滚：不得投递 pg_notify，且 finalize 保持 running。
	rollbackErr := errors.New("custom finalize callback failed")
	if _, _, err := f.svc.CommitEffect(ctx, finalLease, "finalize:1", []byte(`{"done":true}`), func(ctx context.Context, tx pgx.Tx) error {
		return rollbackErr
	}); !errors.Is(err, rollbackErr) {
		t.Fatalf("want rollbackErr, got %v", err)
	}
	assertNoWorkNotify(t, observer, run.RunID, 150*time.Millisecond)
	if got := f.itemStatus(t, finalID); got != "running" {
		t.Fatalf("rolled back finalize should remain running, got %q", got)
	}

	// 2. 首次成功提交：必须投递一次 payload == run.RunID 的 pg_notify。
	result := []byte(`{"done":true}`)
	saved, replayed, err := f.svc.CommitEffect(ctx, finalLease, "finalize:1", result, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE review_runs SET status = 'completed', finished_at = now() WHERE id = $1::uuid`, run.RunID)
		return err
	})
	if err != nil || replayed || !sameJSON(string(saved), string(result)) {
		t.Fatalf("first finalize commit mismatch: saved=%s replayed=%v err=%v", saved, replayed, err)
	}
	waitWorkNotify(t, observer, run.RunID, 2*time.Second)

	// 3. 幂等重放：返回 replayed=true 且不得再次投递 pg_notify。
	saved, replayed, err = f.svc.CommitEffect(ctx, finalLease, "finalize:1", result, func(ctx context.Context, tx pgx.Tx) error {
		t.Error("replayed finalize commit must not invoke next")
		return nil
	})
	if err != nil || !replayed || !sameJSON(string(saved), string(result)) {
		t.Fatalf("replayed finalize commit mismatch: saved=%s replayed=%v err=%v", saved, replayed, err)
	}
	assertNoWorkNotify(t, observer, run.RunID, 150*time.Millisecond)
}

// TestWorkNotifierUnlistensOnRelease 回归测试：验证 RunSingleRunLocal 退出关闭 workNotifier 后，
// 归还给 pgxpool 的连接不再残留 LISTEN minisca_scanflow_work，避免污染共享连接池。
func TestWorkNotifierUnlistensOnRelease(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)

	cfg := f.pool.Config().Copy()
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	planID := f.load(t, run).items["plan"].id
	f.setOnlyAttempt(t, planID)

	status, err := scanflow.RunSingleRunLocal(ctx, pool, "unlisten-check", run.RunID, 1,
		func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
			waitForWorkListener(t, f)
			return scanflow.Execution{Failure: errors.New("stop run")}, nil
		})
	if err != nil || status != "failed" {
		t.Fatalf("RunSingleRunLocal want failed, got status=%q err=%v", status, err)
	}

	// 同时借出池中全部已有连接，逐一检查 pg_listening_channels() 均为空。
	total := int(pool.Stat().TotalConns())
	if total == 0 {
		t.Fatal("expected pool to retain at least one connection")
	}
	conns := make([]*pgxpool.Conn, 0, total)
	defer func() {
		for _, c := range conns {
			c.Release()
		}
	}()
	for range total {
		c, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		rows, err := c.Query(ctx, `SELECT pg_listening_channels()`)
		if err != nil {
			t.Fatal(err)
		}
		var channels []string
		for rows.Next() {
			var ch string
			if err := rows.Scan(&ch); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			channels = append(channels, ch)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(channels) > 0 {
			t.Fatalf("released pool connection still listening on channels: %v", channels)
		}
	}
}

// TestLocalPoolListenerLeavesSingleConnectionUsable 回归测试：LISTEN 监听不得占用业务连接池，
// 否则 pool_max_conns=1 时监听就绪后普通查询与任务领取都拿不到连接。
func TestLocalPoolListenerLeavesSingleConnectionUsable(t *testing.T) {
	f := newFlow(t)
	run := f.startRun(t)

	cfg := f.pool.Config()
	cfg.MaxConns, cfg.MinConns = 1, 1
	small, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(small.Close)

	poolCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.Cleanup(func() {
		stop()
		<-done
	})
	go func() {
		defer close(done)
		_, _ = scanflow.RunSingleRunLocal(poolCtx, small, "single-conn", run.RunID, 1,
			func(context.Context, scanflow.Lease) (scanflow.Execution, error) {
				return scanflow.Execution{}, nil
			})
	}()
	waitForWorkListener(t, f)

	queryCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var one int
	if err := small.QueryRow(queryCtx, "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("通知监听就绪后，普通查询无法获取连接：%v", err)
	}
}
