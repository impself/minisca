package app

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/workspace"
)

type TaskDetails struct {
	Task  store.Task
	Files []workspace.FileEntry
}

func (s *Service) TaskDetails(ctx context.Context, id string) (TaskDetails, error) {
	task, err := s.Store.GetTask(ctx, id)
	if err != nil {
		return TaskDetails{}, err
	}
	details := TaskDetails{Task: task}
	if task.ImportStatus != "ready" {
		return details, nil
	}
	details.Files, err = s.readyTaskFiles(task)
	return details, err
}

func (s *Service) readyTaskFiles(task store.Task) ([]workspace.FileEntry, error) {
	if task.SourcePath == nil || task.SourceDigest == nil {
		return nil, fmt.Errorf("就绪任务 %s 缺少源码目录或摘要", task.ID)
	}
	taskDir := filepath.Join(s.DataDir, "tasks", task.ID)
	if *task.SourcePath != filepath.ToSlash(filepath.Join(taskDir, "source")) {
		return nil, fmt.Errorf("任务 %s 的源码目录与记录不一致", task.ID)
	}
	return workspace.ReadManifest(filepath.Join(taskDir, "manifest.json"), *task.SourceDigest)
}

// DeleteScan 删除审查会话的持久记录，并清理磁盘上的快照目录。
func (s *Service) DeleteScan(ctx context.Context, id string) error {
	if err := s.Store.DeleteTask(ctx, id); err != nil {
		return err
	}
	if s.DataDir != "" {
		taskDir := filepath.Join(s.DataDir, "tasks", id)
		if err := os.RemoveAll(taskDir); err != nil {
			log.Printf("delete scan %s: remove dir %s: %v", id, taskDir, err)
		}
	}
	return nil
}
