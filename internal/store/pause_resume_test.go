package store

import (
	"context"
	"testing"
)

func TestPauseResumeAndFinalizeIntegration(t *testing.T) {
	s := newTestStore(t)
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
		Model: "glm-test", Focus: "查注入", ComposedGoal: "goal+focus"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveCheckpoint(ctx, Checkpoint{
		ScanID:  task.ID,
		RunID:   runID,
		Version: "2",
		State:   []byte(`{"stage":"worker","stop_reason":"user_paused"}`),
	}); err != nil {
		t.Fatal(err)
	}

	partial := []byte(`{"format_version":"1","stop_reason":"user_paused","candidates":[],"excluded":[],"open_items":[]}`)
	res, err := s.PauseRunReport(ctx, runID, "user_paused", partial)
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
	if run.Status != "paused" || run.ControlState != "paused" || run.Generation != 1 || run.FinishedAt != nil || run.PauseReason != "user_paused" || run.ComposedGoal != "goal+focus" {
		t.Fatalf("unexpected paused run state: %+v", run)
	}

	// 恢复中不能误将 paused 标为失败。
	interrupted, err := s.InterruptedRunIDs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	recovered, err := s.FailInterruptedRuns(ctx, interrupted, 730003)
	if err != nil {
		t.Fatal(err)
	}
	if len(recovered) != 0 {
		t.Fatalf("FailInterruptedRuns must ignore paused runs, recovered=%v", recovered)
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

	// 恢复运行（不设调用与 Token 上限）。
	resumed, err := s.ResumePausedRun(ctx, task.ID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Status != "running" || resumed.ControlState != "active" || resumed.Generation != 2 || resumed.MaxCalls != 0 || resumed.MaxTokens != 0 || resumed.PauseReason != "" {
		t.Fatalf("unexpected resumed state: %+v", resumed)
	}

	// 再次暂停后选择就此结束。
	if _, err := s.PauseRunReport(ctx, runID, "user_paused", partial); err != nil {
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
