package app

import (
	"context"
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"path/filepath"
	"testing"
	"time"

	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
)

func TestAgentRunZeroBudgetIntegration(t *testing.T) {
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
			python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
			if err != nil {
				t.Fatal(err)
			}
			imported, err := service.ImportTask(t.Context(), writeSourceZip(t), tc.goal, nil)
			if err != nil {
				t.Fatal(err)
			}
			runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "zero-budget-test")
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result, err := service.RunAgentRun(ctx, python, filepath.Join(service.DataDir, "agent-work"),
				imported.Task.ID, tools.Scope{}, time.Second, time.Second, runID, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("run_id=%s stderr=%q", runID, result.Stderr)
			var status, stopReason string
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT status, report->>'stop_reason' FROM review_runs WHERE id=$1::uuid`,
				runID).Scan(&status, &stopReason); err != nil {
				t.Fatal(err)
			}
			if status != "failed" || stopReason != "budget_exhausted" {
				t.Fatalf("无额度结果不符：status=%q stop_reason=%q", status, stopReason)
			}
			var calls, denied int
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT count(*), count(*) FILTER (WHERE status='denied') FROM model_calls WHERE scan_id=$1::uuid`,
				imported.Task.ID).Scan(&calls, &denied); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || denied != 1 {
				t.Fatalf("模型准入记录不符：calls=%d denied=%d", calls, denied)
			}
			var checkpoints, matched int
			if err := service.Store.Pool().QueryRow(t.Context(),
				`SELECT count(*), count(*) FILTER (WHERE run_id=$2::uuid AND state->>'goal'=$3
				 AND state->>'stop_reason'='budget_exhausted') FROM checkpoints WHERE scan_id=$1::uuid`,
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

func TestAgentCheckWithGoalIntegration(t *testing.T) {
	service := newTestService(t)
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), "检查工具读取", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	result, err := service.RunAgentCheck(ctx, python, filepath.Join(service.DataDir, "agent-work"),
		imported.Task.ID, tools.Scope{}, time.Second, time.Second)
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
	for _, name := range []string{"tree", "search", "read", "env"} {
		if !probes[name].OK {
			t.Errorf("探针 %s 未通过：%s", name, result.Probes["probes"])
		}
	}
	if probes["read"].EvidenceID == "" {
		t.Fatal("读取探针没有返回证据编号")
	}
	t.Logf("probes=%s", result.Probes["probes"])
}

func TestAgentRequestIdentityIntegration(t *testing.T) {
	service := newTestService(t)
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	imported, err := service.ImportTask(t.Context(), writeSourceZip(t), "检查请求身份", nil)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := service.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "zero-budget-test")
	if err != nil {
		t.Fatal(err)
	}
	source, err := service.SourceTools(t.Context(), imported.Task.ID, tools.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	gate := modelgate.New(service.Store.Pool())
	if err := gate.SetRoundBudget(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	handler := service.checkHandler(ctx, source, *imported.Task.SourceDigest, gate, imported.Task.ID, runID)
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
	defer host.Close(time.Second)
	select {
	case err := <-host.Done():
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	wantTypes := []string{"model.request", "round.report", "checkpoint.save", "report.submit", "run.finish"}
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
