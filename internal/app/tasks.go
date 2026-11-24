package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	// thinking 缓存各会话当前在途模型调用的思考文本，供 SSE 实时推送。
	thinking liveThinkingHub
	// runCancels 记录本进程内在途运行的取消函数，供手动中止审查立即停止在途请求与子进程。
	runCancels struct {
		mu sync.Mutex
		m  map[string]context.CancelFunc
	}
}

// ErrRunNotRunning 表示目标运行未处于 running 状态，不能执行手动中止。
var ErrRunNotRunning = errors.New("run is not running")

func (s *Service) registerRunCancel(runID string, cancel context.CancelFunc) {
	s.runCancels.mu.Lock()
	if s.runCancels.m == nil {
		s.runCancels.m = make(map[string]context.CancelFunc)
	}
	s.runCancels.m[runID] = cancel
	s.runCancels.mu.Unlock()
}

func (s *Service) unregisterRunCancel(runID string) {
	s.runCancels.mu.Lock()
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
}

func (s *Service) triggerRunCancel(runID string) {
	s.runCancels.mu.Lock()
	cancel := s.runCancels.m[runID]
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
	if cancel != nil {
		cancel()
	}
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

// ErrRunInProgress 表示该任务已有进行中或暂停待确认的运行，需处理完毕后再发起。
var ErrRunInProgress = errors.New("run already in progress")

// ErrRunNotPaused 表示目标运行当前未处于暂停状态。
var ErrRunNotPaused = errors.New("run is not paused")

// ErrBudgetIncrementRequired 表示恢复暂停的运行需要追加预算或选择不限额度。
var ErrBudgetIncrementRequired = errors.New("budget increment required")

// ErrCheckpointMissing 表示暂停的运行缺少可恢复的检查点。
var ErrCheckpointMissing = errors.New("checkpoint missing")

type ImportResult struct {
	Task      store.Task
	FileCount int
}

type TaskDetails struct {
	Task  store.Task
	Files []workspace.FileEntry
}

type ScanInput struct {
	Goal      string
	Key       string
	SkillIDs  []string
	Scope     tools.Scope
	MaxCalls  int
	MaxTokens int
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
		go s.autoExecute(task.ID, snap.Digest, composed, input.MaxCalls, input.MaxTokens)
	}
	return ImportResult{Task: task, FileCount: len(snap.Files)}, nil
}

// autoExecute 在导入完成后自动创建运行并执行（未配置模型时请求按无
// 发送资格登记，报告如实记录）。失败不回滚导入，运行状态由终态事务
// 记录为 failed。
func (s *Service) autoExecute(taskID, digest, composedGoal string, maxCalls, maxTokens int) {
	_, modelName := s.resolveScanLLM(context.Background())
	runID, err := s.Store.StartReviewWithBudget(context.Background(), taskID, digest,
		coalesceStr(modelName, "auto-run"), "", "", composedGoal, maxCalls, maxTokens, store.RunIdempotency{})
	if err != nil {
		log.Printf("auto execute: create run of task %s: %v", taskID, err)
		if saveErr := s.Store.FailPendingScan(context.Background(), taskID, "未能启动审查"); saveErr != nil {
			log.Printf("auto execute: record startup failure for %s: %v", taskID, saveErr)
		}
		return
	}
	s.executeRun(taskID, composedGoal, runID, RunOptions{
		MaxCalls:      maxCalls,
		MaxTokens:     maxTokens,
		PauseOnBudget: true,
	})
}

