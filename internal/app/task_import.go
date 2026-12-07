package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

type ImportResult struct {
	Task      store.Task
	FileCount int
}

type ScanInput struct {
	Goal       string
	Key        string
	SourceKind string
	GitURL     string
	GitRef     string
	GitCommit  string
	ProjectID  string
	BaseTaskID string
	SkillIDs   []string
	Scope      tools.Scope
}

// ErrIdempotencyConflict 表示提交键已绑定不同内容（摘要不一致），拒绝新任务。
var ErrIdempotencyConflict = errors.New("idempotency key conflict")

// ImportTask 保存用户原文供展示，自动执行时将所选技能指令并入 Agent 目标。
func (s *Service) ImportTask(ctx context.Context, zipPath string, input ScanInput) (ImportResult, error) {
	if input.Key == "" {
		return s.importTask(ctx, zipPath, input, "")
	}
	digest, err := contentDigest(zipPath, input)
	if err != nil {
		return ImportResult{}, err
	}
	if result, err := s.reuseImport(ctx, input.Key, digest); !errors.Is(err, store.ErrTaskNotFound) {
		return result, err
	}
	return s.importTask(ctx, zipPath, input, digest)
}

func (s *Service) importTask(ctx context.Context, zipPath string, input ScanInput, digest string) (ImportResult, error) {
	taskInput := store.TaskInput{
		Goal:          input.Goal,
		SourceKind:    input.SourceKind,
		AnalyzePaths:  input.Scope.Analyze,
		DenyReadPaths: input.Scope.DenyRead,
		StartPending:  s.autoRun,
	}
	if input.GitURL != "" {
		taskInput.GitURL = new(input.GitURL)
	}
	if input.GitRef != "" {
		taskInput.GitRef = new(input.GitRef)
	}
	if input.GitCommit != "" {
		taskInput.GitCommit = new(input.GitCommit)
	}
	if input.ProjectID != "" {
		taskInput.ProjectID = new(input.ProjectID)
	}
	if input.BaseTaskID != "" {
		taskInput.BaseTaskID = new(input.BaseTaskID)
	}
	if input.Key != "" {
		taskInput.IdempotencyKey = &input.Key
		taskInput.ContentDigest = &digest
	}
	var baseDetails TaskDetails
	if input.BaseTaskID != "" {
		var berr error
		baseDetails, berr = s.TaskDetails(ctx, input.BaseTaskID)
		if berr != nil {
			if errors.Is(berr, store.ErrTaskNotFound) {
				return ImportResult{}, ErrBaseTaskNotReady
			}
			return ImportResult{}, berr
		}
		if baseDetails.Task.ImportStatus != "ready" {
			return ImportResult{}, ErrBaseTaskNotReady
		}
	}
	runInput, err := s.prepareReviewInput(ctx, store.ReviewRunInput{
		ComposedGoal: input.Goal,
	}, input.SkillIDs)
	if err != nil {
		return ImportResult{}, err
	}
	task, err := s.Store.CreateTask(ctx, taskInput)
	if errors.Is(err, store.ErrDuplicateTaskKey) {
		return s.reuseImport(ctx, input.Key, digest)
	}
	if err != nil {
		return ImportResult{}, err
	}
	taskDir := filepath.Join(s.DataDir, "tasks", task.ID)
	snap, err := publishSnapshot(zipPath, taskDir)
	if err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	paths := make([]string, 0, len(snap.Files))
	for _, file := range snap.Files {
		paths = append(paths, file.Path)
	}
	var (
		diffSummary  *store.SnapshotDiffSummary
		analyzePaths = input.Scope.Analyze
	)
	if input.BaseTaskID != "" {
		var changed []string
		diffSummary, changed, err = buildIncrementalDiff(ctx, baseDetails.Task, baseDetails.Files, snap, taskDir, input.GitCommit, input.Scope.DenyRead)
		if err != nil {
			return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
		}
		if len(analyzePaths) == 0 {
			analyzePaths = changed
		}
	}
	effectiveScope := tools.Scope{Focus: input.Scope.Focus, Analyze: analyzePaths, DenyRead: input.Scope.DenyRead}
	if err := effectiveScope.Validate(paths); err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	sourcePath := filepath.ToSlash(filepath.Join(taskDir, "source"))
	if err := s.Store.MarkTaskReadyWithDiff(ctx, task.ID, sourcePath, snap.Digest, len(snap.Files), analyzePaths, diffSummary); err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	task.ImportStatus = "ready"
	task.SourcePath = new(sourcePath)
	task.SourceDigest = new(snap.Digest)
	task.AnalyzePaths = analyzePaths
	task.DiffSummary = diffSummary
	if s.autoRun {
		if diffSummary != nil {
			runInput.ComposedGoal += formatIncrementalGoalHint(diffSummary)
		}
		runInput.TaskID, runInput.SnapshotDigest = task.ID, snap.Digest
		s.goRun(func() { s.autoExecute(runInput) })
	}
	return ImportResult{Task: task, FileCount: len(snap.Files)}, nil
}

func (s *Service) reuseImport(ctx context.Context, key, digest string) (ImportResult, error) {
	task, err := s.Store.GetTaskByIdempotencyKey(ctx, key)
	if err != nil {
		return ImportResult{}, err
	}
	result := ImportResult{Task: task}
	if task.ContentDigest == nil || *task.ContentDigest != digest {
		return result, ErrIdempotencyConflict
	}
	return result, nil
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
