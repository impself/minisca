package scanflow_test

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
)

// 本文件的用例让两个事务实际重叠。它们的执行顺序靠数据库的等待状态确定，不依赖计时：
// 发起一个事务后，等到另一个会话确实在等待锁，再让被挡住的一方继续。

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
	deadline := time.Now().Add(10 * time.Second)
	for n := f.lockWaiters(t); n != want; n = f.lockWaiters(t) {
		if time.Now().After(deadline) {
			t.Fatalf("正在等待锁的会话数应为 %d，实际 %d", want, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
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

// TestConcurrentDuplicateCommit 同一个结果的两个请求实际重叠：先到的请求停在 next 里时，
// 后到的请求到达并被它挡住。先到的一次提交成功，后到的在等待之后读到生效记录并作为重放
// 成功，next 只执行一次。
func TestConcurrentDuplicateCommit(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)
	plan := f.load(t, run).items["plan"]
	lease, err := f.svc.Claim(ctx, plan.id, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}

	result := []byte(`{"questions":["q1"]}`)
	inNext := make(chan struct{})
	release := make(chan struct{})
	var nextCalls atomic.Int32
	var once sync.Once
	next := func(ctx context.Context, tx pgx.Tx) error {
		nextCalls.Add(1)
		once.Do(func() { close(inNext) })
		<-release
		return scanflow.ExpandPlan(ctx, tx, run, investigates(1))
	}
	type outcome struct {
		replayed bool
		saved    []byte
		err      error
	}
	start := make(chan struct{})
	done := make(chan outcome, 2)
	for range 2 {
		go func() {
			<-start
			saved, replayed, err := f.svc.CommitEffect(ctx, lease, "plan:1", result, next)
			done <- outcome{replayed, saved, err}
		}()
	}
	close(start)
	// 先到的请求持有工作项并停在 next 里，后到的请求被它挡住。
	<-inNext
	f.waitForLockWaiters(t, 1)
	close(release)

	var applied, replayed int
	for range 2 {
		o := <-done
		if o.err != nil {
			t.Errorf("两个请求都应成功，实际有一方失败: %v", o.err)
			continue
		}
		if !sameJSON(string(o.saved), string(result)) {
			t.Errorf("两个请求应拿到同一份已保存的结果，实际 %s", o.saved)
		}
		if o.replayed {
			replayed++
		} else {
			applied++
		}
	}
	if applied != 1 || replayed != 1 {
		t.Errorf("应一次首次成功、一次重放成功，实际 首次 %d 次、重放 %d 次", applied, replayed)
	}
	if n := nextCalls.Load(); n != 1 {
		t.Errorf("next 只应执行一次，实际 %d 次", n)
	}
	if g := f.load(t, run); len(g.items) != 3 || g.outbox["inv-1"] != 1 || f.effectCount(t, plan.id) != 1 {
		t.Errorf("后续工作只应展开一次，实际 items=%d 调查项派发事件=%d 生效记录=%d",
			len(g.items), g.outbox["inv-1"], f.effectCount(t, plan.id))
	}
}

// TestConcurrentFinalFailures 两个复核同时最终失败，覆盖两个入口：执行方报告失败（Fail），
// 以及领取时发现租约过期且尝试次数用尽（Claim）。两个事务先停在同一步，再同时放开：
// 一个事务结束运行，另一个得到明确的结果，run.finished 恰好一条，没有任何一方被数据库
// 以死锁中止。
func TestConcurrentFinalFailures(t *testing.T) {
	const cause = "python exited: exit status 1"

	for _, tc := range []struct {
		name string
		a, b bool // false：失联后再次领取；true：执行方报告失败
	}{
		{"两个 Fail", true, true},
		{"Fail 与失联后的领取", true, false},
		{"两个失联后的领取", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 每个子用例使用独立的夹具：生效记录的编号在全表唯一，不能跨子用例复用。
			f := newFlow(t)
			ctx := t.Context()

			// finalOp 是一个最终失败入口、它结束运行时的返回值，以及它没有抢到运行行时的返回值。
			type finalOp struct {
				ended error
				stale error
				call  func() error
			}
			// failOp 领取后由执行方报告失败。
			failOp := func(id string) finalOp {
				lease, err := f.svc.Claim(ctx, id, 1, "worker-1", longLease)
				if err != nil {
					t.Fatal(err)
				}
				return finalOp{
					stale: scanflow.ErrRunNotRunning,
					call:  func() error { return f.svc.Fail(ctx, lease, cause, []byte(`{}`)) },
				}
			}
			// claimOp 让工作项处于“租约已过期且尝试次数用尽”，之后的领取会触发最终失败。
			// ErrAttemptsExhausted 表示这次领取结束了运行。
			claimOp := func(id string) finalOp {
				if _, err := f.svc.Claim(ctx, id, 1, "worker-1", longLease); err != nil {
					t.Fatal(err)
				}
				f.expireLease(t, id)
				return finalOp{
					ended: scanflow.ErrAttemptsExhausted,
					stale: scanflow.ErrNotClaimable,
					call: func() error {
						_, err := f.svc.Claim(ctx, id, 1, "worker-2", longLease)
						return err
					},
				}
			}
			entry := map[bool]func(string) finalOp{false: claimOp, true: failOp}

			run, ids, _ := f.toVerifies(t, 2)
			// 只允许尝试一次：这一次失败就是最终失败。
			if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = ANY($1::uuid[])`, ids); err != nil {
				t.Fatal(err)
			}
			first, second := entry[tc.a](ids[0]), entry[tc.b](ids[1])

			type outcome struct {
				op  int
				err error
			}
			holder := f.holdRun(t, run)
			start := make(chan struct{})
			done := make(chan outcome, 2)
			// 谁先取得运行行不确定，结果按入口编号对应，不按返回的先后顺序。
			for i, op := range []finalOp{first, second} {
				go func() {
					<-start
					done <- outcome{i, op.call()}
				}()
			}
			close(start)
			// 两个事务都已发起，并停在运行行上。
			f.waitForLockWaiters(t, 2)
			if err := holder.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			var errs [2]error
			for range 2 {
				o := <-done
				errs[o.op] = o.err
			}

			assertNoDeadlock(t, errs[:]...)
			ended := 0
			for i, op := range []finalOp{first, second} {
				switch err := errs[i]; {
				case op.ended == nil && err == nil, op.ended != nil && errors.Is(err, op.ended):
					ended++
				case errors.Is(err, op.stale):
				default:
					t.Errorf("第 %d 个事务应结束运行（返回 %v）或得到 %v，实际 %v", i+1, op.ended, op.stale, err)
				}
			}
			if ended != 1 {
				t.Errorf("应恰有一个事务结束运行，实际 %d 个: %v", ended, errs)
			}
			g := f.load(t, run)
			statuses := []string{g.items["inv-1/V-C1"].status, g.items["inv-1/V-C2"].status}
			sort.Strings(statuses)
			if !reflect.DeepEqual(statuses, []string{"cancelled", "failed"}) {
				t.Errorf("两个复核应一个 failed、一个 cancelled，实际 %v", statuses)
			}
			for key, it := range g.items {
				if it.status == "failed" {
					f.assertRunEndedBy(t, run, key)
				}
			}
		})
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

// TestFinalFailureDuringSiblingCommit 是加锁顺序验收的第一种顺序：提交先取得运行行。一次
// 正常提交进行到一半（已写入生效记录，尚未更新汇总项）时，另一个复核最终失败。最终失败
// 停在运行行上等这次提交完成，再结束运行：提交成功且结果保留，run.finished 恰好一条，
// 两者都不被数据库以死锁中止。
func TestFinalFailureDuringSiblingCommit(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 2)
	a, b := ids[0], ids[1]
	// 只允许尝试一次：这一次失败就是最终失败。
	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = $1::uuid`, a); err != nil {
		t.Fatal(err)
	}
	aLease, err := f.svc.Claim(ctx, a, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	bLease, err := f.svc.Claim(ctx, b, 1, "worker-2", longLease)
	if err != nil {
		t.Fatal(err)
	}

	// 提交方已写入生效记录，停在更新汇总项之前。
	result := []byte(`{"verdict":true}`)
	inNext := make(chan struct{})
	release := make(chan struct{})
	commitDone := make(chan error, 1)
	go func() {
		_, _, err := f.svc.CommitEffect(ctx, bLease, "inv-1/V-C2:1", result, func(ctx context.Context, tx pgx.Tx) error {
			close(inNext)
			<-release
			return scanflow.ReleaseFinalize(ctx, tx, run)
		})
		commitDone <- err
	}()
	await(t, inNext, "提交方进入 next")

	// 最终失败事务停在运行行上，等提交方完成。
	failDone := make(chan error, 1)
	go func() { failDone <- f.svc.Fail(ctx, aLease, "python exited: exit status 1", []byte(`{}`)) }()
	f.waitForLockWaiters(t, 1)
	close(release)

	failErr := await(t, failDone, "最终失败")
	commitErr := await(t, commitDone, "提交")
	assertNoDeadlock(t, failErr, commitErr)
	if failErr != nil || commitErr != nil {
		t.Fatalf("最终失败与正常提交都应完成: fail=%v commit=%v", failErr, commitErr)
	}
	g := f.load(t, run)
	for key, want := range map[string]string{"inv-1/V-C1": "failed", "inv-1/V-C2": "succeeded"} {
		if got := g.items[key].status; got != want {
			t.Errorf("%s 应为 %s，实际 %s", key, want, got)
		}
	}
	if n := f.effectCount(t, b); n != 1 {
		t.Errorf("提交的结果应保留为一条生效记录，实际 %d 条", n)
	}
	f.assertRunEndedBy(t, run, "inv-1/V-C1")
	assertReplayAfterRun(t, f, bLease, "inv-1/V-C2:1", result)
}

// TestFinalFailureBeforeSiblingCommit 是加锁顺序验收的第二种顺序：最终失败先取得运行行，另一个
// 复核的首次提交随后到达并等待。运行结束后该提交被拒绝，不新增生效记录、不执行 next；对
// 已经生效的结果再次提交仍可正常重放。两者都不被数据库以死锁中止。
//
// 测试事务先占住运行行，让最终失败排在它上面，再发起首次提交：按数据库的排队规则，
// 放开之后一定是最终失败先取得运行行。
func TestFinalFailureBeforeSiblingCommit(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, invLease := f.toVerifies(t, 2)
	a, b := ids[0], ids[1]
	// 只允许尝试一次：这一次失败就是最终失败。
	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = $1::uuid`, a); err != nil {
		t.Fatal(err)
	}
	aLease, err := f.svc.Claim(ctx, a, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	bLease, err := f.svc.Claim(ctx, b, 1, "worker-2", longLease)
	if err != nil {
		t.Fatal(err)
	}

	holder := f.holdRun(t, run)
	failDone := make(chan error, 1)
	go func() { failDone <- f.svc.Fail(ctx, aLease, "python exited: exit status 1", []byte(`{}`)) }()
	f.waitForLockWaiters(t, 1)

	var nextCalls atomic.Int32
	commitDone := make(chan error, 1)
	go func() {
		_, _, err := f.svc.CommitEffect(ctx, bLease, "inv-1/V-C2:1", []byte(`{"verdict":true}`), func(ctx context.Context, tx pgx.Tx) error {
			nextCalls.Add(1)
			return scanflow.ReleaseFinalize(ctx, tx, run)
		})
		commitDone <- err
	}()
	// 首次提交也在等待运行行。
	f.waitForLockWaiters(t, 2)
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	failErr := await(t, failDone, "最终失败")
	commitErr := await(t, commitDone, "首次提交")
	assertNoDeadlock(t, failErr, commitErr)
	if failErr != nil {
		t.Fatalf("最终失败应结束运行: %v", failErr)
	}
	if !errors.Is(commitErr, scanflow.ErrStaleLeaseToken) {
		t.Errorf("运行已结束后，首次提交应返回 ErrStaleLeaseToken，实际 %v", commitErr)
	}
	if n := f.effectCount(t, b); n != 0 {
		t.Errorf("被拒绝的首次提交不应新增生效记录，实际 %d 条", n)
	}
	if n := nextCalls.Load(); n != 0 {
		t.Errorf("被拒绝的首次提交不应执行 next，实际 %d 次", n)
	}
	g := f.load(t, run)
	for key, want := range map[string]string{"inv-1/V-C1": "failed", "inv-1/V-C2": "cancelled"} {
		if got := g.items[key].status; got != want {
			t.Errorf("%s 应为 %s，实际 %s", key, want, got)
		}
	}
	f.assertRunEndedBy(t, run, "inv-1/V-C1")
	assertReplayAfterRun(t, f, invLease, invEffectID, invResult)
	if n := f.effectCount(t, invLease.WorkID); n != 1 {
		t.Errorf("重放不应新增生效记录，实际 %d 条", n)
	}
}

// TestParallelCommitsShareRunLock 不同工作项的正常提交可以同时进行：两个提交都停在 next 里时，
// 没有任何一方在等锁。提交对运行行加的是共享锁，彼此不阻挡；需要等待它的只有最终失败。
func TestParallelCommitsShareRunLock(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	_, ids, _ := f.toVerifies(t, 2)
	a, err := f.svc.Claim(ctx, ids[0], 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.svc.Claim(ctx, ids[1], 1, "worker-2", longLease)
	if err != nil {
		t.Fatal(err)
	}

	inNext := make(chan struct{}, 2)
	release := make(chan struct{})
	errs := make(chan error, 2)
	next := func(ctx context.Context, tx pgx.Tx) error {
		inNext <- struct{}{}
		<-release
		return nil
	}
	go func() {
		_, _, err := f.svc.CommitEffect(ctx, a, "inv-1/V-C1:1", []byte(`{"verdict":true}`), next)
		errs <- err
	}()
	go func() {
		_, _, err := f.svc.CommitEffect(ctx, b, "inv-1/V-C2:1", []byte(`{"verdict":false}`), next)
		errs <- err
	}()

	// 两个提交都已写入生效记录并停在 next 里，没有一方在等锁。
	for range 2 {
		await(t, inNext, "两个提交同时进入 next")
	}
	if n := f.lockWaiters(t); n != 0 {
		t.Errorf("两个正常提交之间不应有等待锁的会话，实际 %d 个", n)
	}
	close(release)
	for range 2 {
		if err := await(t, errs, "提交完成"); err != nil {
			t.Errorf("两个提交都应成功，实际有一方失败: %v", err)
		}
	}
}
