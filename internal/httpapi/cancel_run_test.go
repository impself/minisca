package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

func TestCancelRunningRun(t *testing.T) {
	r, svc := newTestRouter(t)
	ctx := t.Context()

	archive := writeSourceZip(t, "main.go", "package main\nfunc main() {}\n")
	imported, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "中止测试"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{TaskID: imported.Task.ID, SnapshotDigest: *imported.Task.SourceDigest,
		Model: "test-model", ComposedGoal: "中止测试"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. 正在运行的审查可以手动中止，返回 200 并落为 failed。
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/scans/"+imported.Task.ID+"/runs/"+runID+"/cancel", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("中止运行失败: %d %s", w.Code, w.Body.String())
	}
	run, err := svc.Store.GetRun(ctx, imported.Task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "failed" || run.ControlState != "cancelled" {
		t.Fatalf("取消后的状态不符：%+v", run)
	}
	var finishedCount int
	var eventStatus, eventControl string
	if err := svc.Store.Pool().QueryRow(ctx,
		`SELECT count(*), COALESCE(MAX(payload->>'status'), ''), COALESCE(MAX(payload->>'control_state'), '')
		 FROM scan_events WHERE scan_id=$1::uuid AND type='run.finished' AND payload->>'run_id'=$2`,
		imported.Task.ID, runID,
	).Scan(&finishedCount, &eventStatus, &eventControl); err != nil {
		t.Fatal(err)
	}
	if finishedCount != 1 || eventStatus != "failed" || eventControl != "cancelled" {
		t.Fatalf("本地取消应生成唯一带 control_state=cancelled 的终态事件：count=%d status=%q control_state=%q",
			finishedCount, eventStatus, eventControl)
	}

	// 2. 再次中止已结束的运行应返回 409 run_not_running。
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/scans/"+imported.Task.ID+"/runs/"+runID+"/cancel", strings.NewReader(`{}`))
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict || !strings.Contains(w2.Body.String(), "run_not_running") {
		t.Fatalf("重复中止应返回 409 run_not_running: %d %s", w2.Code, w2.Body.String())
	}
}
