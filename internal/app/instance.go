package app

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// InstanceLock 让 serve 与 review run 共用执行锁。持锁期间只读查询仍可进行，
// 数据库连接关闭时自动释放锁。
type InstanceLock struct {
	conn *pgxpool.Conn
}

// AcquireInstanceLock 获取执行实例互斥锁（阻塞直到可用）。
func AcquireInstanceLock(ctx context.Context, s *Service) (*InstanceLock, error) {
	conn, err := s.Store.AcquireConn(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", instanceLockKey); err != nil {
		conn.Release()
		return nil, fmt.Errorf("instance lock: %w", err)
	}
	return &InstanceLock{conn: conn}, nil
}

func (l *InstanceLock) Release(ctx context.Context) error {
	if _, err := l.conn.Exec(ctx, "SELECT pg_advisory_unlock($1)", instanceLockKey); err != nil {
		return err
	}
	l.conn.Release()
	return nil
}

const instanceLockKey int64 = 730002
