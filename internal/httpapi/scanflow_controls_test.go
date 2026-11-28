package httpapi

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workerhost"
)

func TestScanFlowControls(t *testing.T) {
	router, svc := newTestRouter(t)
	ctx := t.Context()
	archive := writeSourceZip(t, "main.go", "package main\nfunc main() {}\n")
	imported, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "暂停与恢复源码读取诊断"})
	if err != nil {
		t.Fatal(err)
	}
	scanID := imported.Task.ID
	runID, err := svc.StartSourceProbe(ctx, scanID)
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(svc.Store.Pool())
	pool := svc.Store.Pool()
	workID := func(kind string, generation int) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `SELECT id::text FROM work_items WHERE run_id = $1::uuid
			AND kind = $2 AND generation = $3`, runID, kind, generation).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	claim := func(kind string, generation int) scanflow.Lease {
		t.Helper()
		lease, err := flow.Claim(ctx, workID(kind, generation), generation, "controls-test", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	execute := func(lease scanflow.Lease, config workerhost.Config) {
		t.Helper()
		result, err := svc.ExecuteSourceCheck(ctx, lease, config)
		if err != nil || result.Failure != nil {
			t.Fatalf("%s 执行失败：%v, %v", lease.Kind, err, result.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, result.Result, result.Next); err != nil {
			t.Fatal(err)
		}
	}
	control := func(action string, generation, code int) store.ScanFlowControl {
		t.Helper()
		body := fmt.Sprintf(`{"run_id":%q,"action":%q,"generation":%d}`, runID, action, generation)
		req := httptest.NewRequest(http.MethodPost, "/api/scans/"+scanID+"/controls", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s 代次 %d：期望 HTTP %d，实际 %d %s", action, generation, code, w.Code, w.Body.String())
		}
		var state store.ScanFlowControl
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
				t.Fatal(err)
			}
			if state.RunID != runID {
				t.Fatalf("控制接口返回错误的运行编号：%+v", state)
			}
		}
		return state
	}

	execute(claim("plan", 1), workerhost.Config{})
	execute(claim("investigate", 1), workerhost.Config{})
	oldVerify := claim("verify", 1)
	control("pause", 0, http.StatusBadRequest)
	control("resume", 1, http.StatusConflict)
	paused := control("pause", 1, http.StatusOK)
	if paused.Status != "paused" || paused.ControlState != "paused" || paused.Generation != 1 ||
		control("pause", 1, http.StatusOK) != paused {
		t.Fatalf("暂停及重复响应不一致：%+v", paused)
	}
	if _, err := flow.Claim(ctx, oldVerify.WorkID, 1, "controls-test", time.Minute); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Fatalf("暂停后不能领取：%v", err)
	}
	if err := flow.Renew(ctx, oldVerify, time.Minute); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("暂停后不能续租：%v", err)
	}
	if _, _, err := flow.CommitEffect(ctx, oldVerify, "work:"+oldVerify.WorkID, []byte(`{}`), nil); !errors.Is(err, scanflow.ErrStaleLeaseToken) {
		t.Fatalf("暂停后不能首次提交旧领取结果：%v", err)
	}

	resumed := control("resume", 1, http.StatusOK)
	if resumed.Status != "running" || resumed.ControlState != "active" || resumed.Generation != 2 ||
		control("resume", 1, http.StatusOK) != resumed {
		t.Fatalf("恢复及重复响应不一致：%+v", resumed)
	}
	var detail scanDetail
	body := getJSON(t, router, "/api/scans/"+scanID, http.StatusOK)
	if err := json.Unmarshal([]byte(body), &detail); err != nil || len(detail.Runs) != 1 ||
		detail.Runs[0].Generation != 2 || detail.Runs[0].ControlState != "active" {
		t.Fatalf("会话详情应返回当前代次和控制状态：%+v, %v", detail.Runs, err)
	}
	if len(detail.Runs[0].WorkItems) != 4 ||
		detail.Runs[0].WorkItems[0].Kind != "plan" || detail.Runs[0].WorkItems[0].Status != "succeeded" ||
		detail.Runs[0].WorkItems[1].Kind != "investigate" || detail.Runs[0].WorkItems[1].Status != "succeeded" ||
		detail.Runs[0].WorkItems[2].Kind != "verify" || detail.Runs[0].WorkItems[2].Status != "ready" ||
		detail.Runs[0].WorkItems[3].Kind != "finalize" || detail.Runs[0].WorkItems[3].Status != "waiting_deps" {
		t.Fatalf("会话详情应按阶段顺序返回当前代次工作项：%+v", detail.Runs[0].WorkItems)
	}
	control("pause", 1, http.StatusConflict)
	control("cancel", 1, http.StatusConflict)
	if _, err := flow.Claim(ctx, oldVerify.WorkID, 1, "controls-test", time.Minute); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Fatalf("恢复后不能领取旧代次：%v", err)
	}
	var inherited, pending, readyEvents, pauseEvents, resumeEvents int
	if err := pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM work_items new JOIN work_items old USING (run_id, work_key)
		 WHERE new.run_id = $1::uuid AND new.generation = 2 AND old.generation = 1
		   AND new.status = 'succeeded' AND old.status = 'succeeded' AND new.result = old.result),
		(SELECT pending_deps FROM work_items WHERE run_id = $1::uuid AND generation = 2 AND kind = 'finalize'),
		(SELECT count(*) FROM outbox_events WHERE run_id = $1::uuid AND generation = 2 AND topic = 'work.ready'),
		(SELECT count(*) FROM scan_events WHERE payload->>'run_id' = $1::text AND type = 'run.paused'),
		(SELECT count(*) FROM scan_events WHERE payload->>'run_id' = $1::text AND type = 'run.resumed')`,
		runID).Scan(&inherited, &pending, &readyEvents, &pauseEvents, &resumeEvents); err != nil {
		t.Fatal(err)
	}
	if inherited != 2 || pending != 1 || readyEvents != 1 || pauseEvents != 1 || resumeEvents != 1 {
		t.Fatalf("恢复状态不符：继承结果 %d，汇总依赖 %d，派发 %d，暂停 %d，恢复 %d",
			inherited, pending, readyEvents, pauseEvents, resumeEvents)
	}

	python := "../../agent/.venv/bin/python"
	if runtime.GOOS == "windows" {
		python = "../../agent/.venv/Scripts/python.exe"
	}
	python, err = filepath.Abs(python)
	if err != nil {
		t.Fatal(err)
	}
	verify := claim("verify", 2)
	if verify.Attempt != oldVerify.Attempt || verify.WorkID == oldVerify.WorkID {
		t.Fatalf("恢复应使用新工作项，保留本次重试机会：%+v", verify)
	}
	execute(verify, workerhost.Config{
		PythonPath: python, WorkDir: t.TempDir(), StartTimeout: 10 * time.Second, RequestTimeout: 25 * time.Second,
	})
	execute(claim("finalize", 2), workerhost.Config{})
	done, err := svc.Store.GetRun(ctx, scanID, runID)
	if err != nil || done.Status != "completed" || done.ControlState != "active" ||
		!strings.Contains(string(done.Report), "source_read") {
		t.Fatalf("恢复后应完成源码读取诊断：%+v, %v", done, err)
	}
	control("cancel", 2, http.StatusConflict)

	runID, err = svc.StartSourceProbe(ctx, scanID)
	if err != nil {
		t.Fatal(err)
	}
	oldPlan := workID("plan", 1)
	control("pause", 1, http.StatusOK)
	if _, err := flow.Claim(ctx, oldPlan, 1, "controls-test", time.Minute); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Fatalf("暂停期间未领取的工作项也不能领取：%v", err)
	}
	blockingRun, err := svc.StartSourceProbe(ctx, scanID)
	if err != nil {
		t.Fatal(err)
	}
	control("resume", 1, http.StatusConflict)
	// 恢复事务遇到进行中的运行时，代次和新工作项都不能部分提交。
	var nextItems int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM work_items WHERE run_id = $1::uuid
		AND generation > 1`, runID).Scan(&nextItems); err != nil || nextItems != 0 {
		t.Fatalf("恢复冲突不应写入新代次工作项：%d, %v", nextItems, err)
	}
	cancelled := control("cancel", 1, http.StatusOK)
	if cancelled.Status != "failed" || cancelled.ControlState != "cancelled" ||
		control("cancel", 1, http.StatusOK) != cancelled {
		t.Fatalf("取消及重复响应不一致：%+v", cancelled)
	}
	if _, err := flow.Claim(ctx, oldPlan, 1, "controls-test", time.Minute); !errors.Is(err, scanflow.ErrNotClaimable) {
		t.Fatalf("取消后不能领取：%v", err)
	}
	var finished int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM scan_events
		WHERE payload->>'run_id' = $1 AND type = 'run.finished'`, runID).Scan(&finished); err != nil || finished != 1 {
		t.Fatalf("取消只允许一个终态事件：%d, %v", finished, err)
	}
	runID = blockingRun
	control("cancel", 1, http.StatusOK)
}
