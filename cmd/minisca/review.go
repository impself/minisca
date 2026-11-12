package main

import (
	"context"
	"encoding/json/v2"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/review"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workspace"
)

func reviewCommand(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("review requires run or show")
	}
	flags := flag.NewFlagSet("review run", flag.ContinueOnError)
	id := flags.String("task", "", "就绪任务编号")
	maxCalls := flags.Int("max-calls", 4, "本次调用上限")
	var scope []string
	switch args[0] {
	case "run":
		flags.Func("allow-file", "允许发送的快照内文件路径，可重复指定", func(p string) error { scope = append(scope, p); return nil })
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 0 || !isUUIDText(*id) || len(scope) == 0 {
			return fmt.Errorf("expected --task <taskID> and at least one --allow-file")
		}
	case "show":
		if len(args) != 2 || !isUUIDText(args[1]) {
			return fmt.Errorf("expected review show <runID>")
		}
	default:
		return fmt.Errorf("expected review run or review show <runID>")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	st, err := store.Connect(ctx, cfg.ResolveDSN())
	if err != nil {
		return err
	}
	defer st.Close()
	if args[0] == "show" {
		out, err := st.ReviewJSON(ctx, args[1])
		if err == nil {
			fmt.Println(out)
		}
		return err
	}
	t, err := st.GetTask(ctx, *id)
	if err != nil {
		return err
	}
	if t.ImportStatus != "ready" || t.SourceDigest == nil || t.SourcePath == nil {
		return fmt.Errorf("task has no ready snapshot")
	}
	source := filepath.Join("data", "tasks", t.ID, "source")
	if filepath.ToSlash(source) != *t.SourcePath {
		return fmt.Errorf("task source path mismatch")
	}
	manifest, err := workspace.ReadManifest(filepath.Join(filepath.Dir(source), "manifest.json"), *t.SourceDigest)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	m, err := cfg.ResolveLLM()
	if err != nil {
		return err
	}
	run, err := st.StartReview(ctx, t.ID, *t.SourceDigest, m.Model)
	if err != nil {
		return err
	}
	fmt.Println("run_id:", run)
	rep, runErr := review.Run(ctx, llm.New(m), root, manifest, scope, t.Goal, *maxCalls)
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	status := "completed"
	var failure *string
	if runErr != nil {
		status = "failed"
		failure = new(runErr.Error())
	}
	saveCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	if err := st.FinishReview(saveCtx, run, status, data, failure); err != nil {
		return err
	}
	if runErr != nil {
		return runErr
	}
	fmt.Printf("状态: %s；模型调用 %d 次；源码引用 %d 处\n", rep.Decision.Status, len(rep.Calls), len(rep.Decision.Refs))
	return nil
}
