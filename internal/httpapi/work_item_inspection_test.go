package httpapi

import (
	"encoding/json/v2"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workerhost"
)

func TestWorkItemInspection(t *testing.T) {
	r, svc := newTestRouter(t)
	t.Chdir("../..")
	ctx := t.Context()
	archive := writeSourceZip(t, "sample.go", "package example\n\nfunc Greeting() string { return \"hello\" }\n")
	task, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "核对工作项读取证据"})
	if err != nil {
		t.Fatal(err)
	}
	scanID := task.Task.ID
	runID, err := svc.StartSourceProbe(ctx, scanID)
	if err != nil {
		t.Fatal(err)
	}
	scanPath := "/api/scans/" + scanID
	workPath := scanPath + "/runs/" + runID + "/work-items/"
	readRun := func() runItem {
		t.Helper()
		body := getJSON(t, r, scanPath, http.StatusOK)
		var out scanDetail
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Runs) != 1 || out.Runs[0].ID != runID {
			t.Fatalf("会话应返回本次运行：%s", body)
		}
		return out.Runs[0]
	}
	readWork := func(id string) (workItemView, []store.WorkItemEvidence) {
		t.Helper()
		body := getJSON(t, r, workPath+id, http.StatusOK)
		var out struct {
			WorkItem   workItemView             `json:"work_item"`
			Evidence   []store.WorkItemEvidence `json:"evidence"`
			ModelCalls []store.WorkItemCall     `json:"model_calls"`
		}
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err)
		}
		if out.WorkItem.ID != id || !strings.Contains(body, `"model_calls":[]`) || len(out.ModelCalls) != 0 {
			t.Fatalf("源码读取诊断只能返回本节点且没有模型记录：%s", body)
		}
		return out.WorkItem, out.Evidence
	}
	find := func(run runItem, kind string) workItemView {
		t.Helper()
		for _, item := range run.WorkItems {
			if item.Kind == kind {
				return item
			}
		}
		t.Fatalf("代次 %d 缺少 %s 工作项：%+v", run.Generation, kind, run.WorkItems)
		return workItemView{}
	}
	flow := scanflow.New(svc.Store.Pool())
	claim := func(w workItemView) scanflow.Lease {
		t.Helper()
		lease, err := flow.Claim(ctx, w.ID, w.Generation, "inspect-test-worker", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	python, err := filepath.Abs(app.DefaultPythonPath())
	if err != nil {
		t.Fatal(err)
	}
	config := workerhost.Config{PythonPath: python, WorkDir: t.TempDir(), StartTimeout: 10 * time.Second, RequestTimeout: 25 * time.Second}
	complete := func(lease scanflow.Lease) {
		t.Helper()
		out, err := svc.ExecuteSourceCheck(ctx, lease, config)
		if err != nil || out.Failure != nil {
			t.Fatalf("执行 %s：%v，%v", lease.Kind, err, out.Failure)
		}
		if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, out.Result, out.Next); err != nil {
			t.Fatal(err)
		}
	}

	initial := readRun()
	plan := find(initial, "plan")
	if plan.Status != "ready" || len(initial.WorkEdges) != 0 || plan.StartedAt != nil || plan.FinishedAt != nil || plan.DurationMS != nil {
		t.Fatalf("待领取项应无时间，计划阶段尚无依赖边：%+v，%+v", plan, initial.WorkEdges)
	}
	body := getJSON(t, r, workPath+plan.ID, http.StatusOK)
	for _, field := range []string{`"started_at"`, `"finished_at"`, `"duration_ms"`} {
		if strings.Contains(body, field) {
			t.Fatalf("未知的时间字段 %s 应省略：%s", field, body)
		}
	}
	first := claim(plan)
	running, _ := readWork(plan.ID)
	if running.Status != "running" || running.StartedAt == nil || running.FinishedAt != nil || running.DurationMS != nil {
		t.Fatalf("运行项应只有开始时间：%+v", running)
	}
	if err := flow.Fail(ctx, first, "测试重试的临时错误", nil); err != nil {
		t.Fatal(err)
	}
	waiting, _ := readWork(plan.ID)
	if waiting.Status != "ready" || !reflect.DeepEqual(waiting.StartedAt, running.StartedAt) || waiting.FinishedAt != nil {
		t.Fatalf("等待重试应保留首次领取时间：%+v", waiting)
	}
	complete(claim(plan))
	finished, _ := readWork(plan.ID)
	if finished.Status != "succeeded" || finished.Attempt != 2 || !reflect.DeepEqual(finished.StartedAt, running.StartedAt) ||
		finished.FinishedAt == nil || finished.DurationMS == nil || *finished.DurationMS != finished.FinishedAt.Sub(*finished.StartedAt).Milliseconds() {
		t.Fatalf("结束时间和耗时应来自实际执行：%+v", finished)
	}

	investigate := find(readRun(), "investigate")
	complete(claim(investigate))
	expanded := readRun()
	verify, finalize := find(expanded, "verify"), find(expanded, "finalize")
	wantEdges := map[store.WorkEdge]bool{
		{UpstreamID: investigate.ID, DownstreamID: finalize.ID}: true,
		{UpstreamID: verify.ID, DownstreamID: finalize.ID}:      true,
	}
	if len(expanded.WorkEdges) != len(wantEdges) {
		t.Fatalf("依赖边数量与真实调度不符：%+v", expanded.WorkEdges)
	}
	for _, edge := range expanded.WorkEdges {
		if !wantEdges[edge] {
			t.Fatalf("发现意外依赖边：%+v", edge)
		}
		delete(wantEdges, edge)
	}
	complete(claim(verify))
	read, evidence := readWork(verify.ID)
	_, otherEvidence := readWork(investigate.ID)
	if read.EvidenceCount != 1 || read.CallCount != 0 || read.TotalTokens != 0 || len(otherEvidence) != 0 ||
		len(evidence) != 1 || evidence[0].Path != "sample.go" || evidence[0].Start != 1 || evidence[0].End != 1 ||
		evidence[0].Role != "verifier" || evidence[0].EvidenceID == "" || len(evidence[0].ContentSHA256) != 64 {
		t.Fatalf("证据应归入实际读取源码的节点：%+v，%+v；调查项证据：%+v", read, evidence, otherEvidence)
	}
	if listed := find(readRun(), "verify"); !reflect.DeepEqual(listed, read) {
		t.Fatalf("节点详情与会话统计不一致：%+v，%+v", listed, read)
	}
	const otherID = "00000000-0000-4000-8000-000000000001"
	getJSON(t, r, workPath+"invalid", http.StatusBadRequest)
	getJSON(t, r, "/api/scans/"+otherID+"/runs/"+runID+"/work-items/"+verify.ID, http.StatusNotFound)
	getJSON(t, r, scanPath+"/runs/"+otherID+"/work-items/"+verify.ID, http.StatusNotFound)

	for _, action := range []string{"pause", "resume"} {
		if _, err := svc.Store.ControlScanFlow(ctx, scanID, runID, action, 1); err != nil {
			t.Fatal(err)
		}
	}
	resumed := readRun()
	resumedVerify, resumedFinalize := find(resumed, "verify"), find(resumed, "finalize")
	getJSON(t, r, workPath+verify.ID, http.StatusNotFound)
	_, resumedEvidence := readWork(resumedVerify.ID)
	if resumed.Generation != 2 || resumedVerify.ID == verify.ID || resumedFinalize.ID == finalize.ID ||
		!reflect.DeepEqual(resumedVerify.StartedAt, read.StartedAt) || !reflect.DeepEqual(resumedVerify.FinishedAt, read.FinishedAt) ||
		!reflect.DeepEqual(resumedVerify.OwnerID, read.OwnerID) || !reflect.DeepEqual(resumedEvidence, evidence) ||
		resumedFinalize.StartedAt != nil || resumedFinalize.FinishedAt != nil || resumedFinalize.DurationMS != nil {
		t.Fatalf("恢复应沿用已完成结果，并重新计时未完成节点：%+v，%+v，%+v", resumedVerify, resumedFinalize, resumedEvidence)
	}
	if len(resumed.WorkEdges) != 2 {
		t.Fatalf("恢复后依赖边数量不符：%+v", resumed.WorkEdges)
	}
	for _, edge := range resumed.WorkEdges {
		if edge.DownstreamID != resumedFinalize.ID ||
			(edge.UpstreamID != resumedVerify.ID && edge.UpstreamID != find(resumed, "investigate").ID) {
			t.Fatalf("依赖边应只使用当前代次编号：%+v", edge)
		}
	}
	if _, err := svc.Store.ControlScanFlow(ctx, scanID, runID, "cancel", 2); err != nil {
		t.Fatal(err)
	}
	cancelled, _ := readWork(resumedFinalize.ID)
	if cancelled.Status != "cancelled" || cancelled.FinishedAt == nil || cancelled.StartedAt != nil || cancelled.DurationMS != nil {
		t.Fatalf("取消未领取节点应只有结束时间：%+v", cancelled)
	}
	var calls int
	if err := svc.Store.Pool().QueryRow(ctx, "SELECT count(*) FROM model_calls").Scan(&calls); err != nil || calls != 0 {
		t.Fatalf("只读接口和诊断不得新增模型请求：%d，%v", calls, err)
	}
	t.Logf("两次领取、恢复和取消已核对；当前代次 %d，依赖边 %d，源码证据 %d，模型请求 %d", resumed.Generation, len(resumed.WorkEdges), len(evidence), calls)
}
