package scanflow_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/jackc/pgx/v5"
)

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

// TestClaim 领取与租约：租约未过期或代次不符时不能领取；租约过期后重新领取会递增
// fencing_token 与 attempt，旧领取不能再续租；运行已结束时，同代仍为 ready 的工作项
// 不能领取，已有领取也不能再续租。
func TestClaim(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 3)
	a, b, c := ids[0], ids[1], ids[2]

	first, err := f.svc.Claim(ctx, a, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	if first.WorkID != a || first.WorkKey != "inv-1/V-C1" || first.Kind != "verify" || first.Run != run || first.FencingToken != 1 || first.Attempt != 1 {
		t.Fatalf("领取结果不符: %+v", first)
	}
	if first.SnapshotDigest != "sha256:scanflow-graph" || !sameJSON(string(first.Payload), string(payloads(1)[0])) {
		t.Fatalf("领取应返回运行快照摘要与工作项输入：%q, %s", first.SnapshotDigest, first.Payload)
	}
	if got := f.itemStatus(t, a); got != "running" {
		t.Fatalf("领取后工作项应 running，实际 %s", got)
	}

	for _, tc := range []struct {
		name string
		gen  int
	}{
		{"租约未过期", 1},
		{"代次不符", 2},
	} {
		if _, err := f.svc.Claim(ctx, a, tc.gen, "worker-2", longLease); !errors.Is(err, scanflow.ErrNotClaimable) {
			t.Errorf("%s时领取应返回 ErrNotClaimable，实际 %v", tc.name, err)
		}
	}

	// 租约到期后可以被重新领取。
	expired, err := f.svc.Claim(ctx, b, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	f.expireLease(t, b)
	second, err := f.svc.Claim(ctx, b, 1, "worker-2", longLease)
	if err != nil {
		t.Fatal(err)
	}
	if second.FencingToken != 2 || second.Attempt != 2 {
		t.Fatalf("重新领取应递增 fencing_token 与 attempt: %+v", second)
	}
	if err := f.svc.Renew(ctx, second, longLease); err != nil {
		t.Fatalf("当前领取应能续租: %v", err)
	}
	if err := f.svc.Renew(ctx, expired, longLease); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("被重新领取后，旧领取续租应返回 ErrStaleLeaseToken，实际 %v", err)
	}

	if _, err := f.st.FinishRunReport(ctx, run.RunID, "failed", []byte(`{}`), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Claim(ctx, c, 1, "worker-3", longLease); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Errorf("运行已结束后领取应返回 ErrNotClaimable，实际 %v", err)
	}
	if got := f.itemStatus(t, c); got != "ready" {
		t.Errorf("被拒绝的领取不应改动工作项，实际 %s", got)
	}
	if err := f.svc.Renew(ctx, second, longLease); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("运行已结束后续租应返回 ErrStaleLeaseToken，实际 %v", err)
	}
}

