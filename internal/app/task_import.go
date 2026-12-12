package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

type ImportResult struct {
	Task      store.Task
	FileCount int
}

type ScanInput struct {
	Goal         string
	Key          string
	SourceKind   string
	GitURL       string
	GitRef       string
	GitCommit    string
	ProjectID    string
	BaseTaskID   string
	SkillIDs     []string
	Scope        tools.Scope
	githubReview bool
	githubDiff   *store.SnapshotDiffSummary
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
	staged, err := s.stageImport(ctx, task.ID, zipPath, taskDir, input, baseDetails)
	if err != nil {
		return ImportResult{Task: task}, s.failImport(ctx, task.ID, taskDir, err)
	}
	task.ImportStatus = "ready"
	task.SourcePath = new(staged.sourcePath)
	task.SourceDigest = new(staged.digest)
	task.AnalyzePaths = staged.analyzePaths
	task.DiffSummary = staged.diff
	if s.autoRun {
		if staged.diff != nil {
			if staged.diff.Unchanged {
				runInput.ComposedGoal += "\n当前源码快照与上一版完全一致。"
			} else if staged.diff.ExpandedReason != "" {
				runInput.ComposedGoal += "\n审查范围已更新：" + staged.diff.ExpandedReason
			} else if staged.diff.BaseTaskID != "" {
				runInput.ComposedGoal += formatIncrementalGoalHint(staged.diff)
			}
		}
		runInput.TaskID, runInput.SnapshotDigest = task.ID, staged.digest
		s.goRun(func() { s.autoExecute(runInput) })
	}
	return ImportResult{Task: task, FileCount: staged.fileCount}, nil
}

// stagedImport 是快照发布并登记就绪后，回填到任务记录上的结果。
type stagedImport struct {
	sourcePath   string
	digest       string
	fileCount    int
	analyzePaths []string
	diff         *store.SnapshotDiffSummary
}

// stageImport 依次发布源码快照、计算增量差异、校验范围并登记任务就绪。
// 任一步失败即返回，任务目录与失败状态由调用方统一清理。
func (s *Service) stageImport(ctx context.Context, taskID, zipPath, taskDir string, input ScanInput, base TaskDetails) (stagedImport, error) {
	snap, err := publishSnapshot(zipPath, taskDir)
	if err != nil {
		return stagedImport{}, err
	}
	paths := make([]string, 0, len(snap.Files))
	for _, file := range snap.Files {
		paths = append(paths, file.Path)
	}
	diffSummary := input.githubDiff
	analyzePaths := input.Scope.Analyze
	if input.BaseTaskID != "" {
		var changed []string
		diffSummary, changed, err = buildIncrementalDiff(ctx, base.Task, base.Files, snap, taskDir, input.GitCommit, input.Scope.DenyRead)
		if input.githubReview && errors.Is(err, ErrNoChangedFiles) {
			_, _, deleted := diffSnapshots(base.Files, snap.Files)
			diffSummary = &store.SnapshotDiffSummary{BaseTaskID: base.Task.ID, HeadCommit: input.GitCommit, Added: []string{}, Modified: []string{}, Deleted: deleted}
			if base.Task.GitCommit != nil {
				diffSummary.BaseCommit = *base.Task.GitCommit
			}
			if len(deleted) == 0 && base.Task.SourceDigest != nil && *base.Task.SourceDigest == snap.Digest {
				diffSummary.Unchanged = true
			} else {
				diffSummary.ExpandedReason = "本次没有可单独检查的新增或修改文件，扩大到全量审查"
			}
			err = nil
		}
		if err != nil {
			return stagedImport{}, err
		}
		if input.githubReview && !diffSummary.Unchanged && diffSummary.ExpandedReason == "" && (len(diffSummary.Deleted) > 0 || diffSummary.AffectedEntrypointsStatus != "complete") {
			diffSummary.ExpandedReason = "包含文件删除或无法完整识别受影响入口，扩大到全量审查"
		}
		if diffSummary.ExpandedReason == "" && len(analyzePaths) == 0 {
			analyzePaths = changed
		}
		if diffSummary.ExpandedReason == "" && input.githubDiff != nil {
			diffSummary.ChangedLines = input.githubDiff.ChangedLines
		}
	}
	resolvedScope := tools.Scope{Focus: input.Scope.Focus, Analyze: analyzePaths, DenyRead: input.Scope.DenyRead}
	if err := resolvedScope.Validate(paths); err != nil {
		return stagedImport{}, err
	}
	sourcePath := filepath.ToSlash(filepath.Join(taskDir, "source"))
	if err := s.Store.MarkTaskReadyWithDiff(ctx, taskID, sourcePath, snap.Digest, len(snap.Files), analyzePaths, diffSummary); err != nil {
		return stagedImport{}, err
	}
	return stagedImport{
		sourcePath:   sourcePath,
		digest:       snap.Digest,
		fileCount:    len(snap.Files),
		analyzePaths: analyzePaths,
		diff:         diffSummary,
	}, nil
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
	target := filepath.Join(taskDir, "source")
	if err := publishDir(staging, target); err != nil {
		return nil, fmt.Errorf("发布源码目录失败：%w", err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "manifest.json"), snap.JSON, 0o644); err != nil {
		return nil, fmt.Errorf("保存文件清单失败：%w", err)
	}
	return snap, nil
}

// publishDir 将暂存目录发布为正式源码目录：Windows 下防病毒/索引器会短暂锁定刚解压的目录句柄，
// 先以指数退避重试 os.Rename，仍遇权限拒绝时兜底复制发布并尽力清理 staging。
func publishDir(staging, target string) error {
	var err error
	for _, wait := range []time.Duration{0, 25 * time.Millisecond, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond} {
		if wait > 0 {
			time.Sleep(wait)
		}
		err = os.Rename(staging, target)
		if err == nil || !errors.Is(err, fs.ErrPermission) {
			return err
		}
	}
	if runtime.GOOS != "windows" {
		return err
	}
	if _, statErr := os.Lstat(target); statErr == nil {
		return err
	}
	if copyErr := copyRegularDir(staging, target); copyErr != nil {
		_ = os.RemoveAll(target)
		return err
	}
	_ = os.RemoveAll(staging)
	return nil
}

func copyRegularDir(src, dst string) error {
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		outPath := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(outPath, 0o755)
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unexpected non-regular file in staging: %s", rel)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			_ = out.Close()
			return err
		}
		return out.Close()
	})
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
