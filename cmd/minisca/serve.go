package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/httpapi"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

// runServe 默认只监听本机地址。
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
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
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
	lock, err := app.AcquireInstanceLock(ctx, svc)
	if err != nil {
		return err
	}
	defer lock.Release(ctx)
	if _, err := st.RecoverInterruptedRuns(ctx); err != nil {
		return err
	}
	if err := st.RecoverInterruptedAgentCalls(ctx); err != nil {
		return err
	}
	// 自动执行背景：上传导入成功后创建运行并启动 Python。
	svc.SetAutoRun(true)
	server := &http.Server{
		Addr:              *addr,
		Handler:           httpapi.NewRouter(svc),
		ReadHeaderTimeout: 10 * time.Second,
	}
	fmt.Printf("MiniSCA 服务已启动: http://%s\n", *addr)
	return server.ListenAndServe()
}
