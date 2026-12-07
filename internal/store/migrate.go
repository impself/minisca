package store

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 迁移文件随二进制 embed：迁移与代码严格同版本，运行时不存在另一个
// 可被单独替换的迁移来源。
//
//go:embed migrations/*.sql
var migrationFS embed.FS

// migrateLockKey 是迁移专用 advisory lock 的键（取值任意但必须固定），
// 防止两个迁移进程在同一数据库上交错执行。
const migrateLockKey int64 = 730001

// migration 是一个版本化迁移。Checksum 为 SQL 内容的 SHA-256，
// 用于拒绝"已应用的迁移被改动后重放"。
type migration struct {
	Version  int64
	Name     string
	SQL      string
	Checksum string
}

func (m migration) matchesChecksum(applied string) bool {
	if m.Checksum == applied {
		return true
	}

	// 015 和 016 曾以 LF 和 CRLF 发布，仅将已发布文件的两个校验值视为等同。
	var lf, crlf string
	switch m.Version {
	case 15:
		lf = "61ec2fc93f8d4bc37bbf142099ed1ecdaf0660d3db1a94ce689193c1aa799667"
		crlf = "6ae93b8b5b27aba195b70ae7229e1f649d53839ce2d9b6f6970e52bc4d50c734"
	case 16:
		lf = "b80688d78a177c36a7e84cb8c8f56144c64a3845ac9f754293a38e985cf743d6"
		crlf = "96bc3d1c4c9b3aa1f11b804bea22a7280f7992323ad639543426b485278f6b3c"
	default:
		return false
	}
	return (m.Checksum == lf && applied == crlf) || (m.Checksum == crlf && applied == lf)
}

// loadMigrations 读取形如 NNN_name.sql 的迁移文件，按版本升序返回，
// 拒绝重复版本号与非法命名。
func loadMigrations(fsys fs.FS) ([]migration, error) {
	entries, err := fs.ReadDir(fsys, "migrations")
	if err != nil {
		return nil, fmt.Errorf("read migrations: %w", err)
	}
	var ms []migration
	seen := map[int64]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		parts := strings.SplitN(name, "_", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("migration file %s: want NNN_name.sql", name)
		}
		v, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("migration file %s: version must be a positive integer", name)
		}
		if seen[v] {
			return nil, fmt.Errorf("duplicate migration version %d", v)
		}
		seen[v] = true

		sql, err := fs.ReadFile(fsys, "migrations/"+name)
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		sum := sha256.Sum256(sql)
		ms = append(ms, migration{
			Version:  v,
			Name:     strings.TrimSuffix(parts[1], ".sql"),
			SQL:      string(sql),
			Checksum: hex.EncodeToString(sum[:]),
		})
	}
	if len(ms) == 0 {
		return nil, fmt.Errorf("no migrations found")
	}
	sort.Slice(ms, func(i, j int) bool { return ms[i].Version < ms[j].Version })
	return ms, nil
}

// Migrate 执行所有尚未应用的迁移，返回本次实际应用的迁移（供 CLI 输出）。
//
// 正确性依赖三个机制：
//  1. 单事务：PostgreSQL 支持事务性 DDL，任何一步失败全部回滚，
//     数据库不会停留在"应用了一半"的中间状态；进程中途被杀同样回滚。
//  2. 事务级 advisory lock：并发迁移进程在此串行化，锁随事务结束自动释放。
//  3. checksum 比对：数据库中已登记的迁移若与当前二进制中的内容不一致，
//     立即失败，防止改写历史后产生分叉。
func (s *Store) Migrate(ctx context.Context) ([]migration, error) {
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		return nil, err
	}
	return migrate(ctx, s.pool, ms)
}

// migrate 是可注入迁移列表的实现，测试用它在同一连接池上构造
// 篡改/未知版本等异常场景。
func migrate(ctx context.Context, pool *pgxpool.Pool, ms []migration) ([]migration, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin migration tx: %w", err)
	}
	// 提交后 Rollback 是 no-op；失败路径统一靠它回滚。
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrateLockKey); err != nil {
		return nil, fmt.Errorf("acquire migration lock: %w", err)
	}
	if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    BIGINT PRIMARY KEY,
		checksum   TEXT NOT NULL,
		applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
	)`); err != nil {
		return nil, fmt.Errorf("ensure schema_migrations: %w", err)
	}

	rows, err := tx.Query(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("read applied migrations: %w", err)
	}
	applied := map[int64]string{}
	for rows.Next() {
		var v int64
		var c string
		if err := rows.Scan(&v, &c); err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan applied migration: %w", err)
		}
		applied[v] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate applied migrations: %w", err)
	}

	byVersion := map[int64]migration{}
	for _, m := range ms {
		byVersion[m.Version] = m
	}
	// 校验按版本升序：map 迭代顺序随机，会导致报错内容不可复现。
	appliedVersions := make([]int64, 0, len(applied))
	for v := range applied {
		appliedVersions = append(appliedVersions, v)
	}
	sort.Slice(appliedVersions, func(i, j int) bool { return appliedVersions[i] < appliedVersions[j] })
	for _, v := range appliedVersions {
		m, ok := byVersion[v]
		if !ok {
			return nil, fmt.Errorf("applied migration %d missing from binary; refusing to continue", v)
		}
		if !m.matchesChecksum(applied[v]) {
			return nil, fmt.Errorf("migration %03d_%s changed after being applied; refusing to run", v, m.Name)
		}
	}

	var appliedNow []migration
	for _, m := range ms {
		if _, done := applied[m.Version]; done {
			continue
		}
		if _, err := tx.Exec(ctx, m.SQL); err != nil {
			return nil, fmt.Errorf("apply migration %03d_%s: %w", m.Version, m.Name, err)
		}
		if _, err := tx.Exec(ctx,
			"INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)",
			m.Version, m.Checksum,
		); err != nil {
			return nil, fmt.Errorf("register migration %03d_%s: %w", m.Version, m.Name, err)
		}
		appliedNow = append(appliedNow, m)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit migrations: %w", err)
	}
	return appliedNow, nil
}
