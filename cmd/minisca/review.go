package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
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

func reviewRun(args []string) error {
	fs := flag.NewFlagSet("review run", flag.ContinueOnError)
	id := fs.String("task", "", "就绪任务编号")
	prompt := fs.String("prompt", "", "可选审查重点；省略时默认全量调查")
	businessFile := fs.String("business-context", "", "业务规则 JSON 文件（包含 rules 字符串数组）")
	mode := fs.String("mode", "verify", "审查模式：verify（独立复核）或 single（单 Agent 对照）")
	maxCalls := fs.Int("max-calls", 0, "运行最大模型调用次数（0 表示不限）")
	maxTokens := fs.Int("max-tokens", 0, "运行最大总 Token 预算（0 表示不限）")
	maxRounds := fs.Int("max-rounds", 0, "单会话轮次上限（0 表示默认）")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if fs.NArg() != 0 || !isUUIDText(*id) ||
		(*mode != "verify" && *mode != "single") ||
		*maxCalls < 0 || *maxTokens < 0 || *maxRounds < 0 {
		return fmt.Errorf("%w: 需要 --task <任务编号> 且参数合法", errUsage)
	}

	var businessContext *store.BusinessContext
	if *businessFile != "" {
		raw, err := os.ReadFile(*businessFile)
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
	// 配置了模型时不设固定单次或会话超时，仅响应中断信号；无模型时保留 10 分钟保护。
	var llmClient *llm.Client
	var modelName string
	if llmCfg, llmErr := cfg.ResolveLLM(); llmErr == nil {
		llmClient = llm.New(llmCfg)
		modelName = llmCfg.Model
	}
	var ctx context.Context
	var cancel context.CancelFunc
	if llmClient != nil {
		ctx, cancel = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	} else {
		ctx, cancel = context.WithTimeout(context.Background(), 10*time.Minute)
	}
	defer cancel()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	service := &app.Service{Store: st, DataDir: "data"}
	service.LLM = llmClient
	service.ModelName = modelName
	lock, err := app.AcquireInstanceLock(ctx, service)
	if err != nil {
		return err
	}
	defer lock.Release(ctx)

	// 新实例取得锁后处理原实例的中断运行（不自动恢复）。
	recovered, err := st.RecoverInterruptedRuns(ctx)
	if err != nil {
		return err
	}
	for _, runID := range recovered {
		fmt.Printf("中断运行已登记为失败: %s\n", runID)
	}

	var runID, goal string
	if businessContext != nil {
		run, err := service.CreateFollowUpRun(ctx, *id, app.FollowUpInput{
			Focus: *prompt, MaxCalls: *maxCalls, MaxTokens: *maxTokens, BusinessContext: businessContext,
		})
		if err != nil {
			return err
		}
		runID, goal = run.ID, run.Goal
	} else {
		runID, goal, err = createTechnicalRun(ctx, service, *id, *prompt, cfg.LLM.Model, *maxCalls, *maxTokens)
		if err != nil {
			return err
		}
	}
	fmt.Println("run_id:", runID)

	requestTimeout := 60 * time.Second
	if service.LLM != nil {
		requestTimeout = 0
	}
	result, err := service.RunAgentRunWithOptions(ctx, "agent/.venv/Scripts/python.exe",
		"data/agent-work", *id, goal, tools.Scope{},
		30*time.Second, requestTimeout, runID, app.RunOptions{
			PipelineMode:    *mode,
			MaxCalls:        *maxCalls,
			MaxTokens:       *maxTokens,
			MaxRounds:       *maxRounds,
			BusinessContext: businessContext,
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

func createTechnicalRun(ctx context.Context, service *app.Service, taskID, focus, model string, maxCalls, maxTokens int) (runID, goal string, err error) {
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
	runID, err = service.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{
		TaskID: taskID, SnapshotDigest: digest, Model: model, Focus: focus, ParentRunID: parent,
		ComposedGoal: goal, MaxCalls: maxCalls, MaxTokens: maxTokens,
	})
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
	var doc map[string]json.RawMessage
	if json.Unmarshal([]byte(out), &doc) == nil {
		var run struct {
			TaskID string `json:"task_id"`
		}
		if json.Unmarshal(doc["run"], &run) == nil && run.TaskID != "" {
			if cov, cerr := os.ReadFile(filepath.Join("data", "tasks", run.TaskID, "coverage.json")); cerr == nil {
				doc["coverage"] = json.RawMessage(cov)
			}
		}
		if indented, merr := json.MarshalIndent(doc, "", "  "); merr == nil {
			out = string(indented)
		}
	}
	fmt.Println(out)
	return nil
}
