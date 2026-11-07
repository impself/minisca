package main

import (
	"context"
	"fmt"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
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
