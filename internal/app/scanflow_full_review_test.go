package app

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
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

func TestScanFlowFinalizePreservesInvestigationEvidence(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	imported, err := s.ImportTask(ctx, writeProbeArchive(t, "extra.go"), ScanInput{Goal: "核对源码声明"})
	if err != nil {
		t.Fatal(err)
	}
	scanID, snapshot := imported.Task.ID, *imported.Task.SourceDigest
	runID, err := s.StartScanFlowReview(ctx, store.ReviewRunInput{
		TaskID: scanID, SnapshotDigest: snapshot, Model: "evidence-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	source, err := s.SourceTools(ctx, scanID, tools.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	pool := s.Store.Pool()
	flow := scanflow.New(pool)
	claim := func(key string) scanflow.Lease {
		t.Helper()
		var workID string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1 AND work_key = $2`, runID, key).Scan(&workID); err != nil {
			t.Fatal(err)
		}
		lease, err := flow.Claim(ctx, workID, 1, "evidence-test", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	commit := func(lease scanflow.Lease, data []byte, next func(context.Context, pgx.Tx) error) {
		t.Helper()
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, data, next); err != nil {
			t.Fatal(err)
		}
	}
	read := func(workKey, path string) reportRef {
		t.Helper()
		ref := reportRef{Path: path, Start: 1, End: 1}
		params, err := json.Marshal(ref)
		if err != nil {
			t.Fatal(err)
		}
		result := s.handleToolRequest(ctx, source, snapshot, runID, nil, map[string]jsonv1.RawMessage{
			"tool": jsonv1.RawMessage(`"read"`), "params": params,
			"role": jsonv1.RawMessage(`"worker"`), "work_id": jsonv1.RawMessage(`"` + workKey + `"`),
		})
		ref.EvidenceID, _ = result["evidence_id"].(string)
		if result["ok"] != true || ref.EvidenceID == "" {
			t.Fatalf("读取 %s 失败：%v", path, result)
		}
		return ref
	}
	plan := claim("plan")
	commit(plan, []byte(`{}`), func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, plan.Run, []scanflow.Item{
			{Key: "I1", Payload: []byte(`{}`)},
			{Key: "I2", Payload: []byte(`{}`)},
		})
	})

	type omission struct {
		Index  int    `json:"index"`
		Path   string `json:"path"`
		Reason string `json:"reason"`
		WorkID string `json:"work_id,omitempty"`
	}
	type exclusion struct {
		Title  string      `json:"title"`
		Reason string      `json:"reason"`
		Refs   []reportRef `json:"refs"`
	}
	for _, work := range []struct {
		key   string
		paths []string
	}{
		{key: "I1", paths: []string{"file1.go"}},
		{key: "I2", paths: []string{"file2.go", "file1.go"}},
	} {
		lease := claim(work.key)
		var excluded []exclusion
		for _, path := range work.paths {
			excluded = append(excluded, exclusion{
				Title: "仅含包声明", Reason: "文件只包含包声明", Refs: []reportRef{read(work.key, path)},
			})
		}
		data, err := json.Marshal(map[string]any{
			"format_version": "2", "stop_reason": "model_concluded",
			"candidates": []any{}, "excluded": excluded, "open_items": []any{},
			"omitted_refs": []omission{{Index: 1, Path: work.paths[0], Reason: "token_budget_exceeded"}},
		})
		if err != nil {
			t.Fatal(err)
		}
		commit(lease, data, func(ctx context.Context, tx pgx.Tx) error {
			return scanflow.ExpandInvestigate(ctx, tx, lease.Run, work.key, nil)
		})
	}
	finalize := claim("finalize")
	execution, err := s.ExecuteScanFlowWork(ctx, finalize, workerhost.Config{})
	if err != nil || execution.Failure != nil {
		t.Fatalf("执行报告汇总失败：%v，%v", err, execution.Failure)
	}
	commit(finalize, execution.Result, execution.Next)

	raw, err := s.Store.RunReportForScan(ctx, scanID, runID)
	if err != nil {
		t.Fatal(err)
	}
	var stored struct {
		Status string `json:"status"`
		Report struct {
			Excluded []exclusion `json:"excluded"`
			Omitted  []omission  `json:"omitted_refs"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status != "completed" {
		t.Errorf("运行终态为 %q，期望 completed", stored.Status)
	}
	excluded := stored.Report.Excluded
	if len(excluded) != 2 || excluded[0].Refs[0].Path != "file1.go" || excluded[1].Refs[0].Path != "file2.go" {
		t.Errorf("应保留不同文件的同名排除项，并合并同一位置的重复项，实际 %+v", excluded)
	}
	omitted := stored.Report.Omitted
	if len(omitted) != 2 || omitted[0] != (omission{1, "file1.go", "token_budget_exceeded", "I1"}) ||
		omitted[1] != (omission{1, "file2.go", "token_budget_exceeded", "I2"}) {
		t.Errorf("应保留两个工作项各自的省略记录，实际 %+v", omitted)
	}
}
