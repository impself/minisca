package scanflow_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
)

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

// TestExpandInvestigateWithSubtasksAndBatchVerify 验证调查完成时可原子创建同文件批量复核项（VB-1）
// 与动态派生子任务（I1/S1），finalize 必须等待批量复核项与子任务及其后续复核全部完成才进入 ready。
func TestExpandInvestigateWithSubtasksAndBatchVerify(t *testing.T) {
	f := newFlow(t)
	run := f.startRun(t)
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, run, []scanflow.Item{
			{Key: "I1", Payload: []byte(`{"work_id":"I1","depth":0}`)},
		})
	})
	assertFinalize(t, f.load(t, run), 1, false)

	// I1 完成：产生 1 个批量复核项 I1/VB-1 与 1 个动态子任务 I1/S1 → pending_deps = 1 + (1 + 1 - 1) = 2
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigateWithSubtasks(ctx, tx, run, "I1",
			[]scanflow.Item{{Key: "I1/VB-1", Payload: []byte(`{"batch":true,"file_path":"orders.py","items":[]}`)}},
			[]scanflow.Item{{Key: "I1/S1", Payload: []byte(`{"work_id":"I1/S1","depth":1,"parent_work_id":"I1"}`)}},
		)
	})
	g := f.load(t, run)
	assertTemplate(t, g)
	assertFinalize(t, g, 2, false)
	if it := g.items["I1/VB-1"]; it.kind != "verify" || it.status != "ready" {
		t.Fatalf("批量复核项 I1/VB-1 应为 ready，实际 %+v", it)
	}
	if it := g.items["I1/S1"]; it.kind != "investigate" || it.status != "ready" {
		t.Fatalf("动态子任务 I1/S1 应为 ready，实际 %+v", it)
	}

	// 批量复核 I1/VB-1 先完成，但子任务 I1/S1 仍在执行 → pending_deps = 1，finalize 仍等待
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ReleaseFinalize(ctx, tx, run)
	})
	assertFinalize(t, f.load(t, run), 1, false)

	// 子任务 I1/S1 完成并产出 1 条复核 I1/S1/V-C1 → pending_deps = 1 + (1 - 1) = 1
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigateWithSubtasks(ctx, tx, run, "I1/S1",
			[]scanflow.Item{{Key: "I1/S1/V-C1", Payload: []byte(`{"investigate_key":"I1/S1","candidate_index":0}`)}},
			nil,
		)
	})
	assertFinalize(t, f.load(t, run), 1, false)

	// 子任务的复核 I1/S1/V-C1 完成 → pending_deps 归零，finalize 恰好进入 ready 一次
	f.commit(t, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ReleaseFinalize(ctx, tx, run)
	})
	assertFinalize(t, f.load(t, run), 0, true)
}

// TestRunSingleRunLocalWithoutRedis 验证零 Redis 依赖的纯 PostgreSQL 本地 Worker 池能并发驱动
// plan -> investigate -> batch verify + subtask -> finalize 全流程并把运行推进至 completed 终态。
func TestRunSingleRunLocalWithoutRedis(t *testing.T) {
	f := newFlow(t)
	run := f.startRun(t)
	ctx := t.Context()

	var executed sync.Map
	status, err := scanflow.RunSingleRunLocal(ctx, f.pool, "local-test", run.RunID, 2,
		func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
			executed.Store(lease.WorkKey, lease.Kind)
			switch lease.Kind {
			case "plan":
				return scanflow.Execution{
					Result: []byte(`{"ok":true}`),
					Next: func(ctx context.Context, tx pgx.Tx) error {
						return scanflow.ExpandPlan(ctx, tx, lease.Run, []scanflow.Item{
							{Key: "I1", Payload: []byte(`{"work_id":"I1","depth":0}`)},
							{Key: "I2", Payload: []byte(`{"work_id":"I2","depth":0}`)},
						})
					},
				}, nil
			case "investigate":
				if lease.WorkKey == "I1" {
					return scanflow.Execution{
						Result: []byte(`{"work":"I1"}`),
						Next: func(ctx context.Context, tx pgx.Tx) error {
							return scanflow.ExpandInvestigateWithSubtasks(ctx, tx, lease.Run, "I1",
								[]scanflow.Item{{Key: "I1/VB-1", Payload: []byte(`{"batch":true}`)}},
								[]scanflow.Item{{Key: "I1/S1", Payload: []byte(`{"work_id":"I1/S1","depth":1}`)}},
							)
						},
					}, nil
				}
				return scanflow.Execution{
					Result: []byte(`{"work":"done"}`),
					Next: func(ctx context.Context, tx pgx.Tx) error {
						return scanflow.ExpandInvestigateWithSubtasks(ctx, tx, lease.Run, lease.WorkKey, nil, nil)
					},
				}, nil
			case "verify":
				return scanflow.Execution{
					Result: []byte(`{"batch":true}`),
					Next: func(ctx context.Context, tx pgx.Tx) error {
						return scanflow.ReleaseFinalize(ctx, tx, lease.Run)
					},
				}, nil
			case "finalize":
				return scanflow.Execution{
					Result: []byte(`{"stop_reason":"model_concluded"}`),
					Next: func(ctx context.Context, tx pgx.Tx) error {
						_, err := tx.Exec(ctx, `UPDATE review_runs SET status = 'completed', finished_at = now() WHERE id = $1::uuid`, lease.Run.RunID)
						return err
					},
				}, nil
			default:
				return scanflow.Execution{Failure: fmt.Errorf("unexpected kind %s", lease.Kind)}, nil
			}
		})
	if err != nil {
		t.Fatalf("RunSingleRunLocal failed: %v", err)
	}
	if status != "completed" {
		t.Fatalf("want completed status, got %q", status)
	}
	for _, key := range []string{"plan", "I1", "I2", "I1/VB-1", "I1/S1", "finalize"} {
		if _, ok := executed.Load(key); !ok {
			t.Errorf("expected work_key %s to be executed by local PG pool", key)
		}
	}
}