// TestClaimExhaustedEndsRun 覆盖执行方失联的路径：领取后租约过期且没有提交结果，再次
// 领取时尝试次数已用尽。领取不成功，并在同一事务内结束运行。
func TestClaimExhaustedEndsRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 1)
	// 只允许尝试一次。
	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = $1::uuid`, ids[0]); err != nil {
		t.Fatal(err)
	}
	// 唯一的一次尝试：执行方领取后失联，租约到期且没有提交结果。
	if _, err := f.svc.Claim(ctx, ids[0], 1, "worker-1", longLease); err != nil {
		t.Fatal(err)
	}
	f.expireLease(t, ids[0])

	if _, err := f.svc.Claim(ctx, ids[0], 1, "worker-2", longLease); !errors.Is(err, scanflow.ErrAttemptsExhausted) {
		t.Fatalf("尝试次数用尽后领取应返回 ErrAttemptsExhausted，实际 %v", err)
	}
	g := f.load(t, run)
	if it := g.items["inv-1/V-C1"]; it.status != "failed" || !strings.Contains(it.result, "lease expired") {
		t.Errorf("失联的复核项应 failed 并保存原因，实际 status=%s result=%s", it.status, it.result)
	}
	f.assertRunEndedBy(t, run, "inv-1/V-C1")
}

// TestCommitEffect 生效的幂等与身份校验。旧 fencing_token 或已过期租约的提交被拒绝，
// 不写入任何内容；同一 effect_id 同内容重发不重复展开，不同内容返回冲突。
func TestCommitEffect(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)
	plan := f.load(t, run).items["plan"]

	result := []byte(`{"questions":["q1"]}`)
	expand := func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, run, investigates(1))
	}
	assertNothingWritten := func() {
		t.Helper()
		g := f.load(t, run)
		if len(g.items) != 1 || g.items["plan"].status != "running" || f.effectCount(t, plan.id) != 0 {
			t.Errorf("被拒绝的提交不应写入任何内容，实际 items=%d plan=%s effects=%d",
				len(g.items), g.items["plan"].status, f.effectCount(t, plan.id))
		}
	}

	// worker-A 的租约到期，worker-B 重新领取，fencing_token 递增。
	stale, err := f.svc.Claim(ctx, plan.id, 1, "worker-A", longLease)
	if err != nil {
		t.Fatal(err)
	}
	f.expireLease(t, plan.id)
	current, err := f.svc.Claim(ctx, plan.id, 1, "worker-B", longLease)
	if err != nil {
		t.Fatal(err)
	}

	// 旧 fencing_token 的提交被拒绝，不写入任何内容。
	if _, _, err := f.svc.CommitEffect(ctx, stale, "plan:1", result, expand); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("旧 fencing_token 的提交应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	assertNothingWritten()

	saved, replayed, err := f.svc.CommitEffect(ctx, current, "plan:1", result, expand)
	if replayed || err != nil || !sameJSON(string(saved), string(result)) {
		t.Fatalf("首次提交应生效并返回保存的结果: replayed=%v saved=%s err=%v", replayed, saved, err)
	}
	g := f.load(t, run)
	if s := g.items["plan"].status; s != "succeeded" || f.effectCount(t, plan.id) != 1 {
		t.Errorf("plan 应 succeeded 且有一条生效记录，实际 status=%s effects=%d", s, f.effectCount(t, plan.id))
	}
	assertFinalize(t, g, 1, false)
	items, invEvents := len(g.items), g.outbox["inv-1"]

	if saved, replayed, err := f.svc.CommitEffect(ctx, current, "plan:1", result, expand); !replayed || err != nil || !sameJSON(string(saved), string(result)) {
		t.Fatalf("同 effect_id 同内容重发应返回已保存的结果: replayed=%v saved=%s err=%v", replayed, saved, err)
	}
	if g = f.load(t, run); len(g.items) != items || g.outbox["inv-1"] != invEvents {
		t.Errorf("重发不应再次展开: items %d → %d，调查项派发事件 %d → %d", items, len(g.items), invEvents, g.outbox["inv-1"])
	}

	if _, _, err := f.svc.CommitEffect(ctx, current, "plan:1", []byte(`{"questions":["q2"]}`), expand); !errors.Is(err, scanflow.ErrEffectConflict) {
		t.Errorf("同 effect_id 不同内容应返回 ErrEffectConflict，实际 %v", err)
	}
	if g = f.load(t, run); len(g.items) != items || f.effectCount(t, plan.id) != 1 {
		t.Errorf("冲突的提交不应写入任何内容: items=%d effects=%d", len(g.items), f.effectCount(t, plan.id))
	}

	// effect_id 在全表唯一：已被 plan 使用的编号，另一个工作项即使提交相同的内容也是冲突。
	other, err := f.svc.Claim(ctx, g.items["inv-1"].id, 1, "worker-C", longLease)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, other, "plan:1", result, nil); !errors.Is(err, scanflow.ErrEffectConflict) {
		t.Errorf("effect_id 已属于其他工作项时应返回 ErrEffectConflict，实际 %v", err)
	}

	// 租约已过期但尚未被重新领取：提交同样被拒绝。
	f.expireLease(t, other.WorkID)
	if _, _, err := f.svc.CommitEffect(ctx, other, "inv-1:1", []byte(`{"candidates":[1]}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, run, "inv-1", payloads(1))
	}); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("租约过期后的提交应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	if g = f.load(t, run); g.items["inv-1"].status != "running" || f.effectCount(t, other.WorkID) != 0 {
		t.Errorf("被拒绝的提交不应改动工作项，实际 status=%s effects=%d",
			g.items["inv-1"].status, f.effectCount(t, other.WorkID))
	}
	assertFinalize(t, g, 1, false)
}

