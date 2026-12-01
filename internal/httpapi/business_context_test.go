package httpapi

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

func TestBusinessFollowUpIntegration(t *testing.T) {
	t.Chdir("../..")
	router, svc := newTestRouter(t)
	ctx := t.Context()
	imported, err := svc.ImportTask(ctx, writeSourceZip(t, "status.go", "package status\n"), app.ScanInput{Goal: "核对状态显示"})
	if err != nil {
		t.Fatal(err)
	}
	taskID, digest := imported.Task.ID, *imported.Task.SourceDigest
	post := func(url, key, payload string, status int) string {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s: HTTP %d, want %d: %s", url, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	const ruleInput = `{"rules":["  已关闭订单显示为归档。  ","退回单保留原编号。"]}`
	const request = `{"focus":"查看显示规则","business_context":` + ruleInput + `}`
	endpoint := "/api/scans/" + taskID + "/runs"
	for _, invalid := range []string{`null`, `{}`, `{"rules":[]}`, `{"rules":["   "]}`,
		`{"rules":[1]}`, `{"rules":["\u0000"]}`, `{"rules":["` + strings.Repeat("甲", 4001) + `"]}`} {
		body := post(endpoint, "invalid", `{"business_context":`+invalid+`}`, 400)
		if !strings.Contains(body, "invalid_business_context") {
			t.Fatal(body)
		}
	}
	if !strings.Contains(post(endpoint, "before-technical", request, 409), "technical_review_required") {
		t.Fatal("缺少已完成技术审查时须拒绝")
	}

	technical, err := svc.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{
		TaskID: taskID, SnapshotDigest: digest, Model: "test", MaxCalls: 20, MaxTokens: 100000,
	})
	if err != nil {
		t.Fatal(err)
	}
	const technicalReport = `{"format_version":"2","stop_reason":"model_concluded","candidates":[],"excluded":[],"open_items":[]}`
	if _, err := svc.Store.FinishRunReport(ctx, technical, "completed", []byte(technicalReport), nil); err != nil {
		t.Fatal(err)
	}
	technicalPath := endpoint + "/" + technical + "/report.json"
	original := getJSON(t, router, technicalPath, 200)

	body := post(endpoint, "rules-1", request, 202)
	runID := jsonField(t, body, "run_id")
	retry := post(endpoint, "rules-1", request, 202)
	if jsonField(t, retry, "run_id") != runID || !strings.Contains(retry, `"reused":true`) {
		t.Fatal(retry)
	}
	post(endpoint, "rules-1", `{"focus":"查看显示规则","business_context":{"rules":["退回单保留原编号。","  已关闭订单显示为归档。  "]}}`, 409)
	post(endpoint, "rules-1", `{"focus":"查看显示规则","business_context":{"rules":["已关闭订单显示为普通。"]}}`, 409)
	post(endpoint, "rules-1", `{"focus":"查看显示规则"}`, 409)
	awaitCheckpoint := func(id string, generation int) store.Run {
		t.Helper()
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			run, err := svc.Store.GetRun(ctx, taskID, id)
			if err != nil {
				t.Fatal(err)
			}
			if run.Status != "running" && run.Generation == generation {
				cp, err := svc.Store.LatestCheckpoint(ctx, taskID, id)
				if err != nil {
					t.Fatal(err)
				}
				var state struct {
					RulesDigest string `json:"business_context_sha256"`
					Goal        string `json:"goal"`
				}
				if err := json.Unmarshal(cp.State, &state); err != nil {
					t.Fatal(err)
				}
				if run.BusinessContext == nil || state.RulesDigest != run.BusinessContext.SHA256 ||
					strings.Contains(state.Goal, "已关闭订单显示") {
					t.Fatalf("规则没有与普通目标分开保存：checkpoint=%+v, context=%+v", state, run.BusinessContext)
				}
				return run
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("真实 WorkerHost 未提交终态及检查点")
		return store.Run{}
	}
	run := awaitCheckpoint(runID, 1)
	if run.MaxCalls != 0 || run.MaxTokens != 0 {
		t.Fatalf("业务续审未设置预算时应不设上限：调用=%d，Token=%d", run.MaxCalls, run.MaxTokens)
	}
	rules := run.BusinessContext.Rules
	if len(rules) != 2 || rules[0] != (store.BusinessRule{ID: "R1", Text: "  已关闭订单显示为归档。  "}) ||
		rules[1] != (store.BusinessRule{ID: "R2", Text: "退回单保留原编号。"}) {
		t.Fatalf("规则原文或顺序不符：%+v", rules)
	}
	var export struct {
		Run struct {
			Parent  string                `json:"parent_run_id"`
			Context store.BusinessContext `json:"business_context"`
		} `json:"run"`
	}
	raw := getJSON(t, router, endpoint+"/"+runID+"/report.json", 200)
	if err := json.Unmarshal([]byte(raw), &export); err != nil {
		t.Fatal(err)
	}
	if export.Run.Parent != technical || export.Run.Context.SHA256 != run.BusinessContext.SHA256 {
		t.Fatalf("导出未保留父运行和规则版本：%+v", export)
	}
	if page := getJSON(t, router, "/api/scans/"+taskID, 200); !strings.Contains(page, run.BusinessContext.SHA256) {
		t.Fatal("会话运行详情未返回规则")
	}

	changed, err := app.ParseBusinessContext([]byte(`{"rules":["已关闭订单显示为普通。"]}`))
	if err != nil {
		t.Fatal(err)
	}
	second, err := svc.CreateFollowUpRun(ctx, taskID, app.FollowUpInput{BusinessContext: changed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.SaveCheckpoint(ctx, store.Checkpoint{
		ScanID: taskID, RunID: second.ID, Version: "2", State: []byte(`{"stage":"planner","business_context_sha256":"earlier"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.PauseRunReport(ctx, second.ID, "user_paused", []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	post(endpoint+"/"+second.ID+"/resume", "", `{"keep_budget":true}`, 202)
	resumed := awaitCheckpoint(second.ID, 2)
	if resumed.BusinessContext.SHA256 != changed.SHA256 || resumed.BusinessContext.SHA256 == run.BusinessContext.SHA256 {
		t.Fatal("修改后的规则或恢复时读取的规则版本不符")
	}
	if got := getJSON(t, router, technicalPath, 200); got != original {
		t.Fatal("原技术报告发生变化")
	}
	var sent int
	if err := svc.Store.Pool().QueryRow(ctx, `SELECT count(*) FROM model_calls WHERE scan_id=$1 AND status IN ('sent','completed','unknown')`, taskID).Scan(&sent); err != nil || sent != 0 {
		t.Fatalf("本轮仅验证运行与材料，供应商调用数=%d，错误=%v", sent, err)
	}
	t.Logf("会话=%s，技术运行=%s，业务运行=%s，恢复运行=%s，供应商调用=0", taskID, technical, runID, second.ID)
}
