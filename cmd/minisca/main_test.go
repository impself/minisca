package main

import (
	"errors"
	"testing"
)

func TestRunUsage(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"unknown"},
		{"help", "extra"},
		{"task"},
		{"task", "list", "extra"},
		{"task", "show", "invalid-id"},
		{"task", "show", "00000000-0000-0000-0000-000000000001", "--symbols", "--semgrep"},
		{"task", "create"},
		{"task", "create", "--unknown"},
		{"db", "unknown"},
		{"llm", "unknown"},
	} {
		if err := run(args); !errors.Is(err, errUsage) {
			t.Errorf("参数 %v 应返回用法错误：%v", args, err)
		}
	}
}

func TestRunHelp(t *testing.T) {
	if err := run([]string{"help"}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewArguments(t *testing.T) {
	for _, args := range [][]string{
		{"review"},
		{"review", "unknown"},
		{"review", "show", "invalid-id"},
		{"review", "run", "--task", "invalid-id"},
		{"review", "run", "--task", "00000000-0000-0000-0000-000000000001", "--mode", "bad"},
		{"review", "run", "--task", "00000000-0000-0000-0000-000000000001", "--max-calls", "-1"},
	} {
		if err := run(args); !errors.Is(err, errUsage) {
			t.Errorf("参数 %v 应在连接数据库前拒绝", args)
		}
	}
}
