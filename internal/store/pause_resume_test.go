package store

import (
	"context"
	"testing"
)

func TestPauseResumeAndFinalizeIntegration(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	s := &Store{pool: pool}
	ctx := context.Background()

	task, err := s.CreateTask(ctx, TaskInput{Goal: "预算暂停恢复测试"})
	if err != nil {
		t.Fatal(err)
	}
	const digest = "sha256:pause-test"
	if err := s.MarkTaskReady(ctx, task.ID, "/tmp/src", digest, 1); err != nil {
		t.Fatal(err)
	}

	runID, err := s.StartReviewWithBudget(ctx, ReviewRunInput{TaskID: task.ID, SnapshotDigest: digest,
		Model: "glm-test", Focus: "查注入", ComposedGoal: "goal+focus", MaxCalls: 4, MaxTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCheckpoint(ctx, Checkpoint{
		ScanID:  task.ID,
		RunID:   runID,
		Version: "2",
		State:   []byte(`{"stage":"worker","stop_reason":"budget_exhausted"}`),
	}); err != nil {
		t.Fatal(err)
	}

	partial := []byte(`{"format_version":"1","stop_reason":"budget_exhausted","candidates":[],"excluded":[],"open_items":[]}`)
	res, err := s.PauseRunReport(ctx, runID, "budget_exhausted", partial)
	if err != nil {
		t.Fatal(err)
	}
	if res.Previous || res.Status != "paused" {
		t.Fatalf("unexpected pause result: %+v", res)
	}

	run, err := s.GetRun(ctx, task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "paused" || run.ControlState != "paused" || run.Generation != 1 || run.FinishedAt != nil || run.MaxCalls != 4 || run.MaxTokens != 1000 || run.PauseReason != "budget_exhausted" || run.ComposedGoal != "goal+focus" {
		t.Fatalf("unexpected paused run state: %+v", run)
	}

	// 恢复中不能误将 paused 标为失败。
	recovered, err := s.RecoverInterruptedRuns(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 0 {
		t.Fatalf("RecoverInterruptedRuns must ignore paused runs, recovered=%v", recovered)
	}
	cp, err := s.LatestCheckpoint(ctx, task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if string(cp.State) == "" {
		t.Fatal("expected non-empty checkpoint state")
	}

	tasks, _, err := s.ListTasksPage(ctx, 10, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || !tasks[0].HasPausedRun || tasks[0].HasRunningRun {
		t.Fatalf("unexpected task pause flags: %+v", tasks)
	}

	// 追加额度恢复。
	resumed, err := s.ResumePausedRun(ctx, task.ID, runID, 6, 2000, false)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "running" || resumed.ControlState != "active" || resumed.Generation != 2 || resumed.MaxCalls != 10 || resumed.MaxTokens != 3000 || resumed.PauseReason != "" {
		t.Fatalf("unexpected resumed state: %+v", resumed)
	}

	// 再次暂停后选择不限额度恢复。
	if _, err := s.PauseRunReport(ctx, runID, "budget_exhausted", partial); err != nil {
		t.Fatal(err)
	}
	unlimited, err := s.ResumePausedRun(ctx, task.ID, runID, 0, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if unlimited.MaxCalls != 0 || unlimited.MaxTokens != 0 || unlimited.Status != "running" {
		t.Fatalf("expected cleared limits after unlimited resume: %+v", unlimited)
	}

	// 再次暂停后选择就此结束。
	if _, err := s.PauseRunReport(ctx, runID, "budget_exhausted", partial); err != nil {
		t.Fatal(err)
	}
	fin, err := s.FinalizePausedRun(ctx, task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if fin.Status != "completed" {
		t.Fatalf("expected completed on finalize, got %+v", fin)
	}
	doneRun, err := s.GetRun(ctx, task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if doneRun.Status != "completed" || doneRun.FinishedAt == nil {
		t.Fatalf("expected finished timestamp on completed run: %+v", doneRun)
	}
}
