package main

import (
	"context"
	jsonv1 "encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/tools"
)

type agentCheckFlags struct {
	python         *string
	workDir        *string
	taskID         *string
	startTimeout   *time.Duration
	requestTimeout *time.Duration
}

// newAgentCheckFlagSet 构造 agent check 的参数集；解析与帮助输出共用。
func newAgentCheckFlagSet() (*flag.FlagSet, *agentCheckFlags) {
	fs := newCommandFlagSet("agent check")
	f := &agentCheckFlags{
		python:         fs.String("python", app.DefaultPythonPath(), "uv 环境的固定解释器"),
		workDir:        fs.String("work-dir", "data/agent-work", "Python 工作目录"),
		taskID:         fs.String("task", "", "就绪任务编号；提供时执行工具探针"),
		startTimeout:   fs.Duration("start-timeout", 30*time.Second, "握手期限"),
		requestTimeout: fs.Duration("request-timeout", 60*time.Second, "单次请求期限"),
	}
	return fs, f
}

// --task 时执行只读工具探针；仅原文读取探针登记 evidence。
func runAgentCheck(args []string) error {
	fs, fl := newAgentCheckFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp("agent check")
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 {
		return errUsage
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, service, err := connectService(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	absPython, err := filepath.Abs(*fl.python)
	if err != nil {
		return err
	}
	result, err := service.RunAgentCheck(ctx, absPython, *fl.workDir, *fl.taskID, tools.Scope{}, *fl.startTimeout, *fl.requestTimeout)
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
