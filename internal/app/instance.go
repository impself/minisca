package app

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// InstanceLock 用数据库 advisory lock 实现 V1 的单执行实例语义：
// serve 与 review run（含 HTTP 后台执行）启动时获取，持锁期间其他
// 实例无法取得执行资格；只读查询不受影响。锁随连接关闭自动释放。
type InstanceLock struct {
	conn *pgxpool.Conn
	ID   string
}

// AcquireInstanceLock 获取执行实例互斥锁（阻塞直到可用）。
func AcquireInstanceLock(ctx context.Context, s *Service, executorID string) (*InstanceLock, error) {
	conn, err := s.Store.AcquireConn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", instanceLockKey); err != nil {
		_ = s.Store.ReleaseConn(ctx, conn)
		return nil, fmt.Errorf("instance lock: %w", err)
	}
	return &InstanceLock{conn: conn, ID: executorID}, nil
}

func (l *InstanceLock) Release(ctx context.Context, s *Service) error {
	if _, err := l.conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", instanceLockKey); err != nil {
		return err
	}
	return s.Store.ReleaseConn(ctx, l.conn)
}

const instanceLockKey int64 = 730002
