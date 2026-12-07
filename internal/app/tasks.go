package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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
	// ForceGatewayLLM 为 true 时（隔离 Worker 容器模式），固定使用预设内网
	// 模型网关客户端，不查询数据库 model_profiles，避免读入真实供应商密钥或
	// 尝试直连被隔离网阻断的外部地址。
	ForceGatewayLLM bool
	// autoRun 开启时，导入成功后自动创建运行并经 WorkerHost 执行
	// Python Agent；scanFlow 同时开启时则入队到 V3 ScanFlow 交由独立 Worker 并行执行。
	autoRun  bool
	scanFlow bool
	// thinking 缓存各会话当前在途模型调用的思考文本，供 SSE 实时推送。
	thinking liveThinkingHub
	// runCancels 记录本进程内在途运行的控制项：取消函数供手动中止立即停止在途
	// 请求与子进程；pause 置位后，该运行的下一次模型请求不再发送并按暂停收尾。
	runCancels struct {
		mu sync.Mutex
		m  map[string]*runControl
	}
	// agentCancels 记录各通用会话在途模型调用的取消函数，供手动停止生成。
	agentCancels struct {
		mu sync.Mutex
		m  map[string]context.CancelFunc
	}
	// runWg 跟踪后台异步执行的审查任务，供服务优雅退出时等待进程回收。
	runWg sync.WaitGroup
}

// ErrRunNotRunning 表示目标运行未处于 running 状态，不能执行手动中止。
var ErrRunNotRunning = errors.New("run is not running")

type runControl struct {
	cancel context.CancelFunc
	pause  atomic.Bool
}

func (s *Service) registerRunCancel(runID string, cancel context.CancelFunc) {
	s.runCancels.mu.Lock()
	if s.runCancels.m == nil {
		s.runCancels.m = make(map[string]*runControl)
	}
	s.runCancels.m[runID] = &runControl{cancel: cancel}
	s.runCancels.mu.Unlock()
}

func (s *Service) unregisterRunCancel(runID string) {
	s.runCancels.mu.Lock()
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
}

func (s *Service) triggerRunCancel(runID string) {
	s.runCancels.mu.Lock()
	ctrl := s.runCancels.m[runID]
	delete(s.runCancels.m, runID)
	s.runCancels.mu.Unlock()
	if ctrl != nil {
		ctrl.cancel()
	}
}

