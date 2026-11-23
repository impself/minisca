package app

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

func TestImportSampleIntegration(t *testing.T) {
	service := newTestService(t)
	// ImportSample 的样例目录相对仓库根解析。
	t.Chdir("../..")
	result, err := service.ImportSample(t.Context(), "dropnote", "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Task.ImportStatus != "ready" || result.FileCount == 0 {
		t.Fatalf("样例导入不符：status=%q files=%d", result.Task.ImportStatus, result.FileCount)
	}
	again, err := service.ImportSample(t.Context(), "dropnote", "")
	if err != nil {
		t.Fatal(err)
	}
	if again.Task.ID != result.Task.ID {
		t.Fatalf("重复样例导入应返回原任务：%s vs %s", again.Task.ID, result.Task.ID)
	}
	if _, err := service.ImportSample(t.Context(), "no-such-sample", ""); !errors.Is(err, ErrUnknownSample) {
		t.Fatalf("未知样例应报 ErrUnknownSample: %v", err)
	}
}

func TestAgentRunWithoutLLMIntegration(t *testing.T) {
	for _, tc := range []struct {
		name string
		goal string
	}{
		{name: "goal", goal: "检查源码与证据"},
		{name: "empty_goal"},
		{name: "mode_keyword", goal: "run"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := newTestService(t)
			// 不注入 LLM 客户端：请求明确没有发送资格，登记 denied；
			// 调查中止（model_unavailable）不得标成功。
			python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
			if err != nil {
				t.Fatal(err)
			}
			imported, err := service.ImportTask(t.Context(), writeSourceZip(t), ScanInput{Goal: tc.goal})
			if err != nil {
				t.Fatal(err)
			}
			runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "no-llm-test", "", "", store.RunIdempotency{})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			goal := tc.goal
			result, err := service.RunAgentRun(ctx, python, filepath.Join(service.DataDir, "agent-work"),
				imported.Task.ID, goal, tools.Scope{}, time.Second, time.Second, runID)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("run_id=%s stderr=%q", runID, result.Stderr)
			var status, stopReason, failure string
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT status, report->>'stop_reason', coalesce(failure, '') FROM review_runs WHERE id=$1::uuid`,
				runID).Scan(&status, &stopReason, &failure); err != nil {
				t.Fatal(err)
			}
			if status != "failed" || stopReason != "model_unavailable" || failure != "model_unavailable" {
				t.Fatalf("无模型结果不符：status=%q stop_reason=%q failure=%q", status, stopReason, failure)
			}
			var calls, denied int
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT count(*), count(*) FILTER (WHERE status='denied' AND run_id=$2::uuid)
				 FROM model_calls WHERE scan_id=$1::uuid`,
				imported.Task.ID, runID).Scan(&calls, &denied); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || denied != 1 {
				t.Fatalf("模型登记记录不符：calls=%d denied=%d", calls, denied)
			}
			var checkpoints, matched int
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT count(*), count(*) FILTER (WHERE run_id=$2::uuid AND state->>'goal'=$3
				 AND state->>'stop_reason'='model_unavailable') FROM checkpoints WHERE scan_id=$1::uuid`,
				imported.Task.ID, runID, tc.goal).Scan(&checkpoints, &matched); err != nil {
				t.Fatal(err)
			}
			if checkpoints != 1 || matched != 1 {
				t.Fatalf("检查点身份或目标不符：checkpoints=%d matched=%d", checkpoints, matched)
			}
			var finished int
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT count(*) FROM scan_events WHERE scan_id=$1::uuid AND type='run.finished'
				 AND payload->>'run_id'=$2`, imported.Task.ID, runID).Scan(&finished); err != nil {
				t.Fatal(err)
			}
			if finished != 1 {
				t.Fatalf("终态事件数量不符：%d", finished)
			}
			t.Logf("calls=%d denied=%d checkpoints=%d matched=%d finished=%d", calls, denied, checkpoints, matched, finished)
		})
	}
}

