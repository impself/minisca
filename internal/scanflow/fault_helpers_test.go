package scanflow_test

import (
	"context"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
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

const s12CommittedSignal = "S12_COMMITTED_BEFORE_ACK"

// advanceToFinalize 用真实的领取与提交把运行推进到只剩 finalize 待派发消费，
// 返回运行与 finalize 工作项编号。
func advanceToFinalize(t *testing.T, f fixture) (scanflow.Run, string) {
	t.Helper()
	ctx := t.Context()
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
	return run, finalizeWorkID
}

// assertRunFinishedOnce 断言运行恰好有一条状态为 completed 的 run.finished 终态事件。
// 各故障试验的失败文案是各自的原话，作为参数传入。
func assertRunFinishedOnce(t *testing.T, f fixture, run scanflow.Run, failMsg string) {
	t.Helper()
	var finishedTotal int
	var finishedStatus string
	if err := f.pool.QueryRow(t.Context(),
		`SELECT count(*), COALESCE(min(payload->>'status'), '')
		 FROM scan_events WHERE scan_id = $1::uuid AND type = 'run.finished' AND payload->>'run_id' = $2`,
		run.ScanID, run.RunID).Scan(&finishedTotal, &finishedStatus); err != nil {
		t.Fatal(err)
	}
	if finishedTotal != 1 || finishedStatus != "completed" {
		t.Fatalf(failMsg, finishedTotal, finishedStatus)
	}
}

// assertWorkCountersZero 断言生效冲突与租约回收计数器都为零。
func assertWorkCountersZero(t *testing.T, f fixture) {
	t.Helper()
	var conflicts, reclaims int64
	if err := f.pool.QueryRow(t.Context(),
		`SELECT COALESCE(sum(total) FILTER (WHERE name = 'effect_conflicts'), 0),
		        COALESCE(sum(total) FILTER (WHERE name = 'lease_reclaims'), 0)
		 FROM scanflow_work_counters`).Scan(&conflicts, &reclaims); err != nil {
		t.Fatal(err)
	}
	if conflicts != 0 || reclaims != 0 {
		t.Fatalf("期望 conflicts=0 reclaims=0，实际 conflicts=%d reclaims=%d", conflicts, reclaims)
	}
}
