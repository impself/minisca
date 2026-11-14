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
	case "serve":
		return runServe(args[1:])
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
				if len(args) == 3 {
					return runTaskShow(args[2])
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
  review run --task <taskID> --allow-file <path> [--allow-file <path>] [--max-calls 4]
              使用单 Agent 审查指定源码并保存技术报告
  review show <runID>  导出报告、读取记录和调用用量
  serve [--addr 127.0.0.1:8080]
              启动本地 Web 服务，查询已保存的会话
  llm test    测试 LLM 连通性（真实调用一次，打印回复/耗时/token）
  db migrate  执行未应用的数据库迁移
  task create --zip <file> --goal <text>
              安全导入源码 ZIP 并创建 Task
  task list   列出全部 Task 与导入状态
  task show <taskID>
              查询 Task 目标、源码摘要与文件清单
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
	goal := fs.String("goal", "", "审计目标描述")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %w", errUsage, err)
	}
	if *zipPath == "" || *goal == "" || fs.NArg() != 0 {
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
	service := app.Service{Store: st, DataDir: "data"}
	result, err := service.ImportTask(ctx, *zipPath, *goal, nil)
	if err != nil {
		return err
	}
	task := result.Task
	fmt.Printf("Task 已创建: id=%s 状态=ready 文件数=%d 快照摘要=%s...\n", task.ID, result.FileCount, (*task.SourceDigest)[:16])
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

func runTaskShow(id string) error {
	if !isUUIDText(id) {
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
	service := app.Service{Store: st, DataDir: "data"}
	details, err := service.TaskDetails(ctx, id)
	if err != nil {
		return err
	}
	task := details.Task
	fmt.Printf("Task %s\n", task.ID)
	fmt.Printf("状态:     %s\n", task.ImportStatus)
	fmt.Printf("目标:     %s\n", task.Goal)
	fmt.Printf("创建时间: %s\n", task.CreatedAt.Local().Format("2006-01-02 15:04:05"))
	if task.SourcePath != nil {
		fmt.Printf("源码目录: %s\n", *task.SourcePath)
	}
	if task.SourceDigest != nil {
		fmt.Printf("快照摘要: %s\n", *task.SourceDigest)
	}
	if task.ImportError != nil {
		fmt.Printf("失败原因: %s\n", *task.ImportError)
	}
	if task.ImportStatus != "ready" {
		return nil
	}
	fmt.Printf("文件清单: %d 个文件\n", len(details.Files))
	const maxShow = 50
	for i, entry := range details.Files {
		if i >= maxShow {
			fmt.Printf("  ... 其余 %d 个文件省略\n", len(details.Files)-maxShow)
			return nil
		}
		fmt.Printf("  %-48s %8d B\n", entry.Path, entry.Bytes)
	}
	return nil
}
