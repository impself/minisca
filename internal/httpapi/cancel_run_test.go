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
	runID, err := svc.Store.StartReviewWithBudget(ctx, imported.Task.ID, *imported.Task.SourceDigest,
		"test-model", "", "", "中止测试", "", 0, 0, store.RunIdempotency{})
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
	if run.Status != "failed" {
		t.Fatalf("期望运行状态变为 failed，实际 %q", run.Status)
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
