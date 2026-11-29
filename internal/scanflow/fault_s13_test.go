package scanflow_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
)

// TestFaultS13LeaseExpiredSplitBrain 验证 V3-S13（故障试验 C：租约过期脑裂冲突）：
// 挂起持旧 fencing_token=1 的 Worker A 直至租约过期，经 Reconciler 补发由 Worker B 取得新
// fencing_token=2；分别验证在 Worker B 执行中与已提交完成两个时点唤醒 Worker A 提交结果，
// 旧 fencing_token 提交均被数据库事务拒绝，仅 Worker B 的结果生效且终态报告唯一。
func TestFaultS13LeaseExpiredSplitBrain(t *testing.T) {
	t.Run("StaleTokenRejectedWhileNewOwnerRunning", func(t *testing.T) {
		f := newFlow(t)
		opt := redisOpt(t)
		ctx := t.Context()

		run := f.startRun(t)
		planWorkID := f.outbox(t, run)[0].workID
		d := scanflow.NewDispatcher(f.pool, opt)
		t.Cleanup(func() { _ = d.Close() })
		r := scanflow.NewReconciler(d)

		// 1. Worker A 领取工作项取得 fencing_token=1 后挂起直至租约过期。
		leaseA, err := f.svc.Claim(ctx, planWorkID, run.Generation, "worker-a", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if leaseA.FencingToken != 1 || leaseA.Attempt != 1 {
			t.Fatalf("期望 Worker A 取得 fencing_token=1 attempt=1，实际 %+v", leaseA)
		}
		// 原始 outbox 标记已派发，随后让租约过期，由生产 Reconciler 写入补偿事件并派发至真实 Redis。
		if _, err := d.DispatchOnce(ctx); err != nil {
			t.Fatal(err)
		}
		f.expireLease(t, planWorkID)
		reclaimedEvents, err := r.ReconcileOnce(ctx)
		if err != nil || reclaimedEvents != 1 {
			t.Fatalf("期望 Reconciler 为过期租约写入 1 条补偿事件，实际 %d err=%v", reclaimedEvents, err)
		}

		// 2. Worker B 消费补偿消息领取同一工作项，取得 fencing_token=2（仍处于执行中）。
		leaseB, err := f.svc.Claim(ctx, planWorkID, run.Generation, "worker-b", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if leaseB.FencingToken != 2 || leaseB.Attempt != 2 {
			t.Fatalf("期望 Worker B 取得 fencing_token=2 attempt=2，实际 %+v", leaseB)
		}

		// 3. 唤醒僵尸 Worker A：带旧 fencing_token=1 调用 Renew 与 CommitEffect，均应被数据库事务拒绝。
		if err := f.svc.Renew(ctx, leaseA, time.Minute); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
			t.Fatalf("旧 fencing_token 续租应返回 ErrStaleLeaseToken，实际 %v", err)
		}
		nextCalledByA := false
		_, _, err = f.svc.CommitEffect(ctx, leaseA, "work:"+planWorkID, []byte(`{"owner":"worker-a"}`),
			func(ctx context.Context, tx pgx.Tx) error {
				nextCalledByA = true
				return nil
			})
		if !errors.Is(err, scanflow.ErrStaleLeaseToken) {
			t.Fatalf("旧 fencing_token 提交应返回 ErrStaleLeaseToken，实际 %v", err)
		}
		if nextCalledByA {
			t.Fatal("被拒绝的旧 fencing_token 不应执行 next")
		}

		// 4. Worker B 带新 fencing_token=2 正常提交成功，且数据库中仅 Worker B 的结果生效。
		if _, replayed, err := f.svc.CommitEffect(ctx, leaseB, "work:"+planWorkID, []byte(`{"owner":"worker-b"}`),
			func(ctx context.Context, tx pgx.Tx) error {
				return scanflow.ExpandPlan(ctx, tx, run, []scanflow.Item{{Key: "I1", Payload: []byte(`{}`)}})
			}); err != nil || replayed {
			t.Fatalf("Worker B 提交失败: replayed=%v err=%v", replayed, err)
		}

		var effectFencing int64
		var savedResult []byte
		if err := f.pool.QueryRow(ctx,
			`SELECT fencing_token, response FROM work_effects WHERE work_id = $1::uuid`, planWorkID,
		).Scan(&effectFencing, &savedResult); err != nil {
			t.Fatal(err)
		}
		var savedDoc struct {
			Owner string `json:"owner"`
		}
		if err := json.Unmarshal(savedResult, &savedDoc); err != nil || effectFencing != 2 || savedDoc.Owner != "worker-b" {
			t.Fatalf("应仅保存 Worker B(fencing=2) 结果，实际 fencing=%d body=%s err=%v", effectFencing, savedResult, err)
		}
	})

	t.Run("StaleTokenRejectedAfterNewOwnerCommitted", func(t *testing.T) {
		f := newFlow(t)
		opt := redisOpt(t)
		ctx := t.Context()

		// 1. 准备到 finalize 就绪，模拟 Worker A 领取 finalize(fencing=1) 后挂起直至租约过期。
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
		d := scanflow.NewDispatcher(f.pool, opt)
		t.Cleanup(func() { _ = d.Close() })
		if _, err := d.DispatchOnce(ctx); err != nil {
			t.Fatal(err)
		}

		leaseA, err := f.svc.Claim(ctx, finalizeWorkID, run.Generation, "worker-a", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		f.expireLease(t, finalizeWorkID)
		r := scanflow.NewReconciler(d)
		if n, err := r.ReconcileOnce(ctx); err != nil || n != 1 {
			t.Fatalf("期望 Reconciler 为过期 finalize 写入 1 条补偿事件，实际 n=%d err=%v", n, err)
		}

		// 2. Worker B 取得新 fencing_token=2 并先提交终态报告与唯一 run.finished。
		leaseB, err := f.svc.Claim(ctx, finalizeWorkID, run.Generation, "worker-b", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if leaseB.FencingToken != 2 || leaseB.Attempt != 2 {
			t.Fatalf("期望 Worker B 取得 fencing_token=2 attempt=2，实际 %+v", leaseB)
		}
		reportB, _ := json.Marshal(map[string]any{"kind": "fault-s13", "owner": "worker-b"})
		if _, replayed, err := f.svc.CommitEffect(ctx, leaseB, "work:"+finalizeWorkID, reportB,
			func(ctx context.Context, tx pgx.Tx) error {
				_, err := store.FinishRunReportTx(ctx, tx, run.RunID, "completed", reportB, nil)
				return err
			}); err != nil || replayed {
			t.Fatalf("Worker B 提交 finalize 失败: replayed=%v err=%v", replayed, err)
		}

		// 3. 唤醒僵尸 Worker A：带着旧 fencing_token=1 提交自己的结果，被数据库事务拒绝（ErrEffectConflict）。
		reportA, _ := json.Marshal(map[string]any{"kind": "fault-s13", "owner": "worker-a-stale"})
		nextCalledByA := false
		_, _, err = f.svc.CommitEffect(ctx, leaseA, "work:"+finalizeWorkID, reportA,
			func(ctx context.Context, tx pgx.Tx) error {
				nextCalledByA = true
				return nil
			})
		if !errors.Is(err, scanflow.ErrEffectConflict) {
			t.Fatalf("旧主提交不同结果应返回 ErrEffectConflict，实际 %v", err)
		}
		if nextCalledByA {
			t.Fatal("被拒绝的旧主提交不应执行 next")
		}

		// 4. 数据库最终状态硬断言：仅 Worker B 的结果和报告生效、终态事件唯一、reclaims=1 且 conflicts=1。
		var ownerID string
		var attempt int
		var fencing int64
		var resultBytes []byte
		if err := f.pool.QueryRow(ctx,
			`SELECT owner_id, attempt, fencing_token, result FROM work_items WHERE id = $1::uuid`,
			finalizeWorkID).Scan(&ownerID, &attempt, &fencing, &resultBytes); err != nil {
			t.Fatal(err)
		}
		var workDoc struct {
			Kind  string `json:"kind"`
			Owner string `json:"owner"`
		}
		if err := json.Unmarshal(resultBytes, &workDoc); err != nil || ownerID != "worker-b" || attempt != 2 || fencing != 2 || workDoc.Owner != "worker-b" {
			t.Fatalf("工作项应保留 Worker B(fencing=2) 结果，实际 owner=%s attempt=%d fencing=%d result=%s err=%v",
				ownerID, attempt, fencing, resultBytes, err)
		}

		var runStatus string
		var runReport []byte
		if err := f.pool.QueryRow(ctx,
			`SELECT status, report FROM review_runs WHERE id = $1::uuid`, run.RunID,
		).Scan(&runStatus, &runReport); err != nil {
			t.Fatal(err)
		}
		var reportDoc struct {
			Kind  string `json:"kind"`
			Owner string `json:"owner"`
		}
		if err := json.Unmarshal(runReport, &reportDoc); err != nil || runStatus != "completed" || reportDoc.Owner != "worker-b" {
			t.Fatalf("运行报告应仅保留 Worker B 结果，实际 status=%s report=%s err=%v", runStatus, runReport, err)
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

		var reclaims, conflicts int64
		if err := f.pool.QueryRow(ctx,
			`SELECT COALESCE(sum(total) FILTER (WHERE name = 'lease_reclaims'), 0),
			        COALESCE(sum(total) FILTER (WHERE name = 'effect_conflicts'), 0)
			 FROM scanflow_work_counters`).Scan(&reclaims, &conflicts); err != nil {
			t.Fatal(err)
		}
		if reclaims != 1 || conflicts != 1 {
			t.Fatalf("期望 lease_reclaims=1 effect_conflicts=1，实际 reclaims=%d conflicts=%d", reclaims, conflicts)
		}
	})
}