// Shutdown 取消本进程内所有在途审查与通用对话调用，并在 ctx 期限内等待后台任务回收子进程。
func (s *Service) Shutdown(ctx context.Context) {
	s.runCancels.mu.Lock()
	var runCancels []context.CancelFunc
	for id, ctrl := range s.runCancels.m {
		if ctrl != nil {
			runCancels = append(runCancels, ctrl.cancel)
		}
		delete(s.runCancels.m, id)
	}
	s.runCancels.mu.Unlock()
	for _, cancel := range runCancels {
		cancel()
	}

	s.agentCancels.mu.Lock()
	var agentCancels []context.CancelFunc
	for id, cancel := range s.agentCancels.m {
		if cancel != nil {
			agentCancels = append(agentCancels, cancel)
		}
		delete(s.agentCancels.m, id)
	}
	s.agentCancels.mu.Unlock()
	for _, cancel := range agentCancels {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		s.runWg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) goRun(fn func()) {
	s.runWg.Add(1)
	go func() {
		defer s.runWg.Done()
		fn()
	}()
}

func (s *Service) runControlOf(runID string) *runControl {
	s.runCancels.mu.Lock()
	defer s.runCancels.mu.Unlock()
	return s.runCancels.m[runID]
}

// PauseRun 请求暂停正在运行的审查：当前轮次跑完后不再发送模型请求，已读源码
// 与调查记录经检查点保留，之后可以不追加预算继续。暂停在下一次模型请求
// 生效并随后落库，这里只登记意图，不等待。
func (s *Service) PauseRun(ctx context.Context, taskID, runID string) error {
	if _, err := s.TaskDetails(ctx, taskID); err != nil {
		return err
	}
	run, err := s.Store.GetRun(ctx, taskID, runID)
	if err != nil {
		return err
	}
	// 运行必须是 running 且由本进程执行：重启后残留的 running 记录没有可暂停的进程。
	ctrl := s.runControlOf(runID)
	if run.Status != "running" || ctrl == nil {
		return ErrRunNotRunning
	}
	ctrl.pause.Store(true)
	return nil
}

// SetAutoRun 开启导入后自动执行。
func (s *Service) SetAutoRun(on bool) { s.autoRun = on }

// SetScanFlowMode 开启 ScanFlow 队列模式：Web 导入与续审将原子创建运行与 plan 工作项，
// 交由独立 Worker 进程经 Redis/Asynq 并行执行，不在 serve 进程内拉起 Python。
func (s *Service) SetScanFlowMode(on bool) { s.scanFlow = on }

// ScanFlowMode 返回当前服务是否使用 ScanFlow 队列执行。
func (s *Service) ScanFlowMode() bool { return s.scanFlow }

// MaxSkillsPerRun 单次审查允许选用的技能数上限。
const MaxSkillsPerRun = 3

// ErrSkillPayload 表示选用的技能不存在或总量超限。
var ErrSkillPayload = errors.New("invalid skill selection")

func (s *Service) prepareReviewInput(ctx context.Context, input store.ReviewRunInput, skillIDs []string) (store.ReviewRunInput, error) {
	if len(skillIDs) == 0 {
		return input, nil
	}
	if len(skillIDs) > MaxSkillsPerRun {
		return input, fmt.Errorf("%w: 最多选用 %d 个技能", ErrSkillPayload, MaxSkillsPerRun)
	}
	skills, err := s.Store.ReviewSkills(ctx, skillIDs)
	if err != nil {
		return input, fmt.Errorf("%w: %v", ErrSkillPayload, err)
	}
	var b strings.Builder
	b.WriteString(input.ComposedGoal)
	for _, skill := range skills {
		input.SkillVersionIDs = append(input.SkillVersionIDs, skill.VersionID)
		b.WriteString("\n\n[技能 · ")
		b.WriteString(skill.Title)
		b.WriteString("]\n")
		b.WriteString(skill.SkillMD)
		if len(skill.Files) > 0 {
			b.WriteString("\n\n该技能附带只读参考文件（可使用 skill_read 工具按需查阅，不执行脚本；skill_id=")
			b.WriteString(skill.ID)
			b.WriteString("）：\n")
			for _, f := range skill.Files {
				fmt.Fprintf(&b, "- %s (%d bytes)\n", f.Path, f.SizeBytes)
			}
		}
	}
	if b.Len() > 120_000 {
		return input, fmt.Errorf("%w: 技能指令总量超出执行目标上限", ErrSkillPayload)
	}
	input.ComposedGoal = b.String()
	return input, nil
}

// ErrTaskNotReady 表示任务的源码尚未就绪，不能发起新运行。
var ErrTaskNotReady = errors.New("task not ready")

// ErrRunInProgress 表示该任务已有进行中或暂停待确认的运行，需处理完毕后再发起。
var ErrRunInProgress = errors.New("run already in progress")

// ErrRunNotPaused 表示目标运行当前未处于暂停状态。
var ErrRunNotPaused = errors.New("run is not paused")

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

// autoExecute 在导入完成后自动创建运行并执行（未配置模型时请求按无
// 发送资格登记，报告如实记录）。失败不回滚导入，运行状态由终态事务
// 记录为 failed。
func (s *Service) autoExecute(input store.ReviewRunInput) {
	taskID := input.TaskID
	_, modelName, _, _ := s.resolveScanLLM(context.Background())
	if s.scanFlow {
		input.Model = cmp.Or(modelName, "scanflow-review")
		if _, err := s.StartScanFlowReview(context.Background(), input); err != nil {
			log.Printf("auto execute (scanflow): create run of task %s: %v", taskID, err)
			if saveErr := s.Store.FailPendingScan(context.Background(), taskID, "未能启动审查"); saveErr != nil {
				log.Printf("auto execute (scanflow): record startup failure for %s: %v", taskID, saveErr)
			}
		}
		return
	}
	input.Model = cmp.Or(modelName, "auto-run")
	runID, err := s.Store.StartReviewWithBudget(context.Background(), input)
	if err != nil {
		log.Printf("auto execute: create run of task %s: %v", taskID, err)
		if saveErr := s.Store.FailPendingScan(context.Background(), taskID, "未能启动审查"); saveErr != nil {
			log.Printf("auto execute: record startup failure for %s: %v", taskID, saveErr)
		}
		return
	}
	s.executeRun(taskID, input.ComposedGoal, runID, RunOptions{})
}

type FollowUpInput struct {
	Focus           string
	SkillIDs        []string
	IdempotencyKey  string
	CarryContext    bool
	BusinessContext *store.BusinessContext
}

type FollowUpRun struct {
	ID            string
	Reused        bool
	Goal          string
	PriorFindings string
}

func (s *Service) StartFollowUpRun(ctx context.Context, taskID string, input FollowUpInput) (FollowUpRun, error) {
	run, err := s.CreateFollowUpRun(ctx, taskID, input)
	if err != nil || run.Reused || s.scanFlow {
		return run, err
	}
	s.goRun(func() {
		s.executeRun(taskID, run.Goal, run.ID, RunOptions{
			PriorFindings:   run.PriorFindings,
			BusinessContext: input.BusinessContext,
		})
	})
	return run, nil
}

func (s *Service) CreateFollowUpRun(ctx context.Context, taskID string, request FollowUpInput) (FollowUpRun, error) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return FollowUpRun{}, err
	}
	if task.ImportStatus != "ready" || task.SourceDigest == nil {
		return FollowUpRun{}, ErrTaskNotReady
	}
	digest := followUpDigest(request, *task.SourceDigest)
	idemKey := request.IdempotencyKey
	if idemKey != "" {
		runID, bound, gerr := s.Store.RunByKey(ctx, taskID, idemKey)
		if gerr != nil && !errors.Is(gerr, store.ErrRunNotFound) {
			return FollowUpRun{}, gerr
		}
		if gerr == nil {
			if bound != digest {
				return FollowUpRun{}, ErrIdempotencyConflict
			}
			return FollowUpRun{ID: runID, Reused: true}, nil
		}
	}
	if _, err := s.readyTaskFiles(task); err != nil {
		return FollowUpRun{}, err
	}
	base := task.Goal
	if request.Focus != "" {
		base += "\n本次重点：" + request.Focus
	}
	input, err := s.prepareReviewInput(ctx, store.ReviewRunInput{
		TaskID: taskID, SnapshotDigest: *task.SourceDigest, Focus: request.Focus, ComposedGoal: base,
		Idempotency:     store.RunIdempotency{Key: idemKey, ContentDigest: digest},
		BusinessContext: request.BusinessContext,
	}, request.SkillIDs)
	if err != nil {
		return FollowUpRun{}, err
	}
	runs, err := s.Store.TaskRuns(ctx, taskID)
	if err != nil {
		return FollowUpRun{}, err
	}
	for _, r := range runs {
		if r.Status == "running" || r.Status == "paused" {
			return FollowUpRun{}, ErrRunInProgress
		}
	}
	parent := ""
	if request.BusinessContext != nil {
		for _, r := range runs {
			if r.Status == "completed" && r.BusinessContext == nil {
				parent = r.ID
				break
			}
		}
		if parent == "" {
			return FollowUpRun{}, ErrBusinessParentRequired
		}
	} else if len(runs) > 0 {
		parent = runs[0].ID
	}
	prior := ""
	if request.CarryContext {
		// 取最近一次已完成运行：中止或暂停的运行没有形成结论，不带。
		for _, r := range runs {
			if r.Status != "completed" || r.BusinessContext != nil {
				continue
			}
			if prior, err = s.priorRunFindings(ctx, taskID, r.ID); err != nil {
				return FollowUpRun{}, err
			}
			break
		}
	}
	_, modelName, _, _ := s.resolveScanLLM(ctx)
	input.Model, input.ParentRunID, input.PriorFindings = cmp.Or(modelName, "follow-up"), parent, prior
	var runID string
	if s.scanFlow {
		runID, err = s.StartScanFlowReview(ctx, input)
	} else {
		runID, err = s.Store.StartReviewWithBudget(ctx, input)
	}
	if errors.Is(err, store.ErrDuplicateRunKey) {
		// 并发窗口：同键插入已由另一请求完成，重查取回。
		existing, bound, gerr := s.Store.RunByKey(ctx, taskID, idemKey)
		if gerr != nil {
			return FollowUpRun{}, gerr
		}
		if bound != digest {
			return FollowUpRun{}, ErrIdempotencyConflict
		}
		return FollowUpRun{ID: existing, Reused: true}, nil
	}
	if errors.Is(err, store.ErrRunAlreadyRunning) {
		return FollowUpRun{}, ErrRunInProgress
	}
	if err != nil {
		return FollowUpRun{}, err
	}
	return FollowUpRun{ID: runID, Goal: input.ComposedGoal, PriorFindings: prior}, nil
}

