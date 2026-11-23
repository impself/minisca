package store

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestAssembleFindingsToleranceAndSummary(t *testing.T) {
	now := time.Now().UTC()
	projID := "11111111-1111-1111-1111-111111111111"
	runs := []findingRunRow{
		{
			ScanID:       "scan-1",
			ScanGoal:     "审计 SQL 注入",
			ProjectID:    &projID,
			ProjectName:  "订单系统",
			RunID:        "run-1",
			RunStartedAt: now,
			RunStatus:    "completed",
			ReportJSON: json.RawMessage(`{
				"candidates": [
					{
						"title": "拼接 SQL",
						"location": {"path": "db.py", "start": 10, "end": 14},
						"description": "字符串拼接 SQL",
						"poc": "1' OR '1'='1",
						"verification": "未运行验证",
						"impact": "泄露订单数据",
						"refs": [{"path": "db.py", "start": 10, "end": 14, "evidence_id": "ev-1"}],
						"verification_review": {"status": "confirmed_both", "reason": "双方均确认无参数化"}
					},
					{
						"title": "旧报告缺 review",
						"location": {"path": "legacy.go"},
						"start": 22,
						"end": 25,
						"description": "缺少上下文",
						"refs": []
					}
				]
			}`),
		},
		{
			ScanID:       "scan-2",
			ScanGoal:     "",
			ProjectID:    nil,
			ProjectName:  "",
			RunID:        "run-2",
			RunStartedAt: now.Add(-time.Hour),
			RunStatus:    "completed",
			ReportJSON: json.RawMessage(`{
				"candidates": [
					{
						"title": "命令执行分歧",
						"location": {"path": "cli.py", "start": 5, "end": 8},
						"description": "存在白名单校验",
						"verification_review": {"status": "disputed", "reason": "独立复核发现已做 shlex 限制"}
					}
				]
			}`),
		},
	}
	anns := map[annotationKey]annotationVal{
		{RunID: "run-1", ItemIndex: 0}: {Verdict: "confirmed", Note: "需紧急修复"},
	}

	// 即使只筛 confirmed，Summary 仍反映当前作用域下全部 3 条候选的计数。
	res := assembleFindings(runs, anns, FindingsFilter{Verdict: "confirmed"})
	if res.Summary.Total != 3 || res.Summary.Confirmed != 1 || res.Summary.Pending != 2 {
		t.Fatalf("summary verdict mismatch: %+v", res.Summary)
	}
	if res.Summary.ConfirmedBoth != 1 || res.Summary.Disputed != 1 || res.Summary.Unverified != 1 {
		t.Fatalf("summary review mismatch: %+v", res.Summary)
	}
	if len(res.Findings) != 1 {
		t.Fatalf("want 1 filtered finding, got %d", len(res.Findings))
	}
	item := res.Findings[0]
	if item.Location != "db.py:10-14" || !item.HasEvidence || item.Note != "需紧急修复" || item.ProjectName != "订单系统" {
		t.Fatalf("unexpected finding item: %+v", item)
	}

	// 兼容旧格式顶层 start/end、缺失 verification_review 归一为 unverified、无项目归为个人会话。
	unverifiedRes := assembleFindings(runs, anns, FindingsFilter{ReviewStatus: "unverified", Query: "legacy"})
	if len(unverifiedRes.Findings) != 1 || unverifiedRes.Findings[0].Location != "legacy.go:22-25" || unverifiedRes.Findings[0].HasEvidence {
		t.Fatalf("legacy tolerance failed: %+v", unverifiedRes.Findings)
	}
	disputedRes := assembleFindings(runs, anns, FindingsFilter{ReviewStatus: "disputed"})
	if len(disputedRes.Findings) != 1 || disputedRes.Findings[0].ProjectName != "个人会话" {
		t.Fatalf("personal disputed finding mismatch: %+v", disputedRes.Findings)
	}
}

