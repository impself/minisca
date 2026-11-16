package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

type Service struct {
	Store   *store.Store
	DataDir string
	// LLM 非 nil 且运行绑定 run 时，模型请求经真实供应商发送（S25）。
	LLM *llm.Client
	// ModelName 是运行记录登记的模型名（未配置时用 auto-run 占位）。
	ModelName string
	// RoundBudget 是自动执行写入的模型授权总额（累计口径；0 即无发送额度）。
	RoundBudget int
	// autoRun 开启时，导入成功后自动创建运行并经 WorkerHost 执行
	// Python Agent。
	autoRun bool
}

// SetAutoRun 开启导入后自动执行。
func (s *Service) SetAutoRun(on bool) { s.autoRun = on }

type ImportResult struct {
	Task      store.Task
	FileCount int
}

type TaskDetails struct {
	Task  store.Task
	Files []workspace.FileEntry
}

// ErrIdempotencyConflict 表示提交键已绑定不同内容（摘要不一致），拒绝新任务。
var ErrIdempotencyConflict = errors.New("idempotency key conflict")

// Idempotency 是一次提交的幂等身份：Key 来自 Idempotency-Key 头，
// ContentDigest 由压缩包字节与需求原文计算。
type Idempotency struct {
	Key           string
	ContentDigest string
}

func (s *Service) ImportTask(ctx context.Context, zipPath, goal string, idem *Idempotency) (ImportResult, error) {
	var key, digest *string
	if idem != nil {
		key, digest = &idem.Key, &idem.ContentDigest
	}
	task, err := s.Store.CreateTask(ctx, goal, key, digest)
	if errors.Is(err, store.ErrDuplicateTaskKey) {
		existing, gerr := s.Store.GetTaskByIdempotencyKey(ctx, *key)
		if gerr != nil {
			return ImportResult{}, gerr
		}
		if existing.ContentDigest == nil || *existing.ContentDigest != *digest {
			return ImportResult{Task: existing}, ErrIdempotencyConflict
		}
		// 幂等命中：返回原任务，不重复导入、不新增执行。
		return ImportResult{Task: existing}, nil
	}
	if err != nil {
		return ImportResult{}, err
	}
	taskDir := filepath.Join(s.DataDir, "tasks", task.ID)
	snap, err := publishSnapshot(zipPath, taskDir)
	if err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	sourcePath := filepath.ToSlash(filepath.Join(taskDir, "source"))
	if err := s.Store.MarkTaskReady(ctx, task.ID, sourcePath, snap.Digest, len(snap.Files)); err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	task.ImportStatus = "ready"
	task.SourcePath = new(sourcePath)
	task.SourceDigest = new(snap.Digest)
	if s.autoRun {
		go s.autoExecute(ctx, task.ID, snap.Digest)
	}
	return ImportResult{Task: task, FileCount: len(snap.Files)}, nil
}

// autoExecute 在导入完成后自动创建运行并经 WorkerHost 执行 Python
// Agent（RoundBudget 为 0 时无发送额度，报告如实记录证据缺项）。失败
// 不回滚导入，运行状态由终态事务记录为 failed。
func (s *Service) autoExecute(ctx context.Context, taskID, digest string) {
	sessionTimeout := 15 * time.Minute
	if s.RoundBudget > 0 {
		sessionTimeout = 20 * time.Minute
	}
	execCtx, cancel := context.WithTimeout(context.Background(), sessionTimeout)
	defer cancel()
	runID, err := s.Store.StartReview(execCtx, taskID, digest, coalesceStr(s.ModelName, "auto-run"))
	if err != nil {
		return
	}
	// 有发送额度时模型回复可能较慢，上行等待期限随之放宽。
	requestTimeout := 60 * time.Second
	if s.RoundBudget > 0 {
		requestTimeout = 300 * time.Second
	}
	_, _ = s.RunAgentRun(execCtx, "agent/.venv/Scripts/python.exe",
		filepath.Join(s.DataDir, "agent-work"), taskID, tools.Scope{},
		30*time.Second, requestTimeout, runID, s.RoundBudget)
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
	if task.SourcePath == nil || task.SourceDigest == nil {
		return TaskDetails{}, fmt.Errorf("就绪任务 %s 缺少源码目录或摘要", id)
	}
	taskDir := filepath.Join(s.DataDir, "tasks", task.ID)
	if *task.SourcePath != filepath.ToSlash(filepath.Join(taskDir, "source")) {
		return TaskDetails{}, fmt.Errorf("任务 %s 的源码目录与记录不一致", id)
	}
	details.Files, err = workspace.ReadManifest(filepath.Join(taskDir, "manifest.json"), *task.SourceDigest)
	if err != nil {
		return TaskDetails{}, err
	}
	return details, nil
}

func publishSnapshot(zipPath, taskDir string) (*workspace.Snapshot, error) {
	staging := filepath.Join(taskDir, "source.staging")
	snap, err := workspace.ImportZip(zipPath, staging, workspace.DefaultLimits())
	if err != nil {
		return nil, err
	}
	if err := os.Rename(staging, filepath.Join(taskDir, "source")); err != nil {
		return nil, fmt.Errorf("发布源码目录失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "manifest.json"), snap.JSON, 0o644); err != nil {
		return nil, fmt.Errorf("保存文件清单失败：%w", err)
	}
	return snap, nil
}

func (s *Service) failImport(ctx context.Context, id, taskDir string, cause error) error {
	if err := s.Store.MarkTaskFailed(ctx, id, cause.Error()); err != nil {
		// 状态提交结果不明时保留源码，供后续查询核对。
		return errors.Join(cause, err)
	}
	if err := os.RemoveAll(taskDir); err != nil {
		return errors.Join(cause, fmt.Errorf("清理任务 %s 的导入目录失败：%w", id, err))
	}
	return fmt.Errorf("导入任务 %s 失败：%w", id, cause)
}
