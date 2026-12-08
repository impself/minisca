package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"
	"uuid"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

var errUsage = errors.New("命令参数无效")

func main() {
	err := run(os.Args[1:])
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, err)
	if errors.Is(err, errUsage) {
		usage()
		os.Exit(2)
	}
	os.Exit(1)
}

func run(args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	switch args[0] {
	case "review":
		return reviewCommand(args[1:])
	case "llm":
		if len(args) == 2 && args[1] == "test" {
			return runLLMTest()
		}
	case "db":
		if len(args) == 2 && args[1] == "migrate" {
			return runDBMigrate()
		}
	case "agent":
		if len(args) >= 2 && args[1] == "check" {
			return runAgentCheck(args[2:])
		}
	case "serve":
		return runServe(args[1:])
	case "model-gateway":
		return runModelGateway(args[1:])
	case "worker":
		if len(args) == 3 && args[1] == "retry" {
			return runWorkerRetry(args[2])
		}
		if len(args) == 3 && args[1] == "submit-probe" {
			return runWorkerSubmit(args[2], nil)
		}
		if len(args) >= 4 && args[1] == "submit-review" {
			targets, err := parseReviewTargets(args[3:])
			if err != nil {
				return err
			}
			return runWorkerSubmit(args[2], targets)
		}
		return workerCommand(args[1:])
	case "task":
		if len(args) >= 2 {
			switch args[1] {
			case "create":
				return runTaskCreate(args[2:])
			case "list":
				if len(args) == 2 {
					return runTaskList()
				}
			case "show":
				if len(args) >= 3 {
					return runTaskShow(args[2:])
				}
			}
		}
	case "help":
		if len(args) == 1 {
			usage()
			return nil
		}
	}
	return errUsage
}

func usage() {
	fmt.Fprintln(os.Stderr, `minisca - 多 Agent 代码审计内核

用法:
  minisca <command> [args]

命令:
  review run --task <任务编号> [--prompt <审查重点>] [--business-context <JSON 文件>] [--mode scanflow|arbitrate|verify|single] [--workers 2] [--detach]
              经 WorkerHost 启动 Python Agent 审查并保存报告（不设调用或轮次上限）
  review show <runID>  导出报告、读取记录和调用用量
  serve [--addr 127.0.0.1:8080]
              启动本地 Web 服务，查询已保存的会话
  model-gateway [--addr :8081]
              启动供隔离 Worker 使用的受控内网模型转发网关
  agent check [--python <path>] [--task <任务编号>]
              验证 JSONL 握手；指定任务时验证只读工具
  worker [--id <Worker 编号>] [--python <path>]
              启动处理源码读取诊断的常驻队列 Worker
  worker submit-probe <任务编号>
              提交固定阶段的源码读取诊断，不调用模型
  worker submit-review <任务编号> <路径:起始行:结束行> [...]
              对指定源码区间执行独立模型可靠性复核
  worker retry <消息编号>
              重新投递 work.ready 中已归档的消息
  llm test    测试 LLM 连通性（真实调用一次，打印回复/耗时/token）
  db migrate  执行未应用的数据库迁移
  task create (--zip <file> | --git-url <url> [--ref <ref>]) --goal <text> [--base-task <taskID>]
              安全导入源码 ZIP 或受控 HTTP/HTTPS Git 仓库并创建 Task（支持增量基线）
  task list   列出全部 Task 与导入状态
  task show <taskID> [--tree|--search|--file|--coverage|--symbols|--semgrep|--attack-surface]
              查询 Task 详情；--tree 分页目录、--search 文本检索、
              --file 分段原文、--coverage 覆盖报告、--symbols 结构导航、
              --semgrep 本地规则扫描、--attack-surface 入口清单；
              --analyze/--deny-read/--focus 构造读取范围
  help        显示本帮助`)
}

