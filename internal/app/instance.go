package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// serveInstanceLockKey 仅用于防止多个常驻 serve 实例同时运行；
	// CLI 默认的 ScanFlow 模式通过 PG 事务租约并发协作，不再与 serve 互斥。
	serveInstanceLockKey int64 = 730002
	// legacySingleRunLockKey 仅用于串行化 CLI 单进程对照模式（--mode single|verify），不阻塞 serve。
	legacySingleRunLockKey int64 = 730003
)

// ErrInstanceLocked 表示目标执行实例锁已被另一个进程持有。
var ErrInstanceLocked = errors.New("instance lock already held")

// InstanceLock 表示基于 PostgreSQL 会话级咨询锁的实例互斥锁；
// 持锁期间只读查询不受影响，数据库连接关闭时自动释放。
type InstanceLock struct {
	conn *pgxpool.Conn
	key  int64
}

// AcquireInstanceLock 获取常驻 serve 实例互斥锁（阻塞直到可用）。
func AcquireInstanceLock(ctx context.Context, s *Service) (*InstanceLock, error) {
	return acquireAdvisoryLock(ctx, s, serveInstanceLockKey)
}

// TryAcquireServeLock 非阻塞尝试获取 serve 实例锁；已被占用时返回 ErrInstanceLocked。
func TryAcquireServeLock(ctx context.Context, s *Service) (*InstanceLock, error) {
	return tryAcquireAdvisoryLock(ctx, s, serveInstanceLockKey)
}

// AcquireLegacySingleLock 获取 CLI 单进程对照模式锁，与 serve 实例锁彼此独立。
func AcquireLegacySingleLock(ctx context.Context, s *Service) (*InstanceLock, error) {
	return acquireAdvisoryLock(ctx, s, legacySingleRunLockKey)
}

// RecoverInterruptedRuns 在 serve 取得实例锁后登记原实例遗留的中断材料。
// verify/single 模式的运行没有工作项、由持单进程锁的 CLI 执行，登记前逐条确认
// 这把锁已无人持有；锁被占用时运行保持原状，留待下次启动登记。
func (s *Service) RecoverInterruptedRuns(ctx context.Context) ([]string, error) {
	if err := s.Store.RecoverPendingScans(ctx); err != nil {
		return nil, err
	}
	runIDs, err := s.Store.InterruptedRunIDs(ctx)
	if err != nil {
		return nil, err
	}
	return s.Store.FailInterruptedRuns(ctx, runIDs, legacySingleRunLockKey)
}

func acquireAdvisoryLock(ctx context.Context, s *Service, key int64) (*InstanceLock, error) {
	conn, err := s.Store.AcquireConn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		conn.Release()
		return nil, fmt.Errorf("instance lock: %w", err)
	}
	return &InstanceLock{conn: conn, key: key}, nil
}

func tryAcquireAdvisoryLock(ctx context.Context, s *Service, key int64) (*InstanceLock, error) {
	conn, err := s.Store.AcquireConn(ctx)
	if err != nil {
		return nil, err
	}
	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&locked); err != nil {
		conn.Release()
		return nil, fmt.Errorf("try instance lock: %w", err)
	}
	if !locked {
		conn.Release()
		return nil, ErrInstanceLocked
	}
	return &InstanceLock{conn: conn, key: key}, nil
}

func (l *InstanceLock) Release(ctx context.Context) error {
	if l == nil || l.conn == nil {
		return nil
	}
	if _, err := l.conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", l.key); err != nil {
		l.conn.Release()
		return err
	}
	l.conn.Release()
	return nil
}

// CancelScanFlowRunBestEffort 在 CLI 中断退出（且未指定 --detach）时尽力取消对应的 ScanFlow 运行，
// 防止常驻 serve 的进程内 Worker 池在后台继续消费该运行并消耗模型额度。
// 运行已到达终态或已被取消时静默返回 nil。
func (s *Service) CancelScanFlowRunBestEffort(ctx context.Context, scanID, runID string) error {
	run, err := s.Store.GetRun(ctx, scanID, runID)
	if err != nil {
		return err
	}
	if run.Status != "running" && run.Status != "paused" {
		return nil
	}
	_, err = s.Store.ControlScanFlow(ctx, scanID, runID, "cancel", run.Generation)
	if errors.Is(err, store.ErrRunControlConflict) {
		// 取消窗口内运行已自然完成或代次推进，再次核查；若已终态则视为成功。
		latest, gerr := s.Store.GetRun(ctx, scanID, runID)
		if gerr != nil {
			return gerr
		}
		if latest.Status != "running" && latest.Status != "paused" {
			return nil
		}
		_, err = s.Store.ControlScanFlow(ctx, scanID, runID, "cancel", latest.Generation)
		if errors.Is(err, store.ErrRunControlConflict) {
			return nil
		}
	}
	return err
}
