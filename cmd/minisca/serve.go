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

// runServe 启动本地 Web 服务，提供已持久会话的查询。V1 默认只监听本机地址。
func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:8080", "HTTP 监听地址")
	budget := fs.Int("budget", 0, "模型授权总额（累计口径；0 即无发送额度）")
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
	// serve 进程生命周期即查询生命周期，用 Background 上下文建立连接。
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	svc := &app.Service{Store: st, DataDir: "data"}
	// 配置了模型才具备真实发送资格；未配置时预算强制 0（零额度运行）。
	llmCfg, llmErr := cfg.ResolveLLM()
	if llmErr == nil {
		svc.LLM = llm.New(llmCfg)
		svc.ModelName = llmCfg.Model
		svc.RoundBudget = *budget
	} else if *budget > 0 {
		return fmt.Errorf("--budget %d 需要模型配置：%w", *budget, llmErr)
	}
	// V1 单执行实例：serve 持有 advisory lock；HTTP 后台执行与 CLI
	// review run 共用同一锁语义。
	lock, err := app.AcquireInstanceLock(ctx, svc, fmt.Sprint(time.Now().UnixNano()))
	if err != nil {
		return err
	}
	defer lock.Release(ctx, svc)
	// 新实例取得锁后处理原实例的遗留运行（复核高1：serve 与 review run
	// 共用同一恢复语义）。
	if _, err := st.RecoverInterruptedRuns(ctx); err != nil {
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
