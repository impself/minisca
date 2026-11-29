package scanflow_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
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

const s12CommittedSignal = "S12_COMMITTED_BEFORE_ACK"

// TestFaultS12WorkerASubprocess 供 TestFaultS12CrashAfterCommitBeforeAck 以独立 OS 进程运行。
// 在测试 Handler 中调用生产 Worker.ProcessTask 完成 Claim/execute/CommitEffect，
// 成功后在 Handler 返回给 Asynq（发送 Done ACK）之前通知父进程并阻塞，等待父进程强杀。
func TestFaultS12WorkerASubprocess(t *testing.T) {
	if os.Getenv("MINISCA_S12_HELPER") != "1" {
		t.Skip("仅由 TestFaultS12CrashAfterCommitBeforeAck 作为子进程触发")
	}
	dsn := os.Getenv("MINISCA_S12_DSN")
	redisAddr := os.Getenv("MINISCA_S12_REDIS")
	redisDB, err := strconv.Atoi(os.Getenv("MINISCA_S12_REDIS_DB"))
	if err != nil {
		t.Fatalf("parse MINISCA_S12_REDIS_DB: %v", err)
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect pg: %v", err)
	}
	defer pool.Close()

	execute := func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
		if lease.Kind != "finalize" {
			return scanflow.Execution{Failure: errors.New("unexpected stage: " + lease.Kind)}, nil
		}
		report, _ := json.Marshal(map[string]any{"kind": "fault-s12", "owner": "worker-a"})
		return scanflow.Execution{
			Result: report,
			Next: func(ctx context.Context, tx pgx.Tx) error {
				_, err := store.FinishRunReportTx(ctx, tx, lease.Run.RunID, "completed", report, nil)
				return err
			},
		}, nil
	}
	w := scanflow.NewWorker(scanflow.New(pool), "worker-a", execute)
	opt := asynq.RedisClientOpt{Addr: redisAddr, DB: redisDB}
	server := asynq.NewServer(opt, asynq.Config{
		Concurrency: 1,
		Queues:      map[string]int{scanflow.TopicWorkReady: 1},
	})
	if err := server.Start(asynq.HandlerFunc(func(hctx context.Context, task *asynq.Task) error {
		if err := w.ProcessTask(hctx, task); err != nil {
			return err
		}
		// 生产 ProcessTask 已完成数据库提交；阻止 Handler 返回使 Asynq 尚未发送 Done(ACK)。
		fmt.Println(s12CommittedSignal)
		<-hctx.Done()
		return hctx.Err()
	})); err != nil {
		t.Fatalf("start worker-a asynq server: %v", err)
	}
	defer server.Shutdown()
	<-ctx.Done()
}

