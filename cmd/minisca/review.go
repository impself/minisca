package main

import (
	"context"
	jsonv1 "encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

// reviewCommand 实现 review run / review show。run 经 WorkerHost 执行
// Python Agent（与 HTTP 同一应用层路径）；show 查询已保存的运行记录。
func reviewCommand(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("%w: 需要 review run 或 review show", errUsage)
	}
	switch args[0] {
	case "show":
		if len(args) != 2 || !isUUIDText(args[1]) {
			return fmt.Errorf("%w: 需要 review show <运行编号>", errUsage)
		}
		return reviewShow(args[1])
	case "run":
		return reviewRun(args[1:])
	default:
		return fmt.Errorf("%w: 需要 review run 或 review show", errUsage)
	}
}

type reviewRunFlags struct {
	id           *string
	prompt       *string
	businessFile *string
	mode         *string
	workers      *int
	detach       *bool
	profile      *bool
}

// newReviewRunFlagSet 构造 review run 的参数集；解析与帮助输出共用。
func newReviewRunFlagSet() (*flag.FlagSet, *reviewRunFlags) {
	fs := newCommandFlagSet("review run")
	f := &reviewRunFlags{
		id:           fs.String("task", "", "就绪任务编号"),
		prompt:       fs.String("prompt", "", "可选审查重点；省略时默认全量调查"),
		businessFile: fs.String("business-context", "", "业务规则 JSON 文件（包含 rules 字符串数组）"),
		mode:         fs.String("mode", "scanflow", "审查模式：scanflow/arbitrate（默认统一走 Go ScanFlow 并行引擎）、verify（单进程独立复核对照）或 single（单 Agent 对照）"),
		workers:      fs.Int("workers", 2, "ScanFlow 本地 PostgreSQL Worker 并发数"),
		detach:       fs.Bool("detach", false, "ScanFlow 模式下收到 Ctrl+C 时仅退出本地等待，保留运行交由常驻 serve 后台继续"),
		profile:      fs.Bool("profile", false, "单进程 verify/single 模式审查前自动运行业务背景分析 Agent（ScanFlow 模式默认开启）"),
	}
	return fs, f
}

