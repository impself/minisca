package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

type Service struct {
	Store   *store.Store
	DataDir string
	// LLM 非 nil 且运行绑定 run 时，模型请求经真实供应商发送。
	LLM *llm.Client
	// ModelName 是运行记录登记的模型名（未配置时用 auto-run 占位）。
	ModelName string
	// LLMConfig 是解析后的基础配置；APIKey 只在内存中，按 profile 构造
	// 客户端时仍取自这里，不写入数据库或日志。
	LLMConfig config.LLMConfig
	// autoRun 开启时，导入成功后自动创建运行并经 WorkerHost 执行
	// Python Agent。
	autoRun bool
}

// SetAutoRun 开启导入后自动执行。
func (s *Service) SetAutoRun(on bool) { s.autoRun = on }

// MaxSkillsPerRun 单次审查允许选用的技能数上限。
const MaxSkillsPerRun = 3

// ErrSkillPayload 表示选用的技能不存在或总量超限。
var ErrSkillPayload = errors.New("invalid skill selection")

// ComposeGoalWithSkills 把选用技能的调查指令并入执行目标；随 goal
// 持久化，报告材料与历史可查。指令总量设字节上限，防止材料超限。
func (s *Service) ComposeGoalWithSkills(ctx context.Context, goal string, skillIDs []string) (string, error) {
	if len(skillIDs) == 0 {
		return goal, nil
	}
	if len(skillIDs) > MaxSkillsPerRun {
		return "", fmt.Errorf("%w: 最多选用 %d 个技能", ErrSkillPayload, MaxSkillsPerRun)
	}
	skills, err := s.Store.SkillsByIDs(ctx, skillIDs)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrSkillPayload, err)
	}
	var b strings.Builder
	b.WriteString(goal)
	for _, skill := range skills {
		b.WriteString("\n\n[技能 · ")
		b.WriteString(skill.Title)
		b.WriteString("]\n")
		b.WriteString(skill.Instructions)
	}
	if len([]byte(b.String())) > 60_000 {
		return "", fmt.Errorf("%w: 技能指令总量超出执行目标上限", ErrSkillPayload)
	}
	return b.String(), nil
}

// ErrTaskNotReady 表示任务的源码尚未就绪，不能发起新运行。
var ErrTaskNotReady = errors.New("task not ready")

// ErrRunInProgress 表示该任务已有进行中的运行，需等待终态后再发起。
var ErrRunInProgress = errors.New("run already in progress")

type ImportResult struct {
	Task      store.Task
	FileCount int
}

type TaskDetails struct {
	Task  store.Task
	Files []workspace.FileEntry
}

type ScanInput struct {
	Goal     string
	Key      string
	SkillIDs []string
	Scope    tools.Scope
}

// ErrIdempotencyConflict 表示提交键已绑定不同内容（摘要不一致），拒绝新任务。
var ErrIdempotencyConflict = errors.New("idempotency key conflict")

