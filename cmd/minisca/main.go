package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workspace"
)

func usage() {
	fmt.Fprintln(os.Stderr, `minisca - 多 Agent 代码审计内核

用法:
  minisca <command> [args]

命令:
  review run --task <taskID> --allow-file <path> [--allow-file <path>] [--max-calls 4]
              使用单 Agent 审查指定源码并保存技术报告
  review show <runID>  导出报告、读取记录和调用用量
  llm test    测试 LLM 连通性（真实调用一次，打印回复/耗时/token）
  db migrate  执行未应用的数据库迁移
  task create --zip <file> --goal <text>
              安全导入源码 ZIP 并创建 Task
  task list   列出全部 Task 与导入状态
  task show <taskID>
              查询 Task 目标、源码摘要与文件清单
  help        显示本帮助`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "review":
		if err := reviewCommand(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
	case "llm":
		if len(os.Args) == 3 && os.Args[2] == "test" {
			runLLMTest()
			return
		}
	case "db":
		if len(os.Args) == 3 && os.Args[2] == "migrate" {
			runDBMigrate()
			return
		}
	case "task":
		if len(os.Args) >= 3 {
			switch os.Args[2] {
			case "create":
				runTaskCreate(os.Args[3:])
				return
			case "list":
				if len(os.Args) == 3 {
					runTaskList()
					return
				}
			case "show":
				if len(os.Args) == 4 {
					runTaskShow(os.Args[3])
					return
				}
			}
		}
	case "help":
		if len(os.Args) == 2 {
			usage()
			return
		}
	}
	usage()
	os.Exit(2)
}

// runLLMTest: config.Load → ResolveLLM → llm.New → 计时调 Chat →
// 打四行：模型名 / 回复(截断200字符) / 耗时ms / token用量（区分 known/unknown）；
// 错误→stderr+exit 1
func runLLMTest() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	llmCfg, err := cfg.ResolveLLM()
	if err != nil {
		log.Fatal(err)
	}

	client := llm.New(llmCfg)
	start := time.Now()
	reply, err := client.Chat(context.Background(), "只回复两个字符：OK")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	fmt.Printf("模型:   %s\n", llmCfg.Model)
	fmt.Printf("回复:   %s\n", truncateRunes(reply.Content, 200))
	fmt.Printf("耗时:   %v\n", time.Since(start).Round(time.Millisecond))
	if reply.Usage != nil {
		fmt.Printf("token:  prompt=%d completion=%d (usage: known)\n", reply.Usage.PromptTokens, reply.Usage.CompletionTokens)
	} else {
		fmt.Printf("token:  usage unknown（服务端未返回 usage 对象）\n")
	}
}

// truncateRunes 按 rune 截断——中文按字节切会切出乱码。
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "..."
	}
	return s
}

// 命令行只接受带连字符的 36 字符 UUID。
func isUUIDText(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

// runDBMigrate: config.Load → ResolveDSN → store.Connect → Migrate →
// 打印本次应用的迁移；无待应用时输出已是最新。错误→stderr+exit 1。
// Ctrl+C 中途杀进程也安全：单事务迁移，数据库会回滚到执行前状态。
func runDBMigrate() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}

	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer st.Close()

	applied, err := st.Migrate(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(applied) == 0 {
		fmt.Println("数据库结构已是最新（无待应用迁移）")
		return
	}
	for _, m := range applied {
		fmt.Printf("已应用: %03d_%s\n", m.Version, m.Name)
	}
}

