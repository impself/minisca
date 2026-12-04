// Package store 负责 PostgreSQL 连接、版本化迁移与业务记录的持久化。
package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultPoolMaxConns        = 32
	defaultPoolMinConns        = 4
	defaultPoolMaxConnLifetime = 30 * time.Minute
	defaultPoolMaxConnIdleTime = 5 * time.Minute
	defaultPoolHealthCheck     = 30 * time.Second
)

type Store struct {
	pool   *pgxpool.Pool
	events eventHub
}

// Connect 建立连接池并完成一次真实 Ping，连接参数错误与网络错误都在这里失败。
// dsn 为空串是合法输入：pgx/libpq 会使用标准环境变量默认值（见 config.ResolveDSN）。
func Connect(ctx context.Context, dsn string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse pg dsn: %w", err)
	}
	if !strings.Contains(dsn, "pool_max_conns") && cfg.MaxConns < defaultPoolMaxConns {
		cfg.MaxConns = defaultPoolMaxConns
	}
	if !strings.Contains(dsn, "pool_min_conns") && cfg.MinConns < defaultPoolMinConns {
		cfg.MinConns = min(defaultPoolMinConns, cfg.MaxConns)
	}
	cfg.MaxConnLifetime = defaultPoolMaxConnLifetime
	cfg.MaxConnIdleTime = defaultPoolMaxConnIdleTime
	cfg.HealthCheckPeriod = defaultPoolHealthCheck

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect pg pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

// Pool 暴露连接池给需要独立连接的子系统（modelgate）。
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// Close 释放连接池。先关闭后台 LISTEN 连接，再关闭连接池防止阻塞。
func (s *Store) Close() {
	s.events.close()
	s.pool.Close()
}

// AcquireConn 从池中取一条专用连接（实例锁等长持场景使用）。
func (s *Store) AcquireConn(ctx context.Context) (*pgxpool.Conn, error) {
	return s.pool.Acquire(ctx)
}
