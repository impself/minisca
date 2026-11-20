package app

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/jackc/pgx/v5"
)

func TestImportTaskIntegration(t *testing.T) {
	service := newTestService(t)
	archive := writeSourceZip(t)
	first, err := service.ImportTask(t.Context(), archive, ScanInput{Goal: "检查源码导入"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.ImportTask(t.Context(), archive, ScanInput{Goal: "重复导入同一文件"})
	if err != nil {
		t.Fatal(err)
	}
	if first.Task.ID == second.Task.ID || *first.Task.SourceDigest != *second.Task.SourceDigest {
		t.Fatal("重复导入应创建不同任务并保留相同快照摘要")
	}
	details, err := service.TaskDetails(t.Context(), first.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if details.Task.ImportStatus != "ready" || first.FileCount != 1 || len(details.Files) != 1 || details.Files[0].Path != "main.go" {
		t.Fatalf("导入结果不符：%+v", details)
	}
	if details, err := service.TaskDetails(t.Context(), strings.ToUpper(first.Task.ID)); err != nil || details.Task.ID != first.Task.ID {
		t.Fatalf("任务编号大小写不应改变查询结果：%+v，%v", details, err)
	}
	data, err := os.ReadFile(filepath.Join(*first.Task.SourcePath, "main.go"))
	if err != nil || string(data) != "package main\n" {
		t.Fatalf("源码内容不符：%q，错误：%v", data, err)
	}
	if err := os.WriteFile(filepath.Join(service.DataDir, "tasks", first.Task.ID, "manifest.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.TaskDetails(t.Context(), first.Task.ID); err == nil {
		t.Fatal("清单变化后必须拒绝查询")
	}
}

func TestImportFailureIntegration(t *testing.T) {
	service := newTestService(t)
	archive := filepath.Join(t.TempDir(), "invalid.zip")
	if err := os.WriteFile(archive, []byte("invalid ZIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(service.DataDir, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := service.ImportTask(t.Context(), archive, ScanInput{Goal: "检查无效压缩包"})
	if err == nil || result.Task.ID == "" {
		t.Fatalf("导入失败应返回错误与任务编号：%+v，%v", result, err)
	}
	details, err := service.TaskDetails(t.Context(), result.Task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if details.Task.ImportStatus != "failed" || details.Task.ImportError == nil || len(details.Files) != 0 {
		t.Fatalf("失败记录不符：%+v", details)
	}
	if _, err := os.Stat(filepath.Join(service.DataDir, "tasks", result.Task.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("失败导入目录应已清理：%v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "keep" {
		t.Fatalf("导入目录以外的内容发生变化：%q，%v", data, err)
	}
}

func TestTaskDetailsIntegration(t *testing.T) {
	service := newTestService(t)
	task, err := service.Store.CreateTask(t.Context(), store.TaskInput{Goal: "尚未导入"})
	if err != nil {
		t.Fatal(err)
	}
	details, err := service.TaskDetails(t.Context(), task.ID)
	if err != nil || details.Task.ImportStatus != "importing" || len(details.Files) != 0 {
		t.Fatalf("导入中任务查询不符：%+v，%v", details, err)
	}
	if _, err := service.TaskDetails(t.Context(), "00000000-0000-0000-0000-000000000000"); !errors.Is(err, store.ErrTaskNotFound) {
		t.Fatalf("应返回任务不存在：%v", err)
	}
}

func TestPersistedScopeIntegration(t *testing.T) {
	service := newTestService(t)
	ctx := t.Context()
	archive := writeSourceZip(t)
	imported, err := service.ImportTask(ctx, archive, ScanInput{
		Key: "restricted-scan", Scope: tools.Scope{DenyRead: []string{"main.go"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	task := imported.Task
	source, err := service.SourceTools(ctx, task.ID, tools.Scope{})
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	if _, err := source.Read("main.go", 1, 1); !errors.Is(err, tools.ErrReadDenied) {
		t.Fatalf("应拒绝读取禁止路径：%v", err)
	}
	if _, err := service.BrowseFile(ctx, task.ID, "main.go"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("快照浏览应隐藏禁止路径：%v", err)
	}
	if _, err := service.ImportTask(ctx, archive, ScanInput{Key: "restricted-scan"}); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("提交键不得匹配不同范围：%v", err)
	}
	if _, err := service.ImportTask(ctx, archive, ScanInput{Scope: tools.Scope{
		DenyRead: []string{"missing.go"},
	}}); !errors.Is(err, tools.ErrInvalidScope) {
		t.Fatalf("应拒绝不存在的禁止路径：%v", err)
	}
}

func newTestService(t *testing.T) *Service {
	t.Helper()
	dsn := os.Getenv("MINISCA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("设置 MINISCA_TEST_PG_DSN 后执行真实 PostgreSQL 集成测试")
	}
	admin, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	schema := "minisca_app_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	testDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		connection, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := connection.Query()
		query.Set("search_path", schema)
		connection.RawQuery = query.Encode()
		testDSN = connection.String()
	}
	st, err := store.Connect(t.Context(), testDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if _, err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &Service{Store: st, DataDir: t.TempDir()}
}

func writeSourceZip(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("package main\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}
