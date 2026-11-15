// Package store 负责 PostgreSQL 连接、版本化迁移与业务记录的持久化。
// 当前只有一种实际选择的存储（pgx + PostgreSQL），按真实变化需求再增加接口。
package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Store 持有一个连接池。后续单元需要的专用连接（执行所有权的 advisory lock）
// 在此扩展，不提前抽象。
type Store struct {
	pool *pgxpool.Pool
}

// Connect 建立连接池并完成一次真实 Ping，连接参数错误与网络错误都在这里失败。
// dsn 为空串是合法输入：pgx/libpq 会使用标准环境变量默认值（见 config.ResolveDSN）。
func Connect(ctx context.Context, dsn string) (*Store, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("parse pg dsn: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Pool 暴露连接池给需要独立连接的子系统（modelgate）。
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Close 释放连接池。持有专用连接的所有权逻辑由调用方在 Close 前自行释放。
func (s *Store) Close() {
	s.pool.Close()
}

// AcquireConn 从池中取一条专用连接（实例锁等长持场景使用）。
func (s *Store) AcquireConn(ctx context.Context) (*pgxpool.Conn, error) {
	return s.pool.Acquire(ctx)
}

// ReleaseConn 归还专用连接。
func (s *Store) ReleaseConn(ctx context.Context, c *pgxpool.Conn) error {
	c.Release()
	return nil
}