// StartFollowUpRun 在既有任务的快照上按用户补充的重点（可附技能）创建
// 并异步执行新运行，关联最近一次运行作为父运行。focus 保存原文；执行
// 目标组合任务原文、补充重点与技能指令。idemKey 由提交方生成并绑定提交
// 内容摘要：同键同摘要的重试与双击复用原运行（含运行中与终态，不产生
// 第二次模型调用）；键绑定不同内容返回冲突。换技能或失败后重发同文字
// 都是新的明确提交，携带新键即可执行。
func (s *Service) StartFollowUpRun(ctx context.Context, taskID, focus string, skillIDs []string, idemKey string, maxCalls, maxTokens int) (string, bool, error) {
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
	digest := followUpDigest(focus, skillIDs, *details.Task.SourceDigest, maxCalls, maxTokens)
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
	for _, r := range runs {
		if r.Status == "running" || r.Status == "paused" {
			return "", false, ErrRunInProgress
		}
	}
	// 父运行指向最近一次运行；尚无运行（如自动执行未开启）则留空。
	parent := ""
	if len(runs) > 0 {
		parent = runs[0].ID
	}
	_, modelName := s.resolveScanLLM(ctx)
	runID, err := s.Store.StartReviewWithBudget(ctx, taskID, *details.Task.SourceDigest,
		coalesceStr(modelName, "follow-up"), focus, parent, composed, maxCalls, maxTokens,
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
	go s.executeRun(taskID, composed, runID, RunOptions{
		MaxCalls:      maxCalls,
		MaxTokens:     maxTokens,
		PauseOnBudget: true,
	})
	return runID, false, nil
}

// followUpDigest 汇总一次续审提交的内容：重点原文、技能序列（顺序参与
// 组合目标）、快照摘要与预算上限。同键不同摘要即不同的提交内容。
func followUpDigest(focus string, skillIDs []string, snapshotDigest string, maxCalls, maxTokens int) string {
	h := sha256.New()
	h.Write([]byte(focus))
	h.Write([]byte{0})
	for _, id := range skillIDs {
		h.Write([]byte(id))
		h.Write([]byte{0})
	}
	h.Write([]byte(snapshotDigest))
	var budget [16]byte
	binary.BigEndian.PutUint64(budget[:8], uint64(maxCalls))
	binary.BigEndian.PutUint64(budget[8:], uint64(maxTokens))
	h.Write(budget[:])
	return hex.EncodeToString(h.Sum(nil))
}

// executeRun 以 WorkerHost 执行一次已创建的运行；goal 是完整执行目标。
// 独立超时上下文：不随请求生命周期取消，页面关闭不影响后台执行。
// executeRun 以独立超时上下文执行后台审查，不随请求取消而中断。
func (s *Service) executeRun(taskID, goal, runID string, opts RunOptions) {
	// 配置了模型时回复可能较慢，等待期限随之放宽。
	sessionTimeout := 15 * time.Minute
	requestTimeout := 60 * time.Second
	if client, _ := s.resolveScanLLM(context.Background()); client != nil {
		sessionTimeout = 20 * time.Minute
		requestTimeout = 300 * time.Second
	}
	execCtx, cancel := context.WithTimeout(context.Background(), sessionTimeout)
	s.registerRunCancel(runID, cancel)
	defer func() {
		s.unregisterRunCancel(runID)
		cancel()
	}()
	_, _ = s.RunAgentRunWithOptions(execCtx, "agent/.venv/Scripts/python.exe",
		filepath.Join(s.DataDir, "agent-work"), taskID, goal, tools.Scope{},
		30*time.Second, requestTimeout, runID, opts)
}

// CancelRun 手动中止正在运行的审查：先在数据库落为 failed 终态并写入 run.failed 事件，
// 再清除实时思考状态并取消本进程在途的模型请求与 Python 子进程。
func (s *Service) CancelRun(ctx context.Context, taskID, runID string) (store.RunReportResult, error) {
	if _, err := s.TaskDetails(ctx, taskID); err != nil {
		return store.RunReportResult{}, err
	}
	run, err := s.Store.GetRun(ctx, taskID, runID)
	if err != nil {
		return store.RunReportResult{}, err
	}
	if run.Status != "running" {
		return store.RunReportResult{}, ErrRunNotRunning
	}
	reason := "用户手动中止审查"
	res, err := s.Store.FinishRunReport(ctx, runID, "failed", []byte("{}"), &reason)
	if err != nil {
		return store.RunReportResult{}, err
	}
	s.finishLiveThinking(taskID, runID)
	s.triggerRunCancel(runID)
	return res, nil
}

// ResumeRun 为因预算耗尽而暂停的运行追加预算（或解除上限），并从最新检查点恢复后台执行。
func (s *Service) ResumeRun(ctx context.Context, taskID, runID string, addCalls, addTokens int, unlimited bool) (store.Run, error) {
	if !unlimited && addCalls <= 0 && addTokens <= 0 {
		return store.Run{}, ErrBudgetIncrementRequired
	}
	details, err := s.TaskDetails(ctx, taskID)
	if err != nil {
		return store.Run{}, err
	}
	if details.Task.ImportStatus != "ready" {
		return store.Run{}, ErrTaskNotReady
	}
	run, err := s.Store.GetRun(ctx, taskID, runID)
	if err != nil {
		return store.Run{}, err
	}
	if run.Status != "paused" {
		return store.Run{}, ErrRunNotPaused
	}
	if !unlimited && run.MaxCalls > 0 && run.UsedCalls >= run.MaxCalls && addCalls <= 0 {
		return store.Run{}, fmt.Errorf("%w: 调用次数已达上限，需追加次数或选择不限额度", ErrBudgetIncrementRequired)
	}
	if !unlimited && run.MaxCalls == 0 && run.MaxTokens > 0 && addTokens <= 0 {
		return store.Run{}, fmt.Errorf("%w: Token 已达上限，需追加 Token 或选择不限额度", ErrBudgetIncrementRequired)
	}
	cp, err := s.Store.LatestCheckpoint(ctx, taskID, runID)
	if err != nil {
		if errors.Is(err, store.ErrEvidenceNotFound) {
			return store.Run{}, ErrCheckpointMissing
		}
		return store.Run{}, err
	}
	updated, err := s.Store.ResumePausedRun(ctx, taskID, runID, addCalls, addTokens, unlimited)
	if err != nil {
		if errors.Is(err, store.ErrRunNotPaused) {
			return store.Run{}, ErrRunNotPaused
		}
		if errors.Is(err, store.ErrRunAlreadyRunning) {
			return store.Run{}, ErrRunInProgress
		}
		return store.Run{}, err
	}
	goal := updated.ComposedGoal
	if goal == "" {
		goal = details.Task.Goal
		if updated.Focus != "" {
			goal += "\n本次重点：" + updated.Focus
		}
	}
	go s.executeRun(taskID, goal, runID, RunOptions{
		MaxCalls:         updated.MaxCalls,
		MaxTokens:        updated.MaxTokens,
		PauseOnBudget:    true,
		ResumeCheckpoint: cp.State,
		ResumeReport:     updated.Report,
	})
	return updated, nil
}

// StopPausedRun 在用户决定不再追加预算时，把暂停运行保留的既有发现结束为 completed。
func (s *Service) StopPausedRun(ctx context.Context, taskID, runID string) (store.RunReportResult, error) {
	if _, err := s.TaskDetails(ctx, taskID); err != nil {
		return store.RunReportResult{}, err
	}
	if _, err := s.Store.GetRun(ctx, taskID, runID); err != nil {
		return store.RunReportResult{}, err
	}
	res, err := s.Store.FinalizePausedRun(ctx, taskID, runID)
	if err != nil {
		if errors.Is(err, store.ErrRunNotPaused) {
			return store.RunReportResult{}, ErrRunNotPaused
		}
		return store.RunReportResult{}, err
	}
	return res, nil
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
