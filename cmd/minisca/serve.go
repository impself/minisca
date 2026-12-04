package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/httpapi"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

// runServe 默认只监听本机地址，并在收到退出信号时优雅关闭 HTTP 与后台子进程。
func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "HTTP 监听地址")
	if err := fs.Parse(args); err != nil {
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

	st, err := store.Connect(sigCtx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	svc := &app.Service{Store: st, DataDir: "data"}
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
	if _, err := st.RecoverInterruptedRuns(sigCtx); err != nil {
		return err
	}
	if err := st.RecoverInterruptedAgentCalls(sigCtx); err != nil {
		return err
	}
	// 自动执行背景：上传导入成功后创建运行并启动 Python。
	svc.SetAutoRun(true)
	server := &http.Server{
		Addr:              *addr,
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
		svc.Shutdown(shutCtx)
	}()
	fmt.Printf("MiniSCA 服务已启动: http://%s\n", *addr)
	err = server.ListenAndServe()
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		return nil
	}
	stop()
	<-shutdownDone
	return err
}
