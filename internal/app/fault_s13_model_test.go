package app

import (
	"errors"
	"testing"
	"time"

	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

// TestFaultS13SplitBrainBlocksStaleModelCall 验证 V3-S13 的模型准入门禁不变量：
// 直接调用生产 sourceReviewGateway.authorize 连接真实 PostgreSQL（不使用模拟供应商响应），
// 断言 Worker A（fencing_token=1）租约过期并被 Worker B（fencing_token=2）接管后：
// 1. 新 Worker B 获得唯一一条 status='authorized' 的 model_calls 记录；
// 2. 旧 Worker A 在新 Worker B 授权前后均明确返回 scanflow.ErrStaleLeaseToken，且不新增记录。
func TestFaultS13SplitBrainBlocksStaleModelCall(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()

	archive := writeProbeArchive(t, "00-denied.go")
	imported, err := s.ImportTask(ctx, archive, ScanInput{Goal: "S13 脑裂模型准入门禁验证", Scope: tools.Scope{DenyRead: []string{"00-denied.go"}}})
	if err != nil {
		t.Fatal(err)
	}
	taskID := imported.Task.ID
	runID, err := s.StartSourceReview(ctx, taskID, []SourceReviewTarget{{Path: "file1.go", Start: 1, End: 1}})
	if err != nil {
		t.Fatal(err)
	}

	flow := scanflow.New(s.Store.Pool())
	claimKind := func(kind, owner string) scanflow.Lease {
		t.Helper()
		var id string
		if err := s.Store.Pool().QueryRow(ctx,
			`SELECT id::text FROM work_items WHERE run_id = $1::uuid AND kind = $2 AND generation = 1`,
			runID, kind).Scan(&id); err != nil {
			t.Fatal(err)
		}
		lease, err := flow.Claim(ctx, id, 1, owner, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	for _, kind := range []string{"plan", "investigate"} {
		lease := claimKind(kind, "setup")
		execRes, err := s.ExecuteSourceCheck(ctx, lease, workerhost.Config{})
		if err != nil || execRes.Failure != nil {
			t.Fatalf("%s failed: err=%v failure=%v", kind, err, execRes.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, execRes.Result, execRes.Next); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Worker A 领取 verify 工作项（fencing_token=1），挂起直至租约过期。
	leaseA := claimKind("verify", "worker-a")
	if leaseA.FencingToken != 1 {
		t.Fatalf("期望 Worker A fencing_token=1，实际 %d", leaseA.FencingToken)
	}
	if _, err := s.Store.Pool().Exec(ctx,
		`UPDATE work_items SET lease_until = now() - interval '5 seconds' WHERE id = $1::uuid`, leaseA.WorkID); err != nil {
		t.Fatal(err)
	}

	// 2. Worker B 重新领取同一工作项（fencing_token=2）。
	leaseB, err := flow.Claim(ctx, leaseA.WorkID, 1, "worker-b", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if leaseB.FencingToken != 2 || leaseB.Attempt != 2 {
		t.Fatalf("期望 Worker B fencing_token=2 attempt=2，实际 %+v", leaseB)
	}

	queryCalls := func() (count int, callID, status, requestID string) {
		t.Helper()
		if err := s.Store.Pool().QueryRow(ctx,
			`SELECT count(*), COALESCE(min(call_id::text), ''), COALESCE(min(status), ''), COALESCE(min(request_id), '')
			 FROM model_calls WHERE run_id = $1::uuid`, runID,
		).Scan(&count, &callID, &status, &requestID); err != nil {
			t.Fatal(err)
		}
		return count, callID, status, requestID
	}

	gwA := s.newSourceReviewGateway(leaseA)
	gwB := s.newSourceReviewGateway(leaseB)

	// 3. 旧 Worker A 在新 Worker B 授权前申请准入：必须返回 ErrStaleLeaseToken 且不写库。
	decA1, err := gwA.authorize(ctx, taskID, runID, "req-a-before", "verify", 64, "s13-gate-check", "")
	if !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("新主授权前旧 Worker A 应返回 ErrStaleLeaseToken，实际 decision=%+v err=%v", decA1, err)
	}
	if decA1.CallID != "" {
		t.Fatalf("被拒请求不应返回 call_id，实际 %+v", decA1)
	}
	if count, _, _, _ := queryCalls(); count != 0 {
		t.Fatalf("旧 Worker A 被拒后 model_calls 应为 0 条，实际 %d", count)
	}

	// 4. 新 Worker B 持 fencing_token=2 申请准入：获得唯一一条 status='authorized' 记录。
	decB, err := gwB.authorize(ctx, taskID, runID, "req-b-owner", "verify", 64, "s13-gate-check", "")
	if err != nil || decB.CallID == "" {
		t.Fatalf("有效 Worker B 准入应成功并返回 call_id，实际 decision=%+v err=%v", decB, err)
	}
	wantRequestID := "scanflow-verify/" + leaseA.WorkID
	count, callID, status, requestID := queryCalls()
	if count != 1 || callID != decB.CallID || status != "authorized" || requestID != wantRequestID {
		t.Fatalf("新 Worker B 应写入唯一 authorized 记录，实际 count=%d call_id=%q status=%q request_id=%q",
			count, callID, status, requestID)
	}

	// 5. 旧 Worker A 在新 Worker B 授权后再次申请准入：仍明确返回 ErrStaleLeaseToken（非重复编号拒签），且不新增记录。
	decA2, err := gwA.authorize(ctx, taskID, runID, "req-a-after", "verify", 64, "s13-gate-check", "")
	if !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("新主授权后旧 Worker A 仍应返回 ErrStaleLeaseToken，实际 decision=%+v err=%v", decA2, err)
	}
	if decA2.CallID != "" {
		t.Fatalf("被拒请求不应返回 call_id，实际 %+v", decA2)
	}
	count, callID, status, requestID = queryCalls()
	if count != 1 || callID != decB.CallID || status != "authorized" || requestID != wantRequestID {
		t.Fatalf("旧 Worker A 二次被拒后 model_calls 应保持原唯一 authorized 记录，实际 count=%d call_id=%q status=%q request_id=%q",
			count, callID, status, requestID)
	}
}
