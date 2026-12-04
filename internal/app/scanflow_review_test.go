package app

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"uuid"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

func TestSourceReviewAssessment(t *testing.T) {
	callID := uuid.NewV7()
	for _, tc := range []struct {
		name string
		body string
		ok   bool
	}{
		{"已读行号", `"decision":"needs_review","category":"error_handling","line":11`, true},
		{"未读行号", `"decision":"needs_review","category":"error_handling","line":15`, false},
		{"额外字段", `"decision":"no_issue_in_range","category":"none","line":0,"unexpected":"value"`, false},
		{"证据不足", `"decision":"insufficient","category":"none","line":0`, true},
		{"原回复无法恢复", `"decision":"insufficient","category":"none","line":0,"reason":"prior_result_unavailable"`, true},
		{"证据不足不能写成无问题", `"decision":"no_issue_in_range","category":"none","line":0,"reason":"prior_result_unavailable"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Appendf(nil, `{"call_id":%q,%s}`, callID.String(), tc.body)
			if _, err := decodeSourceAssessment(body, 10, 12); (err == nil) != tc.ok {
				t.Fatalf("复核结果校验应为 %t，实际错误 %v", tc.ok, err)
			}
		})
	}
}

func TestSourceReviewAuthorization(t *testing.T) {
	for _, status := range []string{"unknown", "completed"} {
		t.Run(status, func(t *testing.T) {
			testSourceReviewAuthorization(t, status)
		})
	}
}

func testSourceReviewAuthorization(t *testing.T, status string) {
	t.Helper()
	s := newTestService(t)
	ctx := t.Context()
	denied := "00-denied.go"
	archive := writeProbeArchive(t, denied)
	imported, err := s.ImportTask(ctx, archive, ScanInput{Goal: "源码可靠性复核", Scope: tools.Scope{DenyRead: []string{denied}}})
	if err != nil {
		t.Fatal(err)
	}
	task := imported.Task.ID
	if _, err := s.StartSourceReview(ctx, task, []SourceReviewTarget{{Path: denied, Start: 1, End: 1}}); err == nil {
		t.Fatal("禁止读取的文件不能成为模型复核目标")
	}
	run, err := s.StartSourceReview(ctx, task, []SourceReviewTarget{{Path: "file1.go", Start: 1, End: 1}})
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(s.Store.Pool())
	claim := func(kind, owner string, generation int) scanflow.Lease {
		t.Helper()
		var id string
		err := s.Store.Pool().QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1::uuid
			AND kind = $2 AND generation = $3`, run, kind, generation).Scan(&id)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := flow.Claim(ctx, id, generation, owner, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	for _, kind := range []string{"plan", "investigate"} {
		lease := claim(kind, "worker-1", 1)
		result, err := s.ExecuteSourceCheck(ctx, lease, workerhost.Config{})
		if err != nil || result.Failure != nil {
			t.Fatalf("%s 执行失败：%v, %v", kind, err, result.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, result.Result, result.Next); err != nil {
			t.Fatal(err)
		}
	}
	first := claim("verify", "worker-1", 1)
	authorize := func(lease scanflow.Lease) (modelgate.Decision, error) {
		return s.newSourceReviewGateway(lease).authorize(ctx, task, run, "python-id", "verify", 50, "ledger-test", "")
	}
	firstCall, err := authorize(first)
	if err != nil || firstCall.CallID == "" {
		t.Fatalf("有效领取应能登记请求：%+v, %v", firstCall, err)
	}
	gate := modelgate.New(s.Store.Pool())
	if status == "completed" {
		prompt, completion := 50, 12
		err = gate.Complete(ctx, firstCall.CallID, &prompt, &completion)
	} else {
		err = gate.MarkUnknownAfterAuthorize(ctx, firstCall.CallID)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.Pool().Exec(ctx, `UPDATE work_items SET lease_until = clock_timestamp() - interval '1 second' WHERE id = $1::uuid`, first.WorkID); err != nil {
		t.Fatal(err)
	}
	if _, err := authorize(first); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("过期领取应被拒绝，实际 %v", err)
	}
	second := claim("verify", "worker-2", 1)
	if second.FencingToken <= first.FencingToken {
		t.Fatal("重新领取应递增编号")
	}
	if replay, err := authorize(second); !errors.Is(err, modelgate.ErrDuplicateRequest) || replay.CallID != firstCall.CallID {
		t.Fatalf("已有模型请求不能重复登记：%+v, %v", replay, err)
	}
	if _, err := s.Store.ControlScanFlow(ctx, task, run, "pause", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.ControlScanFlow(ctx, task, run, "resume", 1); err != nil {
		t.Fatal(err)
	}
	resumed := claim("verify", "worker-3", 2)
	if replay, err := authorize(resumed); !errors.Is(err, modelgate.ErrDuplicateRequest) || replay.CallID != firstCall.CallID {
		t.Fatalf("新代次应沿用原模型请求：%+v, %v", replay, err)
	}
	python := "../../agent/.venv/bin/python"
	if runtime.GOOS == "windows" {
		python = "../../agent/.venv/Scripts/python.exe"
	}
	python, err = filepath.Abs(python)
	if err != nil {
		t.Fatal(err)
	}
	result, err := s.ExecuteSourceCheck(ctx, resumed, workerhost.Config{
		PythonPath: python, WorkDir: t.TempDir(), StartTimeout: 10 * time.Second,
	})
	if err != nil || result.Failure != nil {
		t.Fatalf("真实 WorkerHost 应返回未获得原回复的状态：%v, %v", err, result.Failure)
	}
	var read probeRead
	if err := json.Unmarshal(result.Result, &read); err != nil {
		t.Fatal(err)
	}
	if read.Assessment == nil || read.Assessment.CallID != firstCall.CallID ||
		read.Assessment.Decision != "insufficient" || read.Assessment.Reason != "prior_result_unavailable" {
		t.Fatalf("原模型回复不可用时应记录证据不足：%+v", read.Assessment)
	}
	var calls int
	var storedStatus string
	if err := s.Store.Pool().QueryRow(ctx, `SELECT count(*), COALESCE(max(status), '') FROM model_calls
		WHERE run_id = $1::uuid`, run).Scan(&calls, &storedStatus); err != nil || calls != 1 || storedStatus != status {
		t.Fatalf("同一工作项只应保留原模型请求：%d, %s, %v", calls, storedStatus, err)
	}
	detail, err := s.Store.InspectWorkItem(ctx, task, run, resumed.WorkID)
	if err != nil {
		t.Fatal(err)
	}
	if detail.WorkItem.CallCount != 1 || len(detail.ModelCalls) != 1 || detail.ModelCalls[0].CallID != firstCall.CallID ||
		detail.ModelCalls[0].Status != status || detail.ModelCalls[0].Purpose != "verify" {
		t.Fatalf("恢复后的复核项应查询到原账本记录：%+v", detail)
	}
	call := detail.ModelCalls[0]
	if status == "completed" {
		if detail.WorkItem.TotalTokens != 62 || call.PromptTokens == nil || *call.PromptTokens != 50 ||
			call.CompletionTokens == nil || *call.CompletionTokens != 12 {
			t.Fatalf("应聚合已结算的 Token：%+v", detail)
		}
	} else if detail.WorkItem.TotalTokens != 0 || call.PromptTokens != nil || call.CompletionTokens != nil {
		t.Fatalf("未知的 Token 应保留缺失状态：%+v", detail)
	}
	runs, err := s.Store.TaskRuns(ctx, task)
	if err != nil {
		t.Fatal(err)
	}
	var matching int
	for _, item := range runs[0].WorkItems {
		if item.ID == resumed.WorkID && item.CallCount == 1 && item.TotalTokens == detail.WorkItem.TotalTokens {
			matching++
		} else if item.CallCount != 0 || item.TotalTokens != 0 {
			t.Fatalf("非所属工作项不得计入模型请求：%+v", item)
		}
	}
	if matching != 1 {
		t.Fatalf("会话统计缺少拥有模型记录的复核项：%+v", runs[0].WorkItems)
	}
	t.Logf("状态 %s，恢复后仍有 %d 条原账本记录，已知 Token 为 %d", status, detail.WorkItem.CallCount, detail.WorkItem.TotalTokens)
}
