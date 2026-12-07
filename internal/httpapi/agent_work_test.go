package httpapi

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/jackc/pgx/v5"
)

// 源码复核把读取区间数组存进工作项载荷，不是调查分工；详情接口不能因此失败。
func TestWorkItemDetailsOfSourceReviewRun(t *testing.T) {
	router, svc := newTestRouter(t)
	ctx := t.Context()
	archive := writeSourceZip(t, "catalog.go", "package catalog\n")
	scan, err := svc.ImportTask(ctx, archive, app.ScanInput{})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.StartSourceReview(ctx, scan.Task.ID, []app.SourceReviewTarget{{Path: "catalog.go", Start: 1, End: 1}})
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(svc.Store.Pool())
	runs, err := svc.Store.TaskRuns(ctx, scan.Task.ID)
	if err != nil || len(runs) != 1 || len(runs[0].WorkItems) != 1 {
		t.Fatalf("规划工作项未就绪：%v，%v", runs, err)
	}
	lease, err := flow.Claim(ctx, runs[0].WorkItems[0].ID, 1, "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	out, err := svc.ExecuteSourceCheck(ctx, lease, workerhost.Config{})
	if err != nil || out.Failure != nil {
		t.Fatalf("执行规划：%v，%v", err, out.Failure)
	}
	if _, _, err := flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, out.Result, out.Next); err != nil {
		t.Fatal(err)
	}
	runs, err = svc.Store.TaskRuns(ctx, scan.Task.ID)
	if err != nil || len(runs[0].WorkItems) != 3 {
		t.Fatalf("调查工作项未就绪：%v，%v", runs, err)
	}
	path := "/api/scans/" + scan.Task.ID + "/runs/" + runID + "/work-items/" + runs[0].WorkItems[1].ID
	if body := getJSON(t, router, path, http.StatusOK); !strings.Contains(body, `"activity":{}`) {
		t.Fatalf("读取区间不是分工数据，分工与结果应保持为空：%s", body)
	}
}

func TestAgentPlan(t *testing.T) {
	router, svc := newTestRouter(t)
	ctx := t.Context()
	archive := writeSourceZip(t, "catalog.go", "package catalog\n")
	scan, err := svc.ImportTask(ctx, archive, app.ScanInput{})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{
		TaskID: scan.Task.ID, SnapshotDigest: *scan.Task.SourceDigest, Model: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	path := "/api/scans/" + scan.Task.ID + "/runs/" + runID + "/agent-plan"
	if body := getJSON(t, router, path, http.StatusOK); !strings.Contains(body, `"assignments":[]`) {
		t.Fatalf("未保存分工时应返回空列表：%s", body)
	}
	_, err = svc.Store.SaveCheckpoint(ctx, store.Checkpoint{
		ScanID: scan.Task.ID, RunID: runID, Version: "2",
		State: []byte(`{"handoffs":[{"work_id":"W1","open_question":"检查空目录处理","scope":{"analyze":["catalog.go"]}}],"investigation":{"log":["内部记录"]}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	body := getJSON(t, router, path, http.StatusOK)
	if !strings.Contains(body, `"open_question":"检查空目录处理"`) || strings.Contains(body, `"scope"`) || strings.Contains(body, `"investigation"`) {
		t.Fatalf("应只返回已保存的任务编号与调查重点：%s", body)
	}
	getJSON(t, router, "/api/scans/"+uuid.NewV7().String()+"/runs/"+runID+"/agent-plan", http.StatusNotFound)
}

func TestScanFlowWorkItemActivity(t *testing.T) {
	router, svc := newTestRouter(t)
	ctx := t.Context()
	archive := writeSourceZip(t, "catalog.go", "package catalog\n")
	scan, err := svc.ImportTask(ctx, archive, app.ScanInput{})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.StartScanFlowReview(ctx, store.ReviewRunInput{
		TaskID: scan.Task.ID, SnapshotDigest: *scan.Task.SourceDigest, Model: "test",
	})
	if err != nil {
		t.Fatal(err)
	}
	flow := scanflow.New(svc.Store.Pool())
	runs, err := svc.Store.TaskRuns(ctx, scan.Task.ID)
	if err != nil || len(runs) != 1 || len(runs[0].WorkItems) != 1 {
		t.Fatalf("规划工作项未就绪：%v，%v", runs, err)
	}
	plan := runs[0].WorkItems[0]
	lease, err := flow.Claim(ctx, plan.ID, 1, "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	assignment := []byte(`{"work_id":"I1","open_question":"检查空目录处理"}`)
	result := []byte(`{"handoffs":[{"work_id":"I1","open_question":"检查空目录处理","scope":{"analyze":["catalog.go"]}}]}`)
	_, _, err = flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, result, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandPlan(ctx, tx, lease.Run, []scanflow.Item{{Key: "I1", Payload: assignment}})
	})
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/scans/" + scan.Task.ID + "/runs/" + runID + "/work-items/"
	planBody := getJSON(t, router, base+plan.ID, http.StatusOK)
	if !strings.Contains(planBody, `"assignments":[{"work_id":"I1","open_question":"检查空目录处理"}]`) || strings.Contains(planBody, `"scope"`) {
		t.Fatalf("规划结果未正确限制到调查分工：%s", planBody)
	}
	runs, err = svc.Store.TaskRuns(ctx, scan.Task.ID)
	if err != nil || len(runs) != 1 || len(runs[0].WorkItems) != 3 {
		t.Fatalf("调查工作项未就绪：%v，%v", runs, err)
	}
	investigate := runs[0].WorkItems[1]
	body := getJSON(t, router, base+investigate.ID, http.StatusOK)
	var detail store.WorkItemInspection
	if err := json.Unmarshal([]byte(body), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.WorkItem.Kind != "investigate" || detail.Activity.OpenQuestion != "检查空目录处理" || detail.Activity.Findings != nil {
		t.Fatalf("待执行的调查应只有分工：%+v", detail)
	}
	lease, err = flow.Claim(ctx, investigate.ID, 1, "test-worker", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	result = []byte(`{"candidates":[],"excluded":[{"title":"无需额外校验"}],"open_items":[]}`)
	_, _, err = flow.CommitEffect(ctx, lease, "work:"+lease.WorkID, result, func(ctx context.Context, tx pgx.Tx) error {
		return scanflow.ExpandInvestigate(ctx, tx, lease.Run, lease.WorkKey, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if body := getJSON(t, router, base+investigate.ID, http.StatusOK); !strings.Contains(body, `"findings":{"candidates":[],"excluded_count":1,"open_count":0}`) {
		t.Fatalf("调查未展示已保存的零候选及排除数量：%s", body)
	}
}
