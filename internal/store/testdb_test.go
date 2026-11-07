package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// mustTestDSN 读取集成测试连接串：优先 MINISCA_TEST_PG_DSN，回退 MINISCA_PG_DSN。
// 都未设置时跳过测试（证据规则：外部交互用真实服务验证）。
func mustTestDSN(t *testing.T) string {
	t.Helper()
	for _, k := range []string{"MINISCA_TEST_PG_DSN", "MINISCA_PG_DSN"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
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