// TestPlanFailureEndsRun 计划最终失败时还没有汇总项：失败的 plan 为 failed，运行直接结束为 failed。
func TestPlanFailureEndsRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)
	plan := f.load(t, run).items["plan"]
	// 只允许尝试一次。
	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = $1::uuid`, plan.id); err != nil {
		t.Fatal(err)
	}
	lease, err := f.svc.Claim(ctx, plan.id, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}

	if err := f.svc.Fail(ctx, lease, "model unavailable", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if g := f.load(t, run); len(g.items) != 1 || g.items["plan"].status != "failed" {
		t.Errorf("应只有 plan 一项且为 failed，实际 %+v", g.items)
	}
	state := f.runState(t, run)
	if state.status != "failed" || !state.finished || state.finishedEvents != 1 || !strings.Contains(state.failure, "plan") {
		t.Errorf("运行应 failed 且只有一条 run.finished，实际 %+v", state)
	}
}

// TestVerifyFailureEndsRun 是规格 V3-S03 的双复核用例：A 耗尽重试时，B 已经领取但尚未
// 提交。事务提交后 A 为 failed、B 为 cancelled、finalize 为 skipped、运行为 failed；
// B 用原来的 fencing_token 续租和提交都被拒绝，汇总派发事件仍为零条；重复处理 A 的
// 同一次失败不改变结果，run.finished 仍恰好一条。全程按固定顺序执行，不依赖计时。
func TestVerifyFailureEndsRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 2)
	a, b := ids[0], ids[1]
	const cause = "python exited: exit status 1"
	report := []byte(`{"stop_reason":"work_failed"}`)

	// A 的前两次失败：回到 ready 并各写入一条新的派发事件，不改动汇总项的计数。
	for i := 1; i <= 2; i++ {
		lease, err := f.svc.Claim(ctx, a, 1, "worker-1", longLease)
		if err != nil {
			t.Fatal(err)
		}
		if lease.Attempt != i {
			t.Fatalf("A 第 %d 次领取的 attempt 应为 %d，实际 %d", i, i, lease.Attempt)
		}
		if err := f.svc.Fail(ctx, lease, cause, report); err != nil {
			t.Fatal(err)
		}
		g := f.load(t, run)
		if s := g.items["inv-1/V-C1"].status; s != "ready" || g.outbox["inv-1/V-C1"] != i+1 {
			t.Errorf("第 %d 次失败后 A 应回到 ready 并新增一条派发事件，实际 status=%s outbox=%d",
				i, s, g.outbox["inv-1/V-C1"])
		}
		assertFinalize(t, g, 2, false)
	}

	aLast, err := f.svc.Claim(ctx, a, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	// B 已领取但尚未提交。
	bLease, err := f.svc.Claim(ctx, b, 1, "worker-2", longLease)
	if err != nil {
		t.Fatal(err)
	}

	// A 第三次失败，尝试次数用尽。
	if err := f.svc.Fail(ctx, aLast, cause, report); err != nil {
		t.Fatal(err)
	}
	assertStatuses := func() {
		t.Helper()
		g := f.load(t, run)
		for key, want := range map[string]string{
			"plan": "succeeded", "inv-1": "succeeded",
			"inv-1/V-C1": "failed", "inv-1/V-C2": "cancelled", "finalize": "skipped",
		} {
			if got := g.items[key].status; got != want {
				t.Errorf("%s 应为 %s，实际 %s", key, want, got)
			}
		}
	}
	assertStatuses()
	f.assertRunEndedBy(t, run, "inv-1/V-C1")
	if state := f.runState(t, run); !strings.Contains(state.failure, cause) || !sameJSON(state.report, string(report)) {
		t.Errorf("运行应保存失败原因与报告材料，实际 failure=%q report=%s", state.failure, state.report)
	}
	for _, tc := range []struct {
		key     string
		started bool
	}{
		{"inv-1/V-C1", true},
		{"inv-1/V-C2", true},
		{"finalize", false},
	} {
		var started, finished *time.Time
		if err := f.pool.QueryRow(ctx, `SELECT started_at, finished_at FROM work_items
			WHERE run_id = $1::uuid AND generation = $2 AND work_key = $3`,
			run.RunID, run.Generation, tc.key).Scan(&started, &finished); err != nil {
			t.Fatal(err)
		}
		if finished == nil || (started != nil) != tc.started || (started != nil && finished.Before(*started)) {
			t.Errorf("%s 的终态时间不符：开始 %v，结束 %v", tc.key, started, finished)
		}
	}

	// B 用原来的 fencing_token 续租和提交新结果：都被拒绝。
	if err := f.svc.Renew(ctx, bLease, longLease); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("被取消后 B 续租应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, bLease, "inv-1/V-C2:1", []byte(`{"verdict":true}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ReleaseFinalize(ctx, tx, run)
	}); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("被取消后 B 提交应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	if n := f.effectCount(t, b); n != 0 {
		t.Errorf("被拒绝的提交不应留下生效记录，实际 %d 条", n)
	}

	// 重复处理 A 的同一次失败：直接重报，或经队列重新领取。
	if err := f.svc.Fail(ctx, aLast, cause, report); !errors.Is(err, scanflow.ErrRunNotRunning) {
		t.Errorf("运行已结束后重复报告 A 的失败应返回 ErrRunNotRunning，实际 %v", err)
	}
	if _, err := f.svc.Claim(ctx, a, 1, "worker-3", longLease); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Errorf("运行已结束后重新领取 A 应返回 ErrNotClaimable，实际 %v", err)
	}
	assertStatuses()
	f.assertRunEndedBy(t, run, "inv-1/V-C1")
}

