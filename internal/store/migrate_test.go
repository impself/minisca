package store

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// TestLoadMigrations 验证迁移文件的解析规则：按版本排序、拒绝重复版本与非法命名。
// 不依赖数据库。
func TestLoadMigrations(t *testing.T) {
	t.Run("orders by version and computes checksum", func(t *testing.T) {
		fsys := writeMigrations(t, map[string]string{
			"migrations/002_b.sql": "CREATE TABLE b(i INT);",
			"migrations/001_a.sql": "CREATE TABLE a(i INT);",
		})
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
		fsys := writeMigrations(t, map[string]string{
			"migrations/001_a.sql": "SELECT 1;",
			"migrations/001_b.sql": "SELECT 2;",
		})
		if _, err := loadMigrations(fsys); err == nil || !strings.Contains(err.Error(), "duplicate") {
			t.Errorf("want duplicate version error, got %v", err)
		}
	})

	t.Run("rejects file without version prefix", func(t *testing.T) {
		fsys := writeMigrations(t, map[string]string{"migrations/create_tasks.sql": "SELECT 1;"})
		if _, err := loadMigrations(fsys); err == nil {
			t.Error("want naming error for create_tasks.sql, got nil")
		}
	})

	t.Run("rejects non-numeric version", func(t *testing.T) {
		fsys := writeMigrations(t, map[string]string{"migrations/zero_x.sql": "SELECT 1;"})
		if _, err := loadMigrations(fsys); err == nil {
			t.Error("want naming error for zero_x.sql, got nil")
		}
	})
}

func TestEmbeddedMigrationChecksums(t *testing.T) {
	migrations, err := loadMigrations(migrationFS)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		version  int64
		checksum string
	}{
		{15, "61ec2fc93f8d4bc37bbf142099ed1ecdaf0660d3db1a94ce689193c1aa799667"},
		{16, "b80688d78a177c36a7e84cb8c8f56144c64a3845ac9f754293a38e985cf743d6"},
	} {
		i := slices.IndexFunc(migrations, func(m migration) bool { return m.Version == tc.version })
		if i < 0 {
			t.Fatalf("embedded migration %03d is missing", tc.version)
		}
		if got := migrations[i].Checksum; got != tc.checksum {
			t.Errorf("embedded migration %03d checksum = %s, want %s", tc.version, got, tc.checksum)
		}
	}
}

func writeMigrations(t *testing.T, files map[string]string) fs.FS {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return os.DirFS(dir)
}

// TestMigrateIntegration 在真实 PostgreSQL 上验证迁移器的核心承诺：
// 首次按序应用、重复执行是 no-op、多语句迁移可用、已应用迁移被篡改时失败、
// 数据库中存在二进制没有的版本时失败。隔离方式见 newSchemaPool。
func TestMigrateIntegration(t *testing.T) {
	pool := newSchemaPool(t)
	ctx := context.Background()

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
