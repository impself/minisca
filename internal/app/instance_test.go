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