// TestFaultS12CrashAfterCommitBeforeAck 验证 V3-S12（故障试验 B：提交后确认前崩溃）：
// Worker A 执行生产 ProcessTask 完成 finalize 提交（工作项 succeeded、终态报告与唯一 run.finished 落库），
// 在 Handler 返回给 Asynq（发送 Done ACK）之前被强杀；同一消息留在 active 并经 Asynq recoverer 移入 retry 后重投给 Worker B，
// Worker B 的 Claim 返回 ErrNotClaimable 并正常确认消息，不再次执行工作项，报告与终态事件仍各 1 份。
func TestFaultS12CrashAfterCommitBeforeAck(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	ctx := t.Context()

	// 1. 先推进 DAG 至 finalize 进入 ready（仅剩 finalize 待派发消费）。
	run := f.startRun(t)
	planWorkID := f.outbox(t, run)[0].workID
	planLease, err := f.svc.Claim(ctx, planWorkID, run.Generation, "setup", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, planLease, "work:"+planWorkID, []byte(`{"investigations":1}`),
		func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandPlan(ctx, tx, run, []scanflow.Item{{Key: "I1", Payload: []byte(`{}`)}})
		}); err != nil {
		t.Fatal(err)
	}
	var invWorkID, finalizeWorkID string
	if err := f.pool.QueryRow(ctx,
		`SELECT id::text FROM work_items WHERE run_id = $1::uuid AND kind = 'investigate'`, run.RunID).Scan(&invWorkID); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx,
		`SELECT id::text FROM work_items WHERE run_id = $1::uuid AND kind = 'finalize'`, run.RunID).Scan(&finalizeWorkID); err != nil {
		t.Fatal(err)
	}
	invLease, err := f.svc.Claim(ctx, invWorkID, run.Generation, "setup", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, invLease, "work:"+invWorkID, []byte(`{"candidates":0}`),
		func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ReleaseFinalize(ctx, tx, run)
		}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx,
		`UPDATE outbox_events SET dispatched_at = now() WHERE run_id = $1::uuid AND work_id <> $2::uuid`,
		run.RunID, finalizeWorkID); err != nil {
		t.Fatal(err)
	}
	d := scanflow.NewDispatcher(f.pool, opt)
	t.Cleanup(func() { _ = d.Close() })
	if n, err := d.DispatchOnce(ctx); err != nil || n != 1 {
		t.Fatalf("派发 finalize outbox 失败: n=%d err=%v", n, err)
	}

	// 2. 启动独立 OS 子进程 Worker A，等待其在 ProcessTask 成功后、Handler 返回前发出信号。
	subDSN := os.Getenv("MINISCA_TEST_PG_DSN") + " search_path=" + f.app
	cmd := exec.Command(os.Args[0], "-test.run=^TestFaultS12WorkerASubprocess$")
	cmd.Env = append(os.Environ(),
		"MINISCA_S12_HELPER=1",
		"MINISCA_S12_DSN="+subDSN,
		"MINISCA_S12_REDIS="+opt.Addr,
		"MINISCA_S12_REDIS_DB="+strconv.Itoa(opt.DB),
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start worker-a subprocess: %v", err)
	}
	killWorkerA := killAndWaitSubprocess(cmd)
	t.Cleanup(func() { _ = killWorkerA() })

	committedCh := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			if strings.TrimSpace(sc.Text()) == s12CommittedSignal {
				close(committedCh)
				return
			}
		}
	}()

	select {
	case <-committedCh:
	case <-time.After(15 * time.Second):
		t.Fatal("timeout waiting for worker-a to commit finalize before Handler returns")
	}

	// 3. 强杀前核对：PostgreSQL 已提交 succeeded + 报告 + 唯一 run.finished，同时真实 Redis active 仍持有未 ACK 消息。
	var status, ownerID string
	var attempt int
	if err := f.pool.QueryRow(ctx,
		`SELECT status, owner_id, attempt FROM work_items WHERE id = $1::uuid`,
		finalizeWorkID).Scan(&status, &ownerID, &attempt); err != nil {
		t.Fatal(err)
	}
	if status != "succeeded" || ownerID != "worker-a" || attempt != 1 {
		t.Fatalf("强杀前 finalize 应已由 worker-a 提交成功，实际 status=%s owner=%s attempt=%d", status, ownerID, attempt)
	}
	inspector := asynq.NewInspector(opt)
	t.Cleanup(func() { _ = inspector.Close() })
	activeTasks, err := inspector.ListActiveTasks(scanflow.TopicWorkReady)
	if err != nil {
		t.Fatal(err)
	}
	if len(activeTasks) != 1 {
		t.Fatalf("强杀前真实 Redis active 中应有 1 条未 ACK 消息，实际 %d", len(activeTasks))
	}
	originalTaskID := activeTasks[0].ID
	var originalMsg scanflow.Message
	if err := json.Unmarshal(activeTasks[0].Payload, &originalMsg); err != nil || originalMsg.WorkID != finalizeWorkID {
		t.Fatalf("active 消息不匹配 finalize(%s): %s (%v)", finalizeWorkID, activeTasks[0].Payload, err)
	}

	// 4. 强杀 Worker A 独立进程（Handler 尚未返回，Asynq 尚未 ACK）。
	if killErr := killWorkerA(); killErr == nil {
		t.Fatal("预期被强杀的 Worker A 返回非零退出状态")
	}

	// 5. 推进该未 ACK 消息的 Redis lease 过期时间（仅加速单元测试，触发生产 Asynq recoverer 真实回收至 retry）。
	rdb := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	t.Cleanup(func() { _ = rdb.Close() })
	leaseKey := "asynq:{" + scanflow.TopicWorkReady + "}:lease"
	if err := rdb.ZAdd(ctx, leaseKey, redis.Z{
		Score:  float64(time.Now().Add(-65 * time.Second).Unix()),
		Member: originalTaskID,
	}).Err(); err != nil {
		t.Fatalf("expire asynq lease score for fast test: %v", err)
	}

	// 6. 启动 Worker B（带业务执行计数器，断言工作项绝不会再次执行）。
	var workerBExecCalls atomic.Int32
	workerBCtx, cancelWorkerB := context.WithCancel(ctx)
	defer cancelWorkerB()
	workerBDone := make(chan error, 1)
	go func() {
		workerBDone <- scanflow.RunWorker(workerBCtx, f.pool, opt, "worker-b",
			func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				workerBExecCalls.Add(1)
				return scanflow.Execution{Failure: errors.New("already committed work must not execute again")}, nil
			})
	}()

	// 观察同一条 originalTaskID 由 Asynq recoverer 移入 retry（Retried>=1, lease expired），
	// 通过 Inspector.RunTask 重投并等待 Worker B 消费确认（GetTaskInfo 返回 ErrTaskNotFound）。
	recoverStart := time.Now()
	sawRetry := false
	requeued := false
	confirmed := false
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if !sawRetry {
			info, err := inspector.GetTaskInfo(scanflow.TopicWorkReady, originalTaskID)
			if err == nil && info.State == asynq.TaskStateRetry && info.Retried >= 1 && strings.Contains(info.LastErr, "lease expired") {
				var retryMsg scanflow.Message
				if uerr := json.Unmarshal(info.Payload, &retryMsg); uerr != nil || retryMsg.WorkID != finalizeWorkID {
					t.Fatalf("retry 消息不匹配 finalize(%s): %s (%v)", finalizeWorkID, info.Payload, uerr)
				}
				sawRetry = true
				if err := inspector.RunTask(scanflow.TopicWorkReady, originalTaskID); err != nil {
					t.Fatalf("RunTask redeliver %s: %v", originalTaskID, err)
				}
				requeued = true
			}
		} else {
			_, err := inspector.GetTaskInfo(scanflow.TopicWorkReady, originalTaskID)
			qinfo, qerr := inspector.GetQueueInfo(scanflow.TopicWorkReady)
			if errors.Is(err, asynq.ErrTaskNotFound) && qerr == nil &&
				qinfo.Active == 0 && qinfo.Pending == 0 && qinfo.Retry == 0 && qinfo.Archived == 0 {
				confirmed = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancelWorkerB()
	if err := <-workerBDone; err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("worker-b exit error: %v", err)
	}
	if !sawRetry || !requeued || !confirmed {
		t.Fatalf("同一消息重投与确认未完成: sawRetry=%v requeued=%v confirmed=%v", sawRetry, requeued, confirmed)
	}

	// 7. 最终硬断言：工作项未再次执行、报告与终态事件仍各 1 份、重复生效结果 = 0。
	if got := workerBExecCalls.Load(); got != 0 {
		t.Fatalf("Worker B 不应再次执行已提交工作项，实际执行次数 %d", got)
	}
	var afterStatus, afterOwner string
	var afterAttempt, afterFencing int
	if err := f.pool.QueryRow(ctx,
		`SELECT status, owner_id, attempt, fencing_token FROM work_items WHERE id = $1::uuid`,
		finalizeWorkID).Scan(&afterStatus, &afterOwner, &afterAttempt, &afterFencing); err != nil {
		t.Fatal(err)
	}
	if afterStatus != "succeeded" || afterOwner != "worker-a" || afterAttempt != 1 || afterFencing != 1 {
		t.Fatalf("重投后工作项状态不应改变，实际 status=%s owner=%s attempt=%d fencing=%d",
			afterStatus, afterOwner, afterAttempt, afterFencing)
	}

	var effectCount, distinctEffects int
	if err := f.pool.QueryRow(ctx,
		`SELECT count(*), count(DISTINCT work_id) FROM work_effects WHERE run_id = $1::uuid`,
		run.RunID).Scan(&effectCount, &distinctEffects); err != nil {
		t.Fatal(err)
	}
	if effectCount != 3 || distinctEffects != 3 {
		t.Fatalf("重复生效结果应为 0（期望 3/3），实际 count=%d distinct=%d", effectCount, distinctEffects)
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
		t.Fatalf("终态事件应唯一且 completed，实际 total=%d status=%q", finishedTotal, finishedStatus)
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

	t.Logf("S12 redelivery confirmed: task_id=%s recovery=%s worker_b_exec=0",
		originalTaskID, time.Since(recoverStart).Round(time.Millisecond))
}