// TestInvestigateFailureEndsRun 调查最终失败与复核最终失败走同一个事务：失败的调查为
// failed，同代还在等待的调查为 cancelled，汇总项为 skipped，运行结束为 failed。
func TestInvestigateFailureEndsRun(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run := f.startRun(t)
	f.finishPlan(t, run, 2)
	g := f.load(t, run)
	inv := g.items["inv-1"]
	// 只允许尝试一次。
	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET max_attempts = 1 WHERE id = $1::uuid`, inv.id); err != nil {
		t.Fatal(err)
	}
	lease, err := f.svc.Claim(ctx, inv.id, 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}

	if err := f.svc.Fail(ctx, lease, "python exited: exit status 2", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	g = f.load(t, run)
	for key, want := range map[string]string{"plan": "succeeded", "inv-1": "failed", "inv-2": "cancelled"} {
		if got := g.items[key].status; got != want {
			t.Errorf("%s 应为 %s，实际 %s", key, want, got)
		}
	}
	f.assertRunEndedBy(t, run, "inv-1")
}

// TestStaleGenerationRejected 覆盖运行已恢复到新代次的情形：旧代次的执行者即使租约未过期，
// 也不能续租、提交结果或报告失败，否则会把新代次的运行标记为失败。
func TestStaleGenerationRejected(t *testing.T) {
	f := newFlow(t)
	ctx := t.Context()
	run, ids, _ := f.toVerifies(t, 1)
	lease, err := f.svc.Claim(ctx, ids[0], 1, "worker-1", longLease)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE review_runs SET generation = generation + 1 WHERE id = $1::uuid`, run.RunID); err != nil {
		t.Fatal(err)
	}

	if err := f.svc.Renew(ctx, lease, longLease); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("旧代次续租应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	if _, _, err := f.svc.CommitEffect(ctx, lease, "inv-1/V-C1:1", []byte(`{"verdict":true}`), nil); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Errorf("旧代次提交应返回 ErrStaleLeaseToken，实际 %v", err)
	}
	// 失败报告先锁运行行：旧代次的运行已被取代，在锁定运行行时就被拒绝。
	if err := f.svc.Fail(ctx, lease, "python exited: exit status 1", []byte(`{}`)); !errors.Is(err, scanflow.ErrRunNotRunning) {
		t.Errorf("旧代次报告失败应返回 ErrRunNotRunning，实际 %v", err)
	}
	if got := f.itemStatus(t, ids[0]); got != "running" || f.effectCount(t, ids[0]) != 0 {
		t.Errorf("被拒绝的调用不应改动工作项，实际 status=%s effects=%d", got, f.effectCount(t, ids[0]))
	}
	if state := f.runState(t, run); state.status != "running" || state.finishedEvents != 0 {
		t.Errorf("新代次的运行应仍在执行，实际 %+v", state)
	}
}
