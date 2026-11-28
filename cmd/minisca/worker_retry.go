package main

import (
	"fmt"
	"strings"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/scanflow"
)

func runWorkerRetry(id string) error {
	if strings.TrimSpace(id) == "" {
		return errUsage
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	addr, err := cfg.ResolveRedisAddr()
	if err != nil {
		return err
	}
	inspector := asynq.NewInspector(asynq.RedisClientOpt{Addr: addr})
	defer inspector.Close()
	task, err := inspector.GetTaskInfo(scanflow.TopicWorkReady, id)
	if err != nil {
		return fmt.Errorf("查询队列消息 %s: %w", id, err)
	}
	if task.State != asynq.TaskStateArchived {
		return fmt.Errorf("消息 %s 当前为 %s，只能重新投递已归档的消息", id, task.State)
	}
	if err := inspector.RunTask(task.Queue, task.ID); err != nil {
		return fmt.Errorf("重新投递消息 %s: %w", id, err)
	}
	fmt.Printf("已重新投递消息 %s\n", id)
	return nil
}