// TestAgentRunFocusAndCoverageIntegration 验证运行时审查重点进入 Agent
// 目标并随运行行持久化，以及报告保存单运行覆盖清单（逐文件给
// 已读区间或未读原因）。
func TestAgentRunFocusAndCoverageIntegration(t *testing.T) {
	service := newTestService(t)
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), ScanInput{Goal: "检查注入"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest,
		"focus-test", "CLI 审查重点", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// CLI 语义：目标 = 任务原文 + 本次重点。
	details, err := service.TaskDetails(t.Context(), imported.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	goal := details.Task.Goal + "\n本次重点：CLI 审查重点"
	if _, err := service.RunAgentRun(ctx, python, filepath.Join(service.DataDir, "agent-work"),
		imported.Task.ID, goal, tools.Scope{}, time.Second, time.Second, runID); err != nil {
		t.Fatal(err)
	}
	var focus, covPath, covRole, covReason string
	if err := service.Store.Pool().QueryRow(t.Context(),
		`SELECT focus, report->'coverage'->'files'->0->>'path',
		        report->'coverage'->'files'->0->>'role',
		        report->'coverage'->'files'->0->>'unread_reason'
		 FROM review_runs WHERE id=$1::uuid`, runID).Scan(&focus, &covPath, &covRole, &covReason); err != nil {
		t.Fatal(err)
	}
	if focus != "CLI 审查重点" {
		t.Fatalf("运行重点未持久化: %q", focus)
	}
	if covPath != "main.go" || covRole != "primary" || covReason != "未读取" {
		t.Fatalf("覆盖清单不符: path=%q role=%q unread_reason=%q", covPath, covRole, covReason)
	}
	var checkpointGoal string
	if err := service.Store.Pool().QueryRow(t.Context(),
		`SELECT state->>'goal' FROM checkpoints WHERE run_id=$1::uuid`, runID).Scan(&checkpointGoal); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(checkpointGoal, "本次重点：CLI 审查重点") {
		t.Fatalf("审查重点应并入 Agent 目标: %q", checkpointGoal)
	}
}

func TestAgentCheckWithGoalIntegration(t *testing.T) {
	service := newTestService(t)
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), ScanInput{Goal: "检查工具读取"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	result, err := service.RunAgentCheck(ctx, python, filepath.Join(service.DataDir, "agent-work"),
		imported.Task.ID, tools.Scope{}, 5*time.Second, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	var probes map[string]struct {
		OK         bool   `json:"ok"`
		EvidenceID string `json:"evidence_id"`
	}
	if err := json.Unmarshal(result.Probes["probes"], &probes); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"tree", "search", "read", "symbols", "semgrep", "env"} {
		if !probes[name].OK {
			t.Errorf("探针 %s 未通过：%s", name, result.Probes["probes"])
		}
	}
	if probes["read"].EvidenceID == "" {
		t.Fatal("读取探针没有返回证据编号")
	}
	t.Logf("probes=%s", result.Probes["probes"])
}

// TestReportSubmitVerifierAttributionIntegration：confirmed_both 必须有
// 来自该复核工作项、覆盖候选位置的独立取证。evidence_reads 按区间幂等，
// Worker 与 Verifier 读同一区间共享 evidence_id——只补归属行才算独立取证。
func TestReportSubmitVerifierAttributionIntegration(t *testing.T) {
	service := newTestService(t)
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), ScanInput{Goal: "核对复核归属"})
	if err != nil {
		t.Fatal(err)
	}
	digest := *imported.Task.SourceDigest
	runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, digest,
		"verify-attr", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	workerEv, err := service.Store.RecordEvidence(ctx, runID, store.Evidence{
		SnapshotDigest: digest, Path: "main.go", StartLine: 1, EndLine: 20,
		ContentSHA256: "sha", Role: "worker", WorkID: "W1",
	})
	if err != nil {
		t.Fatal(err)
	}

	buildMsg := func(review map[string]any) map[string]jsonv1.RawMessage {
		report := map[string]any{
			"format_version": "2",
			"stop_reason":    "model_concluded",
			"candidates": []any{map[string]any{
				"title":               "候选",
				"location":            map[string]any{"path": "main.go", "start": 5, "end": 8},
				"refs":                []any{map[string]any{"evidence_id": workerEv, "path": "main.go", "start": 5, "end": 8}},
				"verification_review": review,
			}},
			"excluded":   []any{},
			"open_items": []any{},
		}
		raw, err := jsonv1.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		return map[string]jsonv1.RawMessage{
			"type":   jsonv1.RawMessage(`"report.submit"`),
			"report": raw,
		}
	}
	submit := func(review map[string]any) map[string]any {
		return service.handleRunFinish(ctx, imported.Task.ID, runID, tools.Scope{}, nil, false, buildMsg(review))
	}

	refs := []any{map[string]any{"evidence_id": workerEv, "path": "main.go", "start": 5, "end": 8}}
	// 1. 引用的是 Worker 读过的同一证据，复核工作项没有独立读取记录。
	if res := submit(map[string]any{
		"status": "confirmed_both", "work_id": "V-C1", "verifier_verdict": "support",
		"reason": "r", "verifier_refs": refs,
	}); res["type"] == "report.accepted" {
		t.Fatalf("无复核归属的证据不能支撑双方独立确认：%v", res)
	}
	// 2. 引用为空的 confirmed_both 同样拒绝。
	if res := submit(map[string]any{
		"status": "confirmed_both", "work_id": "V-C1", "verifier_verdict": "support",
		"reason": "r", "verifier_refs": []any{},
	}); res["type"] == "report.accepted" {
		t.Fatalf("空复核引用的 confirmed_both 应被拒绝：%v", res)
	}
	// 3. Verifier 亲自读取同一区间：evidence_id 幂等共享，归属行新增，通过。
	verifierEv, err := service.Store.RecordEvidence(ctx, runID, store.Evidence{
		SnapshotDigest: digest, Path: "main.go", StartLine: 1, EndLine: 20,
		ContentSHA256: "sha", Role: "verifier", WorkID: "V-C1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if verifierEv != workerEv {
		t.Fatalf("同区间读取应共享 evidence_id：%s vs %s", verifierEv, workerEv)
	}
	if res := submit(map[string]any{
		"status": "confirmed_both", "work_id": "V-C1", "verifier_verdict": "support",
		"reason": "r", "verifier_refs": refs,
	}); res["type"] != "report.accepted" {
		t.Fatalf("补齐复核工作项独立读取归属后应通过：%v", res)
	}
}