func TestFindingsUsageAndTaskSummaryIntegration(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	st := &Store{pool: pool}
	ctx := context.Background()

	proj, err := st.CreateProject(ctx, ProjectInput{Name: "支付核心", Description: ""})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	// 任务 1：绑定项目，有两次完成运行；最近一次有 2 条候选且人工已判定 1 条。
	t1, err := st.CreateTask(ctx, TaskInput{Goal: "支付回调验签"})
	if err != nil {
		t.Fatalf("CreateTask t1: %v", err)
	}
	if err := st.SetTaskProject(ctx, t1.ID, &proj.ID); err != nil {
		t.Fatalf("SetTaskProject: %v", err)
	}
	if err := st.MarkTaskReady(ctx, t1.ID, "data/tasks/t1/source", "d1", 2); err != nil {
		t.Fatalf("MarkTaskReady t1: %v", err)
	}
	r1, err := st.StartReview(ctx, t1.ID, "d1", "glm-5-flash", "", "", RunIdempotency{})
	if err != nil {
		t.Fatalf("StartReview r1: %v", err)
	}
	rep1 := []byte(`{"format_version":"1","stop_reason":"model_concluded","candidates":[{"title":"历史误报","location":{"path":"a.go","start":1,"end":2},"description":"x","refs":[]}]}`)
	if _, err := st.FinishRunReport(ctx, r1, "completed", rep1, nil); err != nil {
		t.Fatalf("FinishRunReport r1: %v", err)
	}

	r2, err := st.StartReview(ctx, t1.ID, "d1", "glm-5-flash", "重点查重放", r1, RunIdempotency{})
	if err != nil {
		t.Fatalf("StartReview r2: %v", err)
	}
	rep2 := []byte(`{"format_version":"1","stop_reason":"model_concluded","candidates":[
		{"title":"未校签名","location":{"path":"pay.go","start":12,"end":18},"description":"x","refs":[],"verification_review":{"status":"confirmed_both","reason":"ok"}},
		{"title":"重放窗口","location":{"path":"pay.go","start":30,"end":40},"description":"y","refs":[],"verification_review":{"status":"disputed","reason":"有nonce"}}
	]}`)
	if _, err := st.FinishRunReport(ctx, r2, "completed", rep2, nil); err != nil {
		t.Fatalf("FinishRunReport r2: %v", err)
	}
	if err := st.UpsertAnnotation(ctx, t1.ID, r2, Annotation{Kind: "candidate", Index: 0, Verdict: "confirmed", Note: "实锤"}); err != nil {
		t.Fatalf("UpsertAnnotation: %v", err)
	}

	// 任务 2：个人会话，一次已完成（report={} 无 candidates）+ 一次正在运行。
	t2, err := st.CreateTask(ctx, TaskInput{Goal: "临时分析"})
	if err != nil {
		t.Fatalf("CreateTask t2: %v", err)
	}
	if err := st.MarkTaskReady(ctx, t2.ID, "data/tasks/t2/source", "d2", 1); err != nil {
		t.Fatalf("MarkTaskReady t2: %v", err)
	}
	r3, err := st.StartReview(ctx, t2.ID, "d2", "glm-5-flash", "", "", RunIdempotency{})
	if err != nil {
		t.Fatalf("StartReview r3: %v", err)
	}
	if _, err := st.FinishRunReport(ctx, r3, "completed", []byte(`{}`), nil); err != nil {
		t.Fatalf("FinishRunReport r3: %v", err)
	}
	if _, err := st.StartReview(ctx, t2.ID, "d2", "glm-5-flash", "二轮", r3, RunIdempotency{}); err != nil {
		t.Fatalf("StartReview r4: %v", err)
	}

	// 1. ListTasksPage 侧栏摘要字段检查。
	page, total, err := st.ListTasksPage(ctx, 20, 0, "")
	if err != nil || total != 2 || len(page) != 2 {
		t.Fatalf("ListTasksPage mismatch: total=%d len=%d err=%v", total, len(page), err)
	}
	byID := map[string]Task{}
	for _, tk := range page {
		byID[tk.ID] = tk
	}
	if byID[t1.ID].PendingVerdictCount != 1 || byID[t1.ID].HasRunningRun {
		t.Fatalf("t1 summary unexpected: %+v", byID[t1.ID])
	}
	if !byID[t2.ID].HasRunningRun || byID[t2.ID].PendingVerdictCount != 0 {
		t.Fatalf("t2 summary unexpected: %+v", byID[t2.ID])
	}

	// 2. ListFindings latest vs all。
	latest, err := st.ListFindings(ctx, FindingsFilter{Scope: "latest", ProjectID: proj.ID})
	if err != nil {
		t.Fatalf("ListFindings latest: %v", err)
	}
	if latest.Summary.Total != 2 || latest.Summary.Confirmed != 1 || latest.Summary.Pending != 1 || latest.Summary.Disputed != 1 {
		t.Fatalf("latest summary unexpected: %+v", latest.Summary)
	}
	allRuns, err := st.ListFindings(ctx, FindingsFilter{Scope: "all"})
	if err != nil {
		t.Fatalf("ListFindings all: %v", err)
	}
	if allRuns.Summary.Total != 3 {
		t.Fatalf("want 3 total candidates across all runs, got %+v", allRuns.Summary)
	}

	// 3. UsageOverviewStats + 删除会话保留账本。
	tDel, err := st.CreateTask(ctx, TaskInput{Goal: "将被删除会话"})
	if err != nil {
		t.Fatalf("CreateTask tDel: %v", err)
	}
	if err := st.MarkTaskReady(ctx, tDel.ID, "data/tasks/del/source", "ddel", 1); err != nil {
		t.Fatalf("MarkTaskReady tDel: %v", err)
	}
	rDel, err := st.StartReview(ctx, tDel.ID, "ddel", "glm-del", "", "", RunIdempotency{})
	if err != nil {
		t.Fatalf("StartReview rDel: %v", err)
	}
	if _, err := st.FinishRunReport(ctx, rDel, "completed", rep1, nil); err != nil {
		t.Fatalf("FinishRunReport rDel: %v", err)
	}

	if _, err := pool.Exec(ctx,
		`INSERT INTO model_calls (scan_id, run_id, request_id, purpose, status, prompt_tokens, completion_tokens, reserved_tokens)
		 VALUES
		   ($1::uuid, $2::uuid, 'req-ok', 'investigate', 'completed', 100, 40, 0),
		   ($1::uuid, $2::uuid, 'req-unk', 'verify', 'unknown', NULL, NULL, 512),
		   ($3::uuid, $4::uuid, 'req-del', 'plan', 'completed', 60, 20, 0)`,
		t1.ID, r2, tDel.ID, rDel); err != nil {
		t.Fatalf("insert model_calls: %v", err)
	}
	if err := st.DeleteTask(ctx, tDel.ID); err != nil {
		t.Fatalf("DeleteTask tDel: %v", err)
	}

	sess, err := st.CreateAgentSession(ctx, nil)
	if err != nil {
		t.Fatalf("CreateAgentSession: %v", err)
	}
	cid, err := st.StartAgentCall(ctx, sess.ID, "hello", "agent-req-1")
	if err != nil {
		t.Fatalf("StartAgentCall: %v", err)
	}
	if _, err := st.FinishAgentCall(ctx, cid, "completed", "", "", ptrInt(12), ptrInt(8)); err != nil {
		t.Fatalf("FinishAgentCall: %v", err)
	}

	usage, err := st.UsageOverviewStats(ctx)
	if err != nil {
		t.Fatalf("UsageOverviewStats: %v", err)
	}
	if usage.Summary.TotalCalls != 3 || usage.Summary.CompletedCalls != 2 || usage.Summary.UnknownCalls != 1 ||
		usage.Summary.TotalTokens != 220 || usage.Summary.ReservedTokens != 512 ||
		usage.Summary.AgentCalls != 1 || usage.Summary.AgentTotalTokens != 20 {
		t.Fatalf("usage summary unexpected: %+v", usage.Summary)
	}
	if len(usage.RecentAnomalies) != 1 || usage.RecentAnomalies[0].Status != "unknown" || usage.RecentAnomalies[0].ReservedTokens != 512 {
		t.Fatalf("usage anomalies unexpected: %+v", usage.RecentAnomalies)
	}
}
