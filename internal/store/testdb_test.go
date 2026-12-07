package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 集成测试只使用明确指定的测试库。
func mustTestDSN(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("MINISCA_TEST_PG_DSN"); v != "" {
		return v
	}
	t.Skip("set MINISCA_TEST_PG_DSN to run the real-PostgreSQL integration test")
	return ""
}

// newSchemaPool 为集成测试创建独立 schema + 连接池并自动清理。
// minisca 角色无 CREATEDB 权限，因此用 schema + search_path 隔离，
// 迁移器内的未限定表名全部落在测试 schema 中。不执行迁移，由调用方决定。
func newSchemaPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := mustTestDSN(t)
	ctx := context.Background()

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect admin pool: %v", err)
	}
	t.Cleanup(admin.Close)

	var seed [4]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatalf("gen schema suffix: %v", err)
	}
	schema := "minisca_test_" + hex.EncodeToString(seed[:])

	if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
		t.Fatalf("drop old schema: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Logf("cleanup schema %s: %v", schema, err)
		}
	})

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	cfg.MaxConns = 2
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("create test pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// migrateForTest 在测试 schema 中应用全部内嵌迁移。
func migrateForTest(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	if _, err := migrate(context.Background(), pool, ms); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
}

// newTestStore 建独立 schema、应用全部迁移并返回 Store。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	return &Store{pool: pool}
}

// migrateUpTo 只应用编号小于 version 的迁移，供升级路径测试先构造旧版
// schema 与数据；返回完整迁移列表，供测试继续应用后续版本。
func migrateUpTo(t *testing.T, pool *pgxpool.Pool, version int64) []migration {
	t.Helper()
	ms, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	i := slices.IndexFunc(ms, func(m migration) bool { return m.Version == version })
	if i < 0 {
		t.Fatalf("migration %03d missing", version)
	}
	if _, err := migrate(context.Background(), pool, ms[:i]); err != nil {
		t.Fatalf("apply migrations before %03d: %v", version, err)
	}
	return ms
}