// ImportTask 导入源码并创建任务。skillIDs 选用的 Agent 技能：goal 保存
// 用户原文供展示，技能指令在自动执行时并入 Agent 执行目标。
func (s *Service) ImportTask(ctx context.Context, zipPath string, input ScanInput) (ImportResult, error) {
	composed, err := s.ComposeGoalWithSkills(ctx, input.Goal, input.SkillIDs)
	if err != nil {
		return ImportResult{}, err
	}
	taskInput := store.TaskInput{Goal: input.Goal, AnalyzePaths: input.Scope.Analyze,
		DenyReadPaths: input.Scope.DenyRead, StartPending: s.autoRun}
	if input.Key != "" {
		digest, err := contentDigest(zipPath, input)
		if err != nil {
			return ImportResult{}, err
		}
		taskInput.IdempotencyKey = &input.Key
		taskInput.ContentDigest = &digest
	}
	task, err := s.Store.CreateTask(ctx, taskInput)
	if errors.Is(err, store.ErrDuplicateTaskKey) {
		existing, gerr := s.Store.GetTaskByIdempotencyKey(ctx, input.Key)
		if gerr != nil {
			return ImportResult{}, gerr
		}
		if existing.ContentDigest == nil || *existing.ContentDigest != *taskInput.ContentDigest {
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
	paths := make([]string, 0, len(snap.Files))
	for _, file := range snap.Files {
		paths = append(paths, file.Path)
	}
	if err := input.Scope.Validate(paths); err != nil {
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
		go s.autoExecute(task.ID, snap.Digest, composed)
	}
	return ImportResult{Task: task, FileCount: len(snap.Files)}, nil
}

// autoExecute 在导入完成后自动创建运行并执行（未配置模型时请求按无
// 发送资格登记，报告如实记录）。失败不回滚导入，运行状态由终态事务
// 记录为 failed。
func (s *Service) autoExecute(taskID, digest, composedGoal string) {
	runID, err := s.Store.StartReview(context.Background(), taskID, digest,
		coalesceStr(s.ModelName, "auto-run"), "", "", store.RunIdempotency{})
	if err != nil {
		log.Printf("auto execute: create run of task %s: %v", taskID, err)
		if saveErr := s.Store.FailPendingScan(context.Background(), taskID, "未能启动审查"); saveErr != nil {
			log.Printf("auto execute: record startup failure for %s: %v", taskID, saveErr)
		}
		return
	}
	s.executeRun(taskID, composedGoal, runID)
}

// StartFollowUpRun 在既有任务的快照上按用户补充的重点（可附技能）创建
// 并异步执行新运行，关联最近一次运行作为父运行。focus 保存原文；执行
// 目标组合任务原文、补充重点与技能指令。idemKey 由提交方生成并绑定提交
// 内容摘要：同键同摘要的重试与双击复用原运行（含运行中与终态，不产生
// 第二次模型调用）；键绑定不同内容返回冲突。换技能或失败后重发同文字
// 都是新的明确提交，携带新键即可执行。
func (s *Service) StartFollowUpRun(ctx context.Context, taskID, focus string, skillIDs []string, idemKey string) (string, bool, error) {
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return "", false, err
	}
	base := details.Task.Goal
	if focus != "" {
		base += "\n本次重点：" + focus
	}
	composed, err := s.ComposeGoalWithSkills(ctx, base, skillIDs)
	if err != nil {
		return "", false, err
	}
	if details.Task.ImportStatus != "ready" || details.Task.SourceDigest == nil {
		return "", false, ErrTaskNotReady
	}
	digest := followUpDigest(focus, skillIDs, *details.Task.SourceDigest)
	if idemKey != "" {
		runID, bound, gerr := s.Store.RunByKey(ctx, taskID, idemKey)
		if gerr != nil && !errors.Is(gerr, store.ErrRunNotFound) {
			return "", false, gerr
		}
		if gerr == nil {
			if bound != digest {
				return "", false, ErrIdempotencyConflict
			}
			return runID, true, nil
		}
	}
	runs, err := s.Store.TaskRuns(ctx, taskID)
	if err != nil {
		return "", false, err
	}
	// 父运行指向最近一次运行；尚无运行（如自动执行未开启）则留空。
	parent := ""
	if len(runs) > 0 {
		parent = runs[0].ID
	}
	runID, err := s.Store.StartReview(ctx, taskID, *details.Task.SourceDigest,
		coalesceStr(s.ModelName, "follow-up"), focus, parent,
		store.RunIdempotency{Key: idemKey, ContentDigest: digest})
	if errors.Is(err, store.ErrDuplicateRunKey) {
		// 并发窗口：同键插入已由另一请求完成，重查取回。
		existing, bound, gerr := s.Store.RunByKey(ctx, taskID, idemKey)
		if gerr != nil {
			return "", false, gerr
		}
		if bound != digest {
			return "", false, ErrIdempotencyConflict
		}
		return existing, true, nil
	}
	if errors.Is(err, store.ErrRunAlreadyRunning) {
		return "", false, ErrRunInProgress
	}
	if err != nil {
		return "", false, err
	}
	go s.executeRun(taskID, composed, runID)
	return runID, false, nil
}

// followUpDigest 汇总一次续审提交的内容：重点原文、技能序列（顺序参与
// 组合目标）与快照摘要。同键不同摘要即不同的提交内容。
func followUpDigest(focus string, skillIDs []string, snapshotDigest string) string {
	h := sha256.New()
	h.Write([]byte(focus))
	h.Write([]byte{0})
	for _, id := range skillIDs {
		h.Write([]byte(id))
		h.Write([]byte{0})
	}
	h.Write([]byte(snapshotDigest))
	return hex.EncodeToString(h.Sum(nil))
}

// executeRun 以 WorkerHost 执行一次已创建的运行；goal 是完整执行目标。
// 独立超时上下文：不随请求生命周期取消，页面关闭不影响后台执行。
func (s *Service) executeRun(taskID, goal, runID string) {
	// 配置了模型时回复可能较慢，等待期限随之放宽。
	sessionTimeout := 15 * time.Minute
	requestTimeout := 60 * time.Second
	if s.LLM != nil {
		sessionTimeout = 20 * time.Minute
		requestTimeout = 300 * time.Second
	}
	execCtx, cancel := context.WithTimeout(context.Background(), sessionTimeout)
	defer cancel()
	_, _ = s.RunAgentRun(execCtx, "agent/.venv/Scripts/python.exe",
		filepath.Join(s.DataDir, "agent-work"), taskID, goal, tools.Scope{},
		30*time.Second, requestTimeout, runID)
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
