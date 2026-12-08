package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/httpapi"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/scanflow"
)

type serveFlags struct {
	addr           *string
	workers        *int
	externalWorker *bool
	pythonPath     *string
}

// newServeFlagSet 构造 serve 的参数集；解析与帮助输出共用。
func newServeFlagSet() (*flag.FlagSet, *serveFlags) {
	fs := newCommandFlagSet("serve")
	f := &serveFlags{
		addr:    fs.String("addr", "127.0.0.1:8080", "HTTP 监听地址"),
		workers: fs.Int("workers", 2, "进程内 PostgreSQL ScanFlow Worker 并发数"),
		externalWorker: fs.Bool("external-worker", strings.EqualFold(strings.TrimSpace(os.Getenv("MINISCA_EXECUTION_MODE")), "scanflow-redis"),
			"改由外部独立 minisca worker 经 Redis/Asynq 消费任务（多机水平扩展模式）"),
		pythonPath: fs.String("python", app.DefaultPythonPath(), "Python Agent 解释器路径"),
	}
	return fs, f
}

// runServe 默认只监听本机地址，使用统一的 Go ScanFlow 引擎执行 Web 审查任务：
// 零 Redis 依赖时直接在进程内启动 PostgreSQL Worker 池；传入 --external-worker 时
// 通过 Redis/Asynq 派发给独立部署的 minisca worker 进程。
func runServe(args []string) error {
	fs, fl := newServeFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp("serve")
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
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, svc, err := connectService(sigCtx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	// 配置了模型才具备真实发送资格；未配置时请求按无发送资格登记。
	if llmCfg, llmErr := cfg.ResolveLLM(); llmErr == nil {
		svc.LLMConfig = llmCfg
		svc.LLM = llm.New(llmCfg)
		svc.ModelName = llmCfg.Model
	}
	lock, err := app.AcquireInstanceLock(sigCtx, svc)
	if err != nil {
		return err
	}
	defer func() {
		relCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = lock.Release(relCtx)
	}()
	if _, err := svc.RecoverInterruptedRuns(sigCtx); err != nil {
		return err
	}
	if err := st.RecoverInterruptedAgentCalls(sigCtx); err != nil {
		return err
	}

	// Web 端统一使用 Go ScanFlow 引擎（自动入队 plan -> investigate -> batch verify -> finalize）。
	svc.SetAutoRun(true)
	svc.SetScanFlowMode(true)

	var redisAddr string
	poolDone := make(chan struct{})
	if *fl.externalWorker {
		redisAddr, err = cfg.ResolveRedisAddr()
		if err != nil {
			return fmt.Errorf("启用外部 Worker 模式需要配置 Redis: %w", err)
		}
		dispatcher := scanflow.NewDispatcher(st.Pool(), asynq.RedisClientOpt{Addr: redisAddr})
		defer func() { _ = dispatcher.Close() }()
		if err := dispatcher.Ping(); err != nil {
			return fmt.Errorf("连接 ScanFlow Redis (%s) 失败: %w", redisAddr, err)
		}
		app.StartScanFlowDispatcher(sigCtx, dispatcher)
		close(poolDone)
	} else {
		hostConfig, err := resolveWorkerHostConfig(*fl.pythonPath)
		if err != nil {
			return err
		}
		ownerPrefix := fmt.Sprintf("serve-%d", os.Getpid())
		go func() {
			defer close(poolDone)
			_ = scanflow.RunLocalPool(sigCtx, st.Pool(), ownerPrefix, *fl.workers, 5*time.Second,
				func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
					return svc.ExecuteScanFlowWork(ctx, lease, hostConfig)
				})
		}()
	}

	server := &http.Server{
		Addr:              *fl.addr,
		Handler:           httpapi.NewRouter(svc),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		<-sigCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = server.Shutdown(shutCtx)
		<-poolDone
		svc.Shutdown(shutCtx)
	}()
	if *fl.externalWorker {
		fmt.Printf("MiniSCA 服务已启动: http://%s (ScanFlow 外部 Worker 模式，Redis: %s)\n", *fl.addr, redisAddr)
	} else {
		n := *fl.workers
		if n < 1 {
			n = 2
		}
		fmt.Printf("MiniSCA 服务已启动: http://%s (ScanFlow 统一引擎，内嵌 PG Worker x%d)\n", *fl.addr, n)
	}
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	stop()
	<-shutdownDone
	return err
}
