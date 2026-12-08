package main

import (
	"context"
	"fmt"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
)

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
