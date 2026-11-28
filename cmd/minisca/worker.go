package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"uuid"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workerhost"
)

func workerCommand(args []string) error {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	id := fs.String("id", "", "Worker 编号，默认生成唯一编号")
	pythonPath := "agent/.venv/bin/python"
	if runtime.GOOS == "windows" {
		pythonPath = "agent/.venv/Scripts/python.exe"
	}
	python := fs.String("python", pythonPath, "uv 环境的固定 Python 解释器")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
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
	addr, err := cfg.ResolveRedisAddr()
	if err != nil {
		return err
	}
	interpreter, err := filepath.Abs(*python)
	if err != nil {
		return err
	}
	if info, err := os.Stat(interpreter); err != nil {
		return fmt.Errorf("检查 Python 解释器: %w", err)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("Python 解释器路径必须指向文件: %s", interpreter)
	}
	workDir := filepath.Join("data", "agent-work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	st, err := store.Connect(connectCtx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	cancel()
	ownerID := strings.TrimSpace(*id)
	if ownerID == "" {
		ownerID = uuid.NewV7().String()
	}
	svc := &app.Service{Store: st, DataDir: "data"}
	if cfg, err := cfg.ResolveLLM(); err == nil {
		svc.LLMConfig, svc.LLM, svc.ModelName = cfg, llm.New(cfg), cfg.Model
	}
	hostConfig := workerhost.Config{
		PythonPath: interpreter, WorkDir: workDir,
		StartTimeout: 30 * time.Second, RequestTimeout: 60 * time.Second,
	}
	return scanflow.RunWorker(ctx, st.Pool(), asynq.RedisClientOpt{Addr: addr}, ownerID,
		func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
			return svc.ExecuteSourceCheck(ctx, lease, hostConfig)
		})
}

func parseReviewTargets(args []string) ([]app.SourceReviewTarget, error) {
	targets := make([]app.SourceReviewTarget, 0, len(args))
	for _, arg := range args {
		prefix, endText, hasEnd := strings.CutLast(arg, ":")
		path, startText, hasStart := strings.CutLast(prefix, ":")
		start, startErr := strconv.Atoi(startText)
		end, endErr := strconv.Atoi(endText)
		if !hasStart || !hasEnd || path == "" || startErr != nil || endErr != nil {
			return nil, fmt.Errorf("%w: 源码区间应为 路径:起始行:结束行", errUsage)
		}
		targets = append(targets, app.SourceReviewTarget{Path: path, Start: start, End: end})
	}
	return targets, nil
}

func runWorkerSubmit(taskID string, targets []app.SourceReviewTarget) error {
	id, err := uuid.Parse(taskID)
	if err != nil {
		return errUsage
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	svc := &app.Service{Store: st, DataDir: "data"}
	var runID string
	if targets == nil {
		runID, err = svc.StartSourceProbe(ctx, id.String())
	} else {
		runID, err = svc.StartSourceReview(ctx, id.String(), targets)
	}
	if err != nil {
		return err
	}
	fmt.Println(runID)
	return nil
}
