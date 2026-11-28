package main

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

func TestWorkerCommandValidatesInterpreter(t *testing.T) {
	t.Setenv("MINISCA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("MINISCA_REDIS_ADDR", "127.0.0.1:6391")
	if err := run([]string{"worker", "--help"}); err != nil {
		t.Fatalf("加载 worker 帮助：%v", err)
	}
	if err := run([]string{"worker", "--python", filepath.Join(t.TempDir(), "missing")}); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("解释器不存在时应拒绝启动，实际 %v", err)
	}
}
