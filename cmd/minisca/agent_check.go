package main

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/workerhost"
)

// runAgentCheck 实现 agent check：启动真实 Python Agent 进程，完成
// 握手并返回可信入口、进程编号与握手结果。诊断动作不生成审查判断。
func runAgentCheck(args []string) error {
	fs := flag.NewFlagSet("agent check", flag.ContinueOnError)
	python := fs.String("python", "agent/.venv/Scripts/python.exe", "uv 环境的固定解释器")
	workDir := fs.String("work-dir", "data/agent-work", "Python 工作目录")
	startTimeout := fs.Duration("start-timeout", 30*time.Second, "握手期限")
	requestTimeout := fs.Duration("request-timeout", 60*time.Second, "单次请求期限")
	if err := fs.Parse(args); err != nil {
		return errUsage
	}
	if fs.NArg() != 0 {
		return errUsage
	}

	cfg := workerhost.Config{
		PythonPath:     *python,
		WorkDir:        *workDir,
		StartTimeout:   *startTimeout,
		RequestTimeout: *requestTimeout,
	}
	// exec.Command 的相对路径会在 cmd.Dir 下解析；解释器路径先转绝对。
	absPython, err := filepath.Abs(*python)
	if err != nil {
		return err
	}
	cfg.PythonPath = absPython
	executorID := newCheckExecutorID()
	host, err := workerhost.Start(cfg, executorID, "check-scan", "check-snapshot")
	if err != nil {
		return fmt.Errorf("agent check 失败: %w", err)
	}
	defer func() { _ = host.Close(5 * time.Second) }()

	fmt.Println("agent check: 握手成功")
	fmt.Printf("解释器:   %s\n", *python)
	fmt.Printf("executor: %s\n", executorID)
	fmt.Printf("协议版本: %s\n", workerhost.ProtocolVersion)
	for _, line := range host.Stderr() {
		fmt.Printf("stderr:   %s\n", line)
	}
	return nil
}

// newCheckExecutorID 为本次诊断生成执行实例标识。
func newCheckExecutorID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // 随机源不可用属不可恢复状态
	}
	return hex.EncodeToString(b[:])
}