// followUpDigest 汇总一次续审提交的内容：重点原文、技能序列（顺序参与
// 组合目标）、快照摘要、预算上限与是否带入上一轮线索。同键不同摘要即
// 不同的提交内容。
func followUpDigest(input FollowUpInput, snapshotDigest string) string {
	h := sha256.New()
	h.Write([]byte(input.Focus))
	h.Write([]byte{0})
	for _, id := range input.SkillIDs {
		h.Write([]byte(id))
		h.Write([]byte{0})
	}
	h.Write([]byte(snapshotDigest))
	if input.CarryContext {
		h.Write([]byte("carry"))
	}
	if input.BusinessContext != nil {
		h.Write([]byte("\x00business_context:" + input.BusinessContext.SHA256))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// executeRun 以 WorkerHost 执行一次已创建的运行；goal 是完整执行目标。
// 独立超时上下文：不随请求生命周期取消，页面关闭不影响后台执行。
// executeRun 以独立超时上下文执行后台审查，不随请求取消而中断。
func (s *Service) executeRun(taskID, goal, runID string, opts RunOptions) {
	// 有模型时不设单次超时与会话总超时限制，避免长思维链被中途打断，仅由手动中止控制。
	requestTimeout := 60 * time.Second
	var execCtx context.Context
	var cancel context.CancelFunc
	if client, _, _, err := s.resolveScanLLM(context.Background()); err == nil && client != nil {
		requestTimeout = 0
		execCtx, cancel = context.WithCancel(context.Background())
	} else {
		execCtx, cancel = context.WithTimeout(context.Background(), 15*time.Minute)
	}
	s.registerRunCancel(runID, cancel)
	defer func() {
		s.unregisterRunCancel(runID)
		cancel()
	}()
	_, _ = s.RunAgentRunWithOptions(execCtx, DefaultPythonPath(),
		filepath.Join(s.DataDir, "agent-work"), taskID, goal, tools.Scope{},
		30*time.Second, requestTimeout, runID, opts)
}

// CancelRun 手动中止正在运行的审查：先保存 failed 终态并写入 run.finished 事件，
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
	res, err := s.Store.CancelRunReport(ctx, taskID, runID)
	if errors.Is(err, store.ErrRunControlConflict) {
		return store.RunReportResult{}, ErrRunNotRunning
	}
	if err != nil {
		return store.RunReportResult{}, err
	}
	s.clearLiveThinking(taskID, runID)
	s.triggerRunCancel(runID)
	return res, nil
}

// ResumeRun 从最新检查点恢复手动暂停的运行。
func (s *Service) ResumeRun(ctx context.Context, taskID, runID string) (store.Run, error) {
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
	cp, err := s.Store.LatestCheckpoint(ctx, taskID, runID)
	if err != nil {
		if errors.Is(err, store.ErrEvidenceNotFound) {
			return store.Run{}, ErrCheckpointMissing
		}
		return store.Run{}, err
	}
	updated, err := s.Store.ResumePausedRun(ctx, taskID, runID)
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
	prior := updated.PriorFindings
	if goal == "" {
		goal = details.Task.Goal
		if updated.Focus != "" {
			goal += "\n本次重点：" + updated.Focus
		}
	}
	s.goRun(func() {
		s.executeRun(taskID, goal, runID, RunOptions{
			ResumeCheckpoint: cp.State,
			ResumeReport:     updated.Report,
			PriorFindings:    prior,
			BusinessContext:  updated.BusinessContext,
		})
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