func runLLMTest() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	llmCfg, err := cfg.ResolveLLM()
	if err != nil {
		return err
	}

	client := llm.New(llmCfg)
	start := time.Now()
	reply, err := client.Chat(context.Background(), "只回复两个字符：OK")
	if err != nil {
		return err
	}

	fmt.Printf("模型:   %s\n", llmCfg.Model)
	fmt.Printf("回复:   %s\n", truncateRunes(reply.Content, 200))
	fmt.Printf("耗时:   %v\n", time.Since(start).Round(time.Millisecond))
	if reply.Usage != nil {
		fmt.Printf("token:  prompt=%d completion=%d (usage: known)\n", reply.Usage.PromptTokens, reply.Usage.CompletionTokens)
	} else {
		fmt.Printf("token:  usage unknown（服务端未返回 usage 对象）\n")
	}
	return nil
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

func isUUIDText(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

func runDBMigrate() error {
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
	applied, err := st.Migrate(ctx)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Println("数据库结构已是最新（无待应用迁移）")
		return nil
	}
	for _, m := range applied {
		fmt.Printf("已应用: %03d_%s\n", m.Version, m.Name)
	}
	return nil
}

func runTaskCreate(args []string) error {
	fs := flag.NewFlagSet("task create", flag.ContinueOnError)
	zipPath := fs.String("zip", "", "ZIP 源码包路径")
	gitURL := fs.String("git-url", "", "受控 HTTP/HTTPS Git 仓库地址")
	gitRef := fs.String("ref", "", "Git 分支、Tag 或 Commit（配合 --git-url）")
	baseTaskID := fs.String("base-task", "", "增量复审基线任务编号（可选）")
	goal := fs.String("goal", "", "审计目标描述")
	var analyze, denyRead []string
	fs.Func("analyze", "限定分析对象（目录或文件，可重复）", func(p string) error { analyze = append(analyze, p); return nil })
	fs.Func("deny-read", "明确禁止读取的目录或文件（可重复）", func(p string) error { denyRead = append(denyRead, p); return nil })
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if (*zipPath == "") == (*gitURL == "") || *goal == "" || fs.NArg() != 0 {
		return errUsage
	}
	if *gitRef != "" && *gitURL == "" {
		return fmt.Errorf("%w: --ref 仅支持配合 --git-url 使用", errUsage)
	}
	if *baseTaskID != "" && !isUUIDText(*baseTaskID) {
		return fmt.Errorf("%w: --base-task 须为 36 位 UUID", errUsage)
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
	service := app.Service{Store: st, DataDir: "data"}
	scope := tools.Scope{Analyze: analyze, DenyRead: denyRead}
	var result app.ImportResult
	if *gitURL != "" {
		result, err = service.ImportGitTask(ctx, app.GitScanInput{
			GitURL: *gitURL, GitRef: *gitRef, Goal: *goal, BaseTaskID: *baseTaskID, Scope: scope,
		})
	} else {
		result, err = service.ImportTask(ctx, *zipPath, app.ScanInput{
			Goal: *goal, BaseTaskID: *baseTaskID, Scope: scope,
		})
	}
	if err != nil {
		return err
	}
	task := result.Task
	fmt.Printf("Task 已创建: id=%s 状态=ready 来源=%s 文件数=%d 快照摘要=%s...\n", task.ID, task.SourceKind, result.FileCount, (*task.SourceDigest)[:16])
	if task.GitCommit != nil {
		fmt.Printf("Git 提交: %s\n", *task.GitCommit)
	}
	fmt.Printf("源码目录: %s\n", *task.SourcePath)
	return nil
}

func runTaskList() error {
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
	tasks, err := st.ListTasks(ctx)
	if err != nil {
		return err
	}
	if len(tasks) == 0 {
		fmt.Println("尚无 Task（用 task create 导入源码）")
		return nil
	}
	fmt.Printf("%-38s %-10s %-16s %s\n", "ID", "状态", "创建时间", "目标")
	for _, t := range tasks {
		fmt.Printf("%-38s %-10s %-16s %s\n", t.ID, t.ImportStatus, t.CreatedAt.Local().Format("2006-01-02 15:04"), truncateRunes(t.Goal, 30))
	}
	return nil
}
