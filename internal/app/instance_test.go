package app

import (
	"errors"
	"testing"

	"github.com/impself/minisca/internal/store"
)

func TestServeLockIsolationAndCancelScanFlowRunBestEffort(t *testing.T) {
	service := newTestService(t)
	ctx := t.Context()

	serveLock, err := AcquireInstanceLock(ctx, service)
	if err != nil {
		t.Fatalf("acquire serve lock: %v", err)
	}
	defer func() { _ = serveLock.Release(ctx) }()

	// 双 serve 必须互斥。
	if _, err := TryAcquireServeLock(ctx, service); !errors.Is(err, ErrInstanceLocked) {
		t.Fatalf("second serve should get ErrInstanceLocked, got %v", err)
	}

	// serve 持锁期间，CLI 单进程对照锁（--mode verify/single）不与 serve 互斥。
	legacyLock, err := AcquireLegacySingleLock(ctx, service)
	if err != nil {
		t.Fatalf("legacy single lock should not block on serve lock: %v", err)
	}
	if err := legacyLock.Release(ctx); err != nil {
		t.Fatalf("release legacy lock: %v", err)
	}

	// serve 持锁期间，CLI 默认 ScanFlow 模式可并发入队并支持 Ctrl+C 取消防后台烧额度。
	imported, err := service.ImportTask(ctx, writeSourceZip(t), ScanInput{Goal: "核对并发与取消语义"})
	if err != nil {
		t.Fatalf("import task: %v", err)
	}
	runID, err := service.StartScanFlowReview(ctx, store.ReviewRunInput{
		TaskID:         imported.Task.ID,
		SnapshotDigest: *imported.Task.SourceDigest,
		Model:          "test-model",
		ComposedGoal:   imported.Task.Goal,
	})
	if err != nil {
		t.Fatalf("start scanflow review while serve lock held: %v", err)
	}

	if err := service.CancelScanFlowRunBestEffort(ctx, imported.Task.ID, runID); err != nil {
		t.Fatalf("cancel scanflow run: %v", err)
	}
	run, err := service.Store.GetRun(ctx, imported.Task.ID, runID)
	if err != nil {
		t.Fatalf("get cancelled run: %v", err)
	}
	if run.Status != "failed" || run.ControlState != "cancelled" {
		t.Fatalf("want failed/cancelled after CLI cancel, got %s/%s", run.Status, run.ControlState)
	}

	// 已终态运行重复调用应幂等成功。
	if err := service.CancelScanFlowRunBestEffort(ctx, imported.Task.ID, runID); err != nil {
		t.Fatalf("idempotent cancel on terminal run failed: %v", err)
	}

	// 释放 serve 锁后可重新获取。
	if err := serveLock.Release(ctx); err != nil {
		t.Fatalf("release serve lock: %v", err)
	}
	serveLock = nil
	reacquired, err := TryAcquireServeLock(ctx, service)
	if err != nil {
		t.Fatalf("reacquire serve lock after release: %v", err)
	}
	if err := reacquired.Release(ctx); err != nil {
		t.Fatalf("release reacquired serve lock: %v", err)
	}
}

// TestStartupRecoveryKeepsRunHeldByLegacyLock 回归测试：verify/single 模式的运行没有工作项，
// 由持单进程锁的 CLI 执行；serve 启动恢复不得在它仍在运行时把运行标为 failed。
func TestStartupRecoveryKeepsRunHeldByLegacyLock(t *testing.T) {
	service := newTestService(t)
	ctx := t.Context()
	imported, err := service.ImportTask(ctx, writeSourceZip(t), ScanInput{Goal: "核对启动恢复"})
	if err != nil {
		t.Fatal(err)
	}
	scanID := imported.Task.ID
	runID, err := service.Store.StartReview(ctx, scanID, *imported.Task.SourceDigest, "offline-test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}

	serve, err := AcquireInstanceLock(ctx, service)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = serve.Release(ctx) }()
	cli, err := AcquireLegacySingleLock(ctx, service)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cli.Release(ctx) }()

	if recovered, err := service.RecoverInterruptedRuns(ctx); err != nil || len(recovered) != 0 {
		t.Fatalf("CLI 仍持单进程锁时不应登记中断运行：recovered=%v err=%v", recovered, err)
	}
	run, err := service.Store.GetRun(ctx, scanID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "running" {
		t.Fatalf("CLI 仍持有执行锁，Web 启动恢复将运行改为 %s", run.Status)
	}

	// CLI 退出后锁被释放，同一运行已没有执行者，下次启动才登记为失败。
	if err := cli.Release(ctx); err != nil {
		t.Fatal(err)
	}
	cli = nil
	recovered, err := service.RecoverInterruptedRuns(ctx)
	if err != nil || len(recovered) != 1 || recovered[0] != runID {
		t.Fatalf("CLI 退出后应登记该运行：recovered=%v err=%v", recovered, err)
	}
	run, err = service.Store.GetRun(ctx, scanID, runID)
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "failed" {
		t.Fatalf("CLI 退出后启动恢复应将运行标为 failed，得到 %s", run.Status)
	}
}