func TestAgentRequestIdentityIntegration(t *testing.T) {
	service := newTestService(t)
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), ScanInput{Goal: "检查请求身份"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "identity-test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.SourceTools(t.Context(), imported.Task.ID, tools.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	gate := modelgate.New(service.Store.Pool())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handler := service.checkHandler(ctx, source, *imported.Task.SourceDigest, tools.Scope{}, gate, imported.Task.ID, runID, false, nil)
	requests := make(chan map[string]jsonv1.RawMessage, 8)
	executorID := newExecutorID()
	host, err := workerhost.Start(workerhost.Config{
		PythonPath: python, WorkDir: service.DataDir,
		StartTimeout: time.Second, RequestTimeout: time.Second,
	}, executorID, imported.Task.ID, *imported.Task.SourceDigest, "run", imported.Task.Goal, runID,
		func(message map[string]jsonv1.RawMessage) map[string]any {
			requests <- message
			return handler(message)
		})
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	select {
	case err := <-host.Done():
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	// V2 Planner 在首次模型请求前先用 tree 探测快照布局，tool.request 也
	// 纳入身份断言。
	wantTypes := []string{"tool.request", "model.request", "round.report", "checkpoint.save", "report.submit", "run.finish"}
	if len(requests) != len(wantTypes) {
		t.Fatalf("请求数量不符：%d，stderr=%q", len(requests), host.Stderr())
	}
	for _, wantType := range wantTypes {
		message := <-requests
		for key, want := range map[string]string{
			"type": wantType, "executor_id": executorID, "scan_id": imported.Task.ID,
			"snapshot_id": *imported.Task.SourceDigest, "run_id": runID,
		} {
			if got := rawString(message, key); got != want {
				t.Errorf("%s 的 %s 不符：got=%q want=%q", wantType, key, got, want)
			}
		}
		data, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("request=%s", data)
	}
}
