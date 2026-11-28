package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
)

func TestWorkerRetryCommand(t *testing.T) {
	addr := os.Getenv("MINISCA_TEST_REDIS_ADDR")
	if addr == "" {
		t.Skip("设置 MINISCA_TEST_REDIS_ADDR 后验证重新投递命令")
	}
	t.Setenv("MINISCA_REDIS_ADDR", addr)
	t.Setenv("MINISCA_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	opt := asynq.RedisClientOpt{Addr: addr}
	c := asynq.NewClient(opt)
	defer c.Close()
	queue := scanflow.TopicWorkReady
	task, err := c.EnqueueContext(t.Context(), asynq.NewTask(queue, nil), asynq.Queue(queue))
	if err != nil {
		t.Fatal(err)
	}
	i := asynq.NewInspector(opt)
	defer i.Close()
	defer i.DeleteTask(queue, task.ID)

	args := []string{"worker", "retry", task.ID}
	if err := run(args); err == nil {
		t.Fatal("等待中的消息不应重新投递")
	}
	if err := i.ArchiveTask(queue, task.ID); err != nil {
		t.Fatal(err)
	}
	if err := run(args); err != nil {
		t.Fatal(err)
	}
	info, err := i.GetTaskInfo(queue, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if info.State != asynq.TaskStatePending {
		t.Fatalf("重新投递后应为 pending，实际 %s", info.State)
	}
}
