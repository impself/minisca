package store

import (
	"context"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestLoadMigrations 验证迁移文件的解析规则：按版本排序、拒绝重复版本与非法命名。
// 不依赖数据库。
func TestLoadMigrations(t *testing.T) {
	t.Run("orders by version and computes checksum", func(t *testing.T) {
		fsys := fstest.MapFS{
			"migrations/002_b.sql": {Data: []byte("CREATE TABLE b(i INT);")},
			"migrations/001_a.sql": {Data: []byte("CREATE TABLE a(i INT);")},
		}
		ms, err := loadMigrations(fsys)
		if err != nil {
			t.Fatalf("loadMigrations() error: %v", err)
		}
		if len(ms) != 2 || ms[0].Version != 1 || ms[1].Version != 2 {
			t.Fatalf("want versions [1 2] sorted, got %+v", ms)
		}
		if ms[0].Name != "a" || ms[0].Checksum == "" {
			t.Errorf("name/checksum not populated: %+v", ms[0])
		}
	})

	t.Run("rejects duplicate version", func(t *testing.T) {
		fsys := fstest.MapFS{
			"migrations/001_a.sql": {Data: []byte("SELECT 1;")},
			"migrations/001_b.sql": {Data: []byte("SELECT 2;")},
		}
		if _, err := loadMigrations(fsys); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("want duplicate version error, got %v", err)
		}
	})

	t.Run("rejects file without version prefix", func(t *testing.T) {
		fsys := fstest.MapFS{"migrations/create_tasks.sql": {Data: []byte("SELECT 1;")}}
		if _, err := loadMigrations(fsys); err == nil {
			t.Error("want naming error for create_tasks.sql, got nil")
		}
	})

	t.Run("rejects non-numeric version", func(t *testing.T) {
		fsys := fstest.MapFS{"migrations/zero_x.sql": {Data: []byte("SELECT 1;")}}
		if _, err := loadMigrations(fsys); err == nil {
			t.Error("want naming error for zero_x.sql, got nil")
		}
	})
}

// TestMigrateIntegration 在真实 PostgreSQL 上验证迁移器的核心承诺（验证项 T02）：
// 首次按序应用、重复执行是 no-op、多语句迁移可用、已应用迁移被篡改时失败、
// 数据库中存在二进制没有的版本时失败。
//
// 隔离方式：minisca 角色无 CREATEDB 权限，因此使用独立 schema + search_path，
// 结束时 DROP SCHEMA 清理。跳过条件：未设置 MINISCA_TEST_PG_DSN。
func TestMigrateIntegration(t *testing.T) {
	dsn := os.Getenv("MINISCA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("set MINISCA_TEST_PG_DSN to run the real-PostgreSQL integration test")
	}
	ctx := context.Background()

	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect admin pool: %v", err)
	}
	defer admin.Close()

	const schema = "minisca_migrate_test"
	if _, err := admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
		t.Fatalf("drop old schema: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE")

	// 独立连接池，search_path 指向测试 schema：迁移器内的未限定表名都落在其中。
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
	defer pool.Close()

	list := []migration{
		{Version: 1, Name: "first", SQL: "CREATE TABLE t1 (i INT); INSERT INTO t1 VALUES (1);", Checksum: "c1"},
		{Version: 2, Name: "second", SQL: "CREATE TABLE t2 (j INT);", Checksum: "c2"},
	}

	t.Run("applies in order, then is a no-op", func(t *testing.T) {
		applied, err := migrate(ctx, pool, list)
		if err != nil {
			t.Fatalf("first migrate: %v", err)
		}
		if len(applied) != 2 || applied[0].Version != 1 || applied[1].Version != 2 {
			t.Fatalf("want [1 2] applied in order, got %+v", applied)
		}
		// 多语句迁移确实生效（同时验证 pgx 无参数 Exec 走简单协议，支持多语句）。
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM t1").Scan(&n); err != nil || n != 1 {
			t.Errorf("t1 should have 1 row from multi-statement migration, got n=%d err=%v", n, err)
		}

		applied, err = migrate(ctx, pool, list)
		if err != nil {
			t.Fatalf("second migrate: %v", err)
		}
		if len(applied) != 0 {
			t.Errorf("second migrate should apply nothing, got %+v", applied)
		}
	})

	t.Run("changed applied migration is rejected", func(t *testing.T) {
		tampered := []migration{{Version: 1, Name: "first", SQL: "CREATE TABLE evil(i INT);", Checksum: "different"}}
		if _, err := migrate(ctx, pool, tampered); err == nil || !strings.Contains(err.Error(), "changed after being applied") {
			t.Errorf("want checksum mismatch error, got %v", err)
		}
	})

	t.Run("applied version missing from binary is rejected", func(t *testing.T) {
		if _, err := migrate(ctx, pool, []migration{list[1]}); err == nil || !strings.Contains(err.Error(), "missing from binary") {
			t.Errorf("want unknown applied version error, got %v", err)
		}
	})
}
