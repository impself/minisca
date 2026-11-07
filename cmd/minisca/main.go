package main

import (
	"context"
	"fmt"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"log"
	"os"
	"time"
)

func usage() {
	fmt.Fprintln(os.Stderr, `minisca - 多 Agent 代码审计内核

用法:
  minisca <command> [args]

命令:
  llm test    测试 LLM 连通性（真实调用一次，打印回复/耗时/token）
  db migrate  执行未应用的数据库迁移
  help        显示本帮助`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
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
