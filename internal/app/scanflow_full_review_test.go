package app

import (
	"testing"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
)

func TestScanFlowStageRejectsRetryWithUnsettledModelCall(t *testing.T) {
	for _, status := range []string{"authorized", "unknown"} {
		t.Run(status, func(t *testing.T) {
			s := newTestService(t)
			ctx := t.Context()
			imported, err := s.ImportTask(ctx, writeProbeArchive(t, "00-denied.go"), ScanInput{Goal: "核对模型调用记录"})
			if err != nil {
				t.Fatal(err)
			}
			task := imported.Task
			runID, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{
				TaskID:         task.ID,
				SnapshotDigest: *task.SourceDigest,
				Model:          "ledger-test",
			})
			if err != nil {
				t.Fatal(err)
			}
			pool := s.Store.Pool()
			var workID string
			if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1 AND kind = 'plan'`, runID).Scan(&workID); err != nil {
				t.Fatal(err)
			}
			flow := scanflow.New(pool)
			first, err := flow.Claim(ctx, workID, 1, "first", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			gate := modelgate.New(pool)
			gateway := workStageGateway{service: s, lease: first, gate: gate}
			completed, err := gateway.authorize(ctx, task.ID, runID, "completed-round", "plan", 1, "ledger-test", "")
			if err != nil {
				t.Fatal(err)
			}
			if err := gate.Complete(ctx, completed.CallID, nil, nil); err != nil {
				t.Fatal(err)
			}
			original, err := gateway.authorize(ctx, task.ID, runID, "first-request-id", "plan", 1, "ledger-test", "")
			if err != nil {
				t.Fatal(err)
			}
			if status == "unknown" {
				if err := gate.MarkUnknownAfterAuthorize(ctx, original.CallID); err != nil {
					t.Fatal(err)
				}
			}
			if err := flow.Fail(ctx, first, "未取得模型响应", nil); err != nil {
				t.Fatal(err)
			}
			retry, err := flow.Claim(ctx, workID, 1, "retry", time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			retryGateway := workStageGateway{service: s, lease: retry, gate: gate}
			decision, err := retryGateway.authorize(ctx, task.ID, runID, "new-python-request-id", "plan", 1, "ledger-test", "")
			if err == nil || decision.CallID != original.CallID {
				t.Fatalf("重试应被拒绝并保留原调用编号: %+v, %v", decision, err)
			}
			var count int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM model_calls WHERE run_id = $1`, runID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 2 {
				t.Fatalf("重试后应保留两笔原有账本记录，实际 %d", count)
			}
			var retained string
			if err := pool.QueryRow(ctx, `SELECT status FROM model_calls WHERE call_id = $1`, original.CallID).Scan(&retained); err != nil || retained != status {
				t.Fatalf("原调用状态: %q, %v", retained, err)
			}
		})
	}
}
