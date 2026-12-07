package main

import (
	"context"
	jsonv1 "encoding/json"
	"flag"
	"fmt"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

// --task 时执行只读工具探针；仅原文读取探针登记 evidence。
func runAgentCheck(args []string) error {
	fs := flag.NewFlagSet("agent check", flag.ContinueOnError)
	python := fs.String("python", app.DefaultPythonPath(), "uv 环境的固定解释器")
	workDir := fs.String("work-dir", "data/agent-work", "Python 工作目录")
	taskID := fs.String("task", "", "就绪任务编号；提供时执行工具探针")
	startTimeout := fs.Duration("start-timeout", 30*time.Second, "握手期限")
	requestTimeout := fs.Duration("request-timeout", 60*time.Second, "单次请求期限")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() != 0 {
		return errUsage
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	service := &app.Service{Store: st, DataDir: "data"}

	absPython, err := filepath.Abs(*python)
	if err != nil {
		return err
	}
	result, err := service.RunAgentCheck(ctx, absPython, *workDir, *taskID, tools.Scope{}, *startTimeout, *requestTimeout)
	if err != nil {
		return fmt.Errorf("agent check 失败: %w", err)
	}

	fmt.Println("agent check: 握手成功")
	fmt.Printf("解释器:   %s\n", absPython)
	fmt.Printf("executor: %s\n", result.ExecutorID)
	if result.Probes != nil {
		probesJSON, _ := jsonv1.MarshalIndent(result.Probes, "  ", "  ")
		fmt.Printf("工具探针:\n  %s\n", probesJSON)
	}
	for _, line := range result.Stderr {
		fmt.Printf("stderr:   %s\n", line)
	}
	return nil
}