func reviewRun(args []string) error {
	fs, fl := newReviewRunFlagSet()
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return printCommandHelp("review run")
		}
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 || !isUUIDText(*fl.id) ||
		(*fl.mode != "scanflow" && *fl.mode != "arbitrate" && *fl.mode != "verify" && *fl.mode != "single") {
		return fmt.Errorf("%w: 需要 --task <任务编号> 且参数合法", errUsage)
	}
	useScanFlow := *fl.mode == "scanflow" || *fl.mode == "arbitrate"
	enableProfile := *fl.profile || *fl.mode == "arbitrate"

	var businessContext *store.BusinessContext
	if *fl.businessFile != "" {
		raw, err := os.ReadFile(*fl.businessFile)
		if err != nil {
			return fmt.Errorf("读取业务规则文件：%w", err)
		}
		businessContext, err = app.ParseBusinessContext(raw)
		if err != nil {
			return fmt.Errorf("%w: %w", errUsage, err)
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var llmClient *llm.Client
	var llmCfg config.LLMConfig
	var modelName string
	if resolved, llmErr := cfg.ResolveLLM(); llmErr == nil {
		llmCfg = resolved
		llmClient = llm.New(resolved)
		modelName = resolved.Model
	}
	// 中断信号始终注册：模型也可以只保存在数据库（网页配置），取消流程不依赖配置来源。
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	st, service, err := connectService(ctx, cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	service.LLMConfig = llmCfg
	service.LLM = llmClient
	service.ModelName = modelName
	// 有可用模型时不设固定会话或单次请求超时；文件、环境和数据库都没有模型时保留 10 分钟保护。
	modelReady := service.ScanModelAvailable(ctx)
	if !modelReady {
		var runCancel context.CancelFunc
		ctx, runCancel = context.WithTimeout(ctx, 10*time.Minute)
		defer runCancel()
	}

	// ScanFlow 模式通过 PG 事务租约与常驻 serve 安全并发协作，不再争抢 serve 实例锁，
	// 也不调用 RecoverInterruptedRuns 以免误中断 serve 正在导入的 Web 任务；
	// 仅单进程对照模式（verify/single）获取独立的 legacy 单进程锁。
	if !useScanFlow {
		lock, err := app.AcquireLegacySingleLock(ctx, service)
		if err != nil {
			return err
		}
		defer func() {
			relCtx, relCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer relCancel()
			_ = lock.Release(relCtx)
		}()
	}

	service.SetScanFlowMode(useScanFlow)

	var runID, goal string
	if businessContext != nil {
		run, err := service.CreateFollowUpRun(ctx, *fl.id, app.FollowUpInput{
			Focus: *fl.prompt, BusinessContext: businessContext,
		})
		if err != nil {
			return err
		}
		runID, goal = run.ID, run.Goal
	} else {
		runID, goal, err = createTechnicalRun(ctx, service, *fl.id, *fl.prompt, cfg.LLM.Model, useScanFlow)
		if err != nil {
			return err
		}
	}
	fmt.Println("run_id:", runID)

	if useScanFlow {
		hostConfig, err := resolveWorkerHostConfig(app.DefaultPythonPath())
		if err != nil {
			return err
		}
		ownerPrefix := fmt.Sprintf("cli-%d", os.Getpid())
		status, err := scanflow.RunSingleRunLocal(ctx, st.Pool(), ownerPrefix, runID, *fl.workers,
			func(execCtx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
				return service.ExecuteScanFlowWork(execCtx, lease, hostConfig)
			})
		if err != nil {
			if ctx.Err() != nil && !*fl.detach {
				cancelCtx, cancelDone := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancelDone()
				if cerr := service.CancelScanFlowRunBestEffort(cancelCtx, *fl.id, runID); cerr != nil {
					fmt.Fprintf(os.Stderr, "警告：中断后取消运行 %s 失败：%v\n", runID, cerr)
				} else {
					fmt.Fprintf(os.Stderr, "已取消运行 %s（如需后台交由 serve 继续，请使用 --detach）\n", runID)
				}
			}
			return err
		}
		if status != "completed" {
			return fmt.Errorf("运行结束状态为 %s；用 review show %s 查看详情", status, runID)
		}
		fmt.Println("运行终态已保存；用 review show 查询报告")
		return nil
	}

	requestTimeout := 60 * time.Second
	if modelReady {
		requestTimeout = 0
	}
	result, err := service.RunAgentRunWithOptions(ctx, app.DefaultPythonPath(),
		"data/agent-work", *fl.id, goal, tools.Scope{},
		30*time.Second, requestTimeout, runID, app.RunOptions{
			PipelineMode:          *fl.mode,
			BusinessContext:       businessContext,
			EnableBusinessProfile: enableProfile,
		})
	if result != nil {
		for _, line := range result.Stderr {
			fmt.Printf("stderr:   %s\n", line)
		}
	}
	if err != nil {
		return err
	}
	fmt.Println("运行终态已保存；用 review show 查询报告")
	return nil
}

func createTechnicalRun(ctx context.Context, service *app.Service, taskID, focus, model string, useScanFlow bool) (runID, goal string, err error) {
	details, err := service.TaskDetails(ctx, taskID)
	if err != nil {
		return "", "", err
	}
	if details.Task.ImportStatus != "ready" {
		return "", "", fmt.Errorf("任务 %s 尚未就绪", taskID)
	}
	digest := ""
	if details.Task.SourceDigest != nil {
		digest = *details.Task.SourceDigest
	}
	// 与 HTTP 补充运行同一关联口径：存在历史运行时把它登记为父运行。
	parent := ""
	if runs, rerr := service.Store.TaskRuns(ctx, taskID); rerr == nil && len(runs) > 0 {
		parent = runs[0].ID
	}
	goal = details.Task.Goal
	if focus != "" {
		goal += "\n本次重点：" + focus
	}
	input := store.ReviewRunInput{
		TaskID: taskID, SnapshotDigest: digest, Model: model, Focus: focus, ParentRunID: parent,
		ComposedGoal: goal,
	}
	if useScanFlow {
		runID, err = service.StartScanFlowReview(ctx, input)
		return runID, goal, err
	}
	runID, err = service.Store.StartReviewWithBudget(ctx, input)
	return runID, goal, err
}

func reviewShow(runID string) error {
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
	out, err := st.ReviewExportJSON(ctx, runID)
	if errors.Is(err, store.ErrTaskNotFound) {
		return fmt.Errorf("运行 %s 不存在", runID)
	}
	if err != nil {
		return err
	}
	// 覆盖记录属于任务目录、跨运行累积（查询工具覆盖跨进程累积）：
	// 存在且合法时并入导出，缺失或非法不阻塞查询、无提示回退。
	var doc map[string]jsonv1.RawMessage
	if jsonv1.Unmarshal([]byte(out), &doc) == nil {
		var run struct {
			TaskID string `json:"task_id"`
		}
		if jsonv1.Unmarshal(doc["run"], &run) == nil && run.TaskID != "" {
			if cov, cerr := os.ReadFile(app.TaskCoveragePath("data", run.TaskID)); cerr == nil {
				doc["coverage"] = jsonv1.RawMessage(cov)
			}
		}
		if indented, merr := jsonv1.MarshalIndent(doc, "", "  "); merr == nil {
			out = string(indented)
		}
	}
	fmt.Println(out)
	return nil
}
