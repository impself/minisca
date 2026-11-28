package app

import (
	"archive/zip"
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workerhost"
	"github.com/redis/go-redis/v9"
)

func TestSourceProbeWorkflow(t *testing.T) {
	addr := os.Getenv("MINISCA_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("设置 MINISCA_TEST_REDIS_ADDR 后执行真实 Redis 集成测试")
	}
	s := newTestService(t)
	opt := asynq.RedisClientOpt{Addr: addr, DB: 15}
	redisClient := redis.NewClient(&redis.Options{Addr: opt.Addr, DB: opt.DB})
	defer redisClient.Close()
	if err := redisClient.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}

	denied := "00-denied.go"
	archive := writeProbeArchive(t, denied)
	imported, err := s.ImportTask(t.Context(), archive, ScanInput{Goal: "检查只读快照", Scope: tools.Scope{DenyRead: []string{denied}}})
	if err != nil {
		t.Fatal(err)
	}
	taskID := imported.Task.ID
	runID, err := s.StartSourceProbe(t.Context(), taskID)
	if err != nil {
		t.Fatal(err)
	}
	if runs, err := s.Store.RecoverInterruptedRuns(t.Context()); err != nil || len(runs) != 0 {
		t.Fatalf("平台实例恢复不得结束由 Worker 管理的运行：%v, %v", runs, err)
	}

	// 让两个真实 Python 复核在保存证据时等待数据库，确保实际并行。
	tx, err := s.Store.Pool().Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if _, err := tx.Exec(t.Context(), `LOCK TABLE evidence_reads IN SHARE MODE`); err != nil {
		t.Fatal(err)
	}
	python := "../../agent/.venv/bin/python"
	if runtime.GOOS == "windows" {
		python = "../../agent/.venv/Scripts/python.exe"
	}
	python, err = filepath.Abs(python)
	if err != nil {
		t.Fatal(err)
	}
	cfg := workerhost.Config{
		PythonPath: python, WorkDir: t.TempDir(),
		StartTimeout: 10 * time.Second, RequestTimeout: 25 * time.Second,
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 2)
	for i := range 2 {
		go func() {
			done <- scanflow.RunWorker(ctx, s.Store.Pool(), opt, fmt.Sprintf("probe-%d", i+1),
				func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
					return s.ExecuteSourceCheck(ctx, lease, cfg)
				})
		}()
	}
	defer func() {
		stop()
		for range 2 {
			select {
			case err := <-done:
				if err != nil {
					t.Error(err)
				}
			case <-time.After(20 * time.Second):
				t.Error("Worker 停机超时")
			}
		}
	}()
	awaitProbe(t, "两个 Worker 同时复核", func() bool {
		var owners, waiting int
		err := s.Store.Pool().QueryRow(t.Context(),
			`SELECT
			 (SELECT count(DISTINCT owner_id) FROM work_items
			  WHERE run_id = $1::uuid AND kind = 'verify' AND status = 'running'),
			 (SELECT count(*) FROM pg_locks
			  WHERE relation = 'evidence_reads'::regclass AND mode = 'RowExclusiveLock' AND NOT granted)`,
			runID).Scan(&owners, &waiting)
		if err != nil {
			t.Fatal(err)
		}
		return owners == 2 && waiting == 2
	})
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	var report probeReport
	awaitProbe(t, "诊断运行完成", func() bool {
		run, err := s.Store.GetRun(t.Context(), taskID, runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.Status == "failed" {
			var reason string
			if err := s.Store.Pool().QueryRow(t.Context(), `SELECT failure FROM review_runs WHERE id = $1::uuid`, runID).Scan(&reason); err != nil {
				t.Fatal(err)
			}
			t.Fatalf("诊断失败: %s", reason)
		}
		if run.Status != "completed" {
			return false
		}
		if err := json.Unmarshal(run.Report, &report); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if report.Kind != probeModel || report.SnapshotDigest != *imported.Task.SourceDigest || len(report.Checks) != 4 {
		t.Fatalf("诊断报告与快照不符：%+v", report)
	}
	for i, check := range report.Checks {
		path, work := fmt.Sprintf("file%d.go", i+1), fmt.Sprintf("I1/V-C%d", i+1)
		r := check.VerificationReview
		if check.Path != path || r.WorkID != work || r.Status != "source_read" {
			t.Fatalf("复核结果不符：%+v", check)
		}
		e, err := s.Store.GetEvidence(t.Context(), taskID, runID, r.EvidenceID)
		if err != nil || e.Path != path || e.StartLine != 1 || e.EndLine != 1 {
			t.Fatalf("报告证据不存在或范围不符：%+v, %v", e, err)
		}
		owned, err := s.Store.EvidenceReadByWork(t.Context(), runID, r.EvidenceID, "verifier", work)
		if err != nil || !owned {
			t.Fatalf("证据应由独立复核项保存：%t, %v", owned, err)
		}
		var blind bool
		err = s.Store.Pool().QueryRow(t.Context(),
			`SELECT payload = jsonb_build_object('path', $3::text)
			 FROM work_items WHERE run_id = $1::uuid AND work_key = $2`, runID, work, path).Scan(&blind)
		if err != nil || !blind {
			t.Fatalf("复核载荷只应包含目标路径：%t, %v", blind, err)
		}
	}
	var effects, events, calls, completed int
	if err := s.Store.Pool().QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM work_effects WHERE run_id = $1::uuid),
		(SELECT count(*) FROM scan_events WHERE type = 'run.finished' AND payload->>'run_id' = $1::text),
		(SELECT count(*) FROM model_calls WHERE run_id = $1::uuid),
		(SELECT count(*) FROM work_items WHERE run_id = $1::uuid AND status = 'succeeded')`,
		runID).Scan(&effects, &events, &calls, &completed); err != nil {
		t.Fatal(err)
	}
	if effects != 7 || events != 1 || calls != 0 || completed != 7 {
		t.Fatalf("应有 7 条生效记录、1 条终态事件、0 条模型请求、7 个完成项，实际 %d、%d、%d、%d", effects, events, calls, completed)
	}
	t.Logf("run_id=%s；两个 Worker 并行复核 4 项，终态事件 %d 条，模型请求 %d 条", runID, events, calls)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("report=%s", data)
}

func writeProbeArchive(t *testing.T, denied string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "probe.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	for _, name := range []string{denied, "file1.go", "file2.go", "file3.go", "file4.go"} {
		entry, err := archive.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprint(entry, "package probe\n"); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func awaitProbe(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(25 * time.Second)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatalf("等待%s超时", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