// runTaskCreate 实现导入目录协议（方案 A）：
// 插入 importing 行 → staging 目录导入校验 → 原子 rename 发布 source/ →
// 写 manifest.json → 更新 ready。任何失败：行标记 failed + 删除整个 task 目录。
// 崩溃窗口（进程被杀）：行停在 importing，无孤儿"ready"假象，目录可整体删除重建。
func runTaskCreate(args []string) {
	fs := flag.NewFlagSet("task create", flag.ContinueOnError)
	zipPath := fs.String("zip", "", "ZIP 源码包路径")
	goal := fs.String("goal", "", "审计目标描述")
	if err := fs.Parse(args); err != nil {
		usage()
		os.Exit(2)
	}
	if *zipPath == "" || *goal == "" || fs.NArg() != 0 {
		usage()
		os.Exit(2)
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer st.Close()

	task, err := st.CreateTask(ctx, *goal)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	taskDir := filepath.Join("data", "tasks", task.ID)
	staging := filepath.Join(taskDir, "source.staging")
	// DB 里保存的路径统一用 `/` 分隔，与 taskDir 单一来源，避免两处手写漂移。
	relSource := filepath.ToSlash(filepath.Join(taskDir, "source"))

	// fail 统一失败路径：登记失败原因（尽力而为）→ 清理目录 → 退出 1。
	// MarkTaskFailed 也失败时行留在 importing，等同崩溃窗口语义；但若行实际
	// 已 ready（UPDATE 已提交但响应丢失），删除目录会制造"ready 却无源码"的
	// 假象，此时保留目录待人工核对。
	fail := func(err error) {
		if ferr := st.MarkTaskFailed(ctx, task.ID, err.Error()); ferr != nil {
			if g, gerr := st.GetTask(ctx, task.ID); gerr == nil && g.ImportStatus == "ready" {
				fmt.Fprintf(os.Stderr, "task %s 可能已 ready（登记失败: %v）；目录保留待人工核对\n", task.ID, ferr)
				os.Exit(1)
			}
		}
		_ = os.RemoveAll(taskDir)
		fmt.Fprintf(os.Stderr, "task %s 导入失败: %v\n", task.ID, err)
		os.Exit(1)
	}

	snap, err := workspace.ImportZip(*zipPath, staging, workspace.DefaultLimits())
	if err != nil {
		fail(err)
	}
	// 同卷 rename：要么出现完整的 source/，要么什么都没有。
	if err := os.Rename(staging, filepath.Join(taskDir, "source")); err != nil {
		fail(fmt.Errorf("publish source dir: %w", err))
	}
	if err := os.WriteFile(filepath.Join(taskDir, "manifest.json"), snap.JSON, 0o644); err != nil {
		fail(fmt.Errorf("write manifest: %w", err))
	}
	if err := st.MarkTaskReady(ctx, task.ID, relSource, snap.Digest); err != nil {
		fail(err)
	}

	fmt.Printf("Task 已创建: id=%s 状态=ready 文件数=%d 快照摘要=%s...\n",
		task.ID, len(snap.Files), snap.Digest[:16])
	fmt.Printf("源码目录: %s\n", relSource)
}

// runTaskList: 全部 Task 一览。M2 起 run 存在后在每行附加最近一次 run 状态。
func runTaskList() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer st.Close()

	tasks, err := st.ListTasks(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(tasks) == 0 {
		fmt.Println("尚无 Task（用 task create 导入源码）")
		return
	}
	fmt.Printf("%-38s %-10s %-16s %s\n", "ID", "状态", "创建时间", "目标")
	for _, t := range tasks {
		fmt.Printf("%-38s %-10s %-16s %s\n",
			t.ID, t.ImportStatus,
			t.CreatedAt.Local().Format("2006-01-02 15:04"),
			truncateRunes(t.Goal, 30))
	}
}

// runTaskShow: 单个 Task 详情 + manifest 文件清单（存在时）。
func runTaskShow(id string) {
	if !isUUIDText(id) {
		usage()
		os.Exit(2)
	}
	cfg, err := config.Load()
	if err != nil {
		log.Fatal(err)
	}
	ctx := context.Background()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer st.Close()

	task, err := st.GetTask(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrTaskNotFound) {
			fmt.Fprintf(os.Stderr, "task %s 不存在\n", id)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}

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
		return
	}
	if task.SourcePath == nil || task.SourceDigest == nil {
		log.Fatal("就绪任务缺少快照路径或摘要")
	}

	manifestPath := filepath.Join(filepath.Dir(filepath.FromSlash(*task.SourcePath)), "manifest.json")
	entries, err := workspace.ReadManifest(manifestPath, *task.SourceDigest)
	if err != nil {
		log.Fatalf("文件清单核验失败: %v", err)
	}
	fmt.Printf("文件清单: %d 个文件\n", len(entries))
	const maxShow = 50
	for i, e := range entries {
		if i >= maxShow {
			fmt.Printf("  ... 其余 %d 个文件省略\n", len(entries)-maxShow)
			return
		}
		fmt.Printf("  %-48s %8d B\n", e.Path, e.Bytes)
	}
}
