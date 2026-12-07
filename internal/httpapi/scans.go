// Package httpapi 提供 Gin 路由、上传导入与会话查询。只读查询不领取执行资格。
package httpapi

import (
	jsonv1 "encoding/json"
	"encoding/json/v2"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
)

const (
	defaultPageLimit = 20
	maxPageLimit     = 100
)

// NewRouter 组装当前已交付的路由。
func NewRouter(svc *app.Service) *gin.Engine {
	return newRouter(svc, defaultSSEPoll, defaultSSEHeartbeat)
}

// newRouter 供测试注入较短的 SSE 轮询与心跳间隔。
func newRouter(svc *app.Service, ssePoll, sseHeartbeat time.Duration) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	a := api{svc: svc, ssePoll: ssePoll, sseHeartbeat: sseHeartbeat}
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())
	protection := http.NewCrossOriginProtection()
	r.Use(func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			respondError(c, http.StatusForbidden, "invalid_origin", "请求来源不受允许")
			c.Abort()
			return
		}
		c.Next()
	})
	r.POST("/api/scans", limitBody(), a.createScan)
	r.POST("/api/scans/git", limitSmallBody(), a.createGitScan)
	r.POST("/api/scans/sample", limitSmallBody(), a.createSample)
	r.POST("/api/scans/:id/runs", limitJSONBody(), a.startScanRun)
	r.POST("/api/scans/:id/runs/:run_id/resume", limitSmallBody(), a.resumeScanRun)
	r.POST("/api/scans/:id/runs/:run_id/stop", limitSmallBody(), a.stopPausedRun)
	r.POST("/api/scans/:id/runs/:run_id/pause", limitSmallBody(), a.pauseRunningRun)
	r.POST("/api/scans/:id/runs/:run_id/cancel", limitSmallBody(), a.cancelRunningRun)
	r.POST("/api/scans/:id/controls", limitSmallBody(), a.controlScanFlow)
	r.GET("/api/scans", a.listScans)
	r.GET("/api/scans/:id/files", a.listSnapshotFiles)
	r.GET("/api/scans/:id/file", a.browseSnapshotFile)
	r.GET("/api/skills", a.listSkills)
	r.POST("/api/skills", limitJSONBody(), a.createSkill)
	r.POST("/api/skills/import", limitSkillImportBody(), a.importSkill)
	r.GET("/api/skills/:skill_id", a.getSkill)
	r.PUT("/api/skills/:skill_id", limitJSONBody(), a.updateSkill)
	r.DELETE("/api/skills/:skill_id", a.deleteSkill)
	r.GET("/api/skills/:skill_id/export.zip", a.exportSkillZip)
	r.GET("/api/skills/:skill_id/file", a.getSkillFile)
	r.PUT("/api/skills/:skill_id/file", limitJSONBody(), a.upsertSkillFile)
	r.DELETE("/api/skills/:skill_id/file", a.deleteSkillFile)
	r.GET("/api/tools", a.listTools)
	r.GET("/api/scans/:id", a.scanDetails)
	r.GET("/api/scans/:id/recommended-skills", a.recommendSkills)
	r.DELETE("/api/scans/:id", a.deleteScan)
	r.GET("/api/scans/:id/events", a.scanEvents)
	r.GET("/api/scans/:id/runs/:run_id/report", a.runReport)
	r.GET("/api/scans/:id/runs/:run_id/report.json", a.runDownload("json"))
	r.GET("/api/scans/:id/runs/:run_id/report.md", a.runDownload("md"))
	r.POST("/api/scans/:id/runs/:run_id/annotations", limitSmallBody(), a.annotateRunItem)
	r.POST("/api/scans/:id/runs/:run_id/findings/:index/skill-draft", limitSmallBody(), a.createFindingSkillDraft)
	r.GET("/api/scans/:id/runs/:run_id/evidence/:evidence_id", a.scanEvidence)
	r.GET("/api/scans/:id/runs/:run_id/work-items/:work_id", a.workItemDetails)
	r.GET("/api/scans/:id/runs/:run_id/agent-plan", a.agentPlan)
	r.POST("/api/agent/sessions", limitAgentBody(), a.createAgentSession)
	r.GET("/api/agent/sessions", a.listAgentSessions)
	r.GET("/api/agent/sessions/:id", a.agentSessionDetail)
	r.DELETE("/api/agent/sessions/:id", a.deleteAgentSession)
	r.POST("/api/agent/sessions/:id/messages", limitAgentBody(), a.sendAgentMessage)
	r.POST("/api/agent/sessions/:id/cancel", limitSmallBody(), a.cancelAgentCall)
	r.GET("/api/agent/sessions/:id/events", a.agentSessionEvents)
	r.GET("/api/projects", a.listProjects)
	r.POST("/api/projects", limitSmallBody(), a.createProject)
	r.PUT("/api/projects/:id", limitSmallBody(), a.updateProject)
	r.DELETE("/api/projects/:id", a.deleteProject)
	r.GET("/api/model-profiles", a.listModelProfiles)
	r.POST("/api/model-profiles", limitSmallBody(), a.createModelProfile)
	r.POST("/api/model-profiles/test", limitSmallBody(), a.testModelConnection)
	r.PUT("/api/model-profiles/:id", limitSmallBody(), a.updateModelProfile)
	r.POST("/api/model-profiles/:id/activate", a.activateModelProfile)
	r.DELETE("/api/model-profiles/:id", a.deleteModelProfile)
	r.POST("/api/agent/sessions/:id/project", limitSmallBody(), a.setAgentSessionProject)
	r.POST("/api/agent/sessions/:id/model", limitSmallBody(), a.setAgentSessionModel)
	r.POST("/api/scans/:id/project", limitSmallBody(), a.setTaskProject)
	r.GET("/api/findings", a.listFindings)
	r.GET("/api/usage", a.usageSummary)
	r.GET("/metrics", a.scanFlowMetrics)
	serveStatic(r)
	return r
}

// serveStatic 在存在 web/dist 构建产物时提供生产页面，页面与 API 同源；
// 产物不存在时不注册，开发模式由 Vite dev server 提供页面并代理 API。
func serveStatic(r *gin.Engine) {
	const dist = "web/dist"
	if _, err := os.Stat(filepath.Join(dist, "index.html")); err != nil {
		return
	}
	r.Static("/assets", filepath.Join(dist, "assets"))
	r.StaticFile("/", filepath.Join(dist, "index.html"))
	r.StaticFile("/index.html", filepath.Join(dist, "index.html"))
}

type api struct {
	svc *app.Service
	// SSE 轮询与心跳间隔，测试用短间隔；生产默认在 NewRouter 设置。
	ssePoll      time.Duration
	sseHeartbeat time.Duration
}

// validUUID 只接受带连字符的 36 字符 UUID；uuid.Parse 单独使用会接受
// URN 等变体。
func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	_, err := uuid.Parse(s)
	return err == nil
}

type scanItem struct {
	ID              string    `json:"id"`
	Goal            string    `json:"goal"`
	ImportStatus    string    `json:"import_status"`
	SourceKind      string    `json:"source_kind,omitzero"`
	GitCommit       *string   `json:"git_commit,omitzero"`
	BaseTaskID      *string   `json:"base_task_id,omitzero"`
	ProjectID       *string   `json:"project_id,omitzero"`
	Running         bool      `json:"running,omitzero"`
	Paused          bool      `json:"paused,omitzero"`
	PendingVerdicts int       `json:"pending_verdicts,omitzero"`
	CreatedAt       time.Time `json:"created_at"`
}

type listBody struct {
	Scans []scanItem `json:"scans"`
	Total int        `json:"total"`
}

func (a api) listScans(c *gin.Context) {
	limit, offset, ok := pageParams(c)
	if !ok {
		return
	}
	// 可选搜索词：只按需求原文字面匹配，长度限制防止异常超大输入。
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		respondError(c, http.StatusBadRequest, "invalid_query", "搜索词超过长度限制")
		return
	}
	tasks, total, err := a.svc.Store.ListTasksPage(c.Request.Context(), limit, offset, query)
	if err != nil {
		respondInternal(c, err)
		return
	}
	items := make([]scanItem, 0, len(tasks))
	for _, t := range tasks {
		items = append(items, scanItem{
			ID: t.ID, Goal: t.Goal, ImportStatus: t.ImportStatus,
			SourceKind: t.SourceKind, GitCommit: t.GitCommit, BaseTaskID: t.BaseTaskID,
			ProjectID: t.ProjectID, Running: t.HasRunningRun, Paused: t.HasPausedRun,
			PendingVerdicts: t.PendingVerdictCount, CreatedAt: t.CreatedAt,
		})
	}
	respondJSON(c, http.StatusOK, listBody{Scans: items, Total: total})
}

// runReport 实现 GET /api/scans/{id}/runs/{run_id}/report：返回已保存
// 的报告与终态。查询只读取数据，不触发工具或模型。
func (a api) runReport(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	// 查询同时约束会话与运行：URL 中的编号必须互相匹配。
	ctx := c.Request.Context()
	out, err := a.svc.Store.RunReportForScan(ctx, scanID, runID)
	if errors.Is(err, store.ErrEvidenceNotFound) {
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	var pretty map[string]any
	if perr := json.Unmarshal([]byte(out), &pretty); perr != nil {
		respondInternal(c, perr)
		return
	}
	data, _ := json.Marshal(pretty)
	c.Data(http.StatusOK, "application/json; charset=utf-8", data)
}

type workItemView struct {
	ID            string     `json:"id"`
	Kind          string     `json:"kind"`
	WorkKey       string     `json:"work_key"`
	Generation    int        `json:"generation"`
	Status        string     `json:"status"`
	PendingDeps   int        `json:"pending_deps"`
	Attempt       int        `json:"attempt"`
	MaxAttempts   int        `json:"max_attempts"`
	OwnerID       *string    `json:"owner_id,omitzero"`
	UpdatedAt     time.Time  `json:"updated_at"`
	StartedAt     *time.Time `json:"started_at,omitzero"`
	FinishedAt    *time.Time `json:"finished_at,omitzero"`
	DurationMS    *int64     `json:"duration_ms,omitzero"`
	EvidenceCount int        `json:"evidence_count"`
	CallCount     int        `json:"call_count"`
	TotalTokens   int64      `json:"total_tokens"`
}

type stageTimingView struct {
	Stage       string `json:"stage"`
	ItemCount   int    `json:"item_count"`
	KnownCount  int    `json:"known_count"`
	DurationMS  *int64 `json:"duration_ms,omitzero"`
	CallCount   int    `json:"call_count"`
	TotalTokens int64  `json:"total_tokens"`
}

type runItem struct {
	ID              string                 `json:"id"`
	Status          string                 `json:"status"`
	Generation      int                    `json:"generation"`
	ControlState    string                 `json:"control_state"`
	Focus           string                 `json:"focus,omitzero"`
	UsedCalls       int                    `json:"used_calls,omitzero"`
	UsedTokens      int                    `json:"used_tokens,omitzero"`
	PauseReason     string                 `json:"pause_reason,omitzero"`
	BusinessContext *store.BusinessContext `json:"business_context,omitzero"`
	WorkItems       []workItemView         `json:"work_items,omitempty"`
	WorkEdges       []store.WorkEdge       `json:"work_edges"`
	StageTimings    []stageTimingView      `json:"stage_timings,omitempty"`
	StartedAt       time.Time              `json:"started_at"`
	FinishedAt      *time.Time             `json:"finished_at,omitzero"`
}

type scanDetail struct {
	ID             string                     `json:"id"`
	Goal           string                     `json:"goal"`
	ImportStatus   string                     `json:"import_status"`
	SourceKind     string                     `json:"source_kind,omitzero"`
	GitURL         *string                    `json:"git_url,omitzero"`
	GitRef         *string                    `json:"git_ref,omitzero"`
	GitCommit      *string                    `json:"git_commit,omitzero"`
	BaseTaskID     *string                    `json:"base_task_id,omitzero"`
	DiffSummary    *store.SnapshotDiffSummary `json:"diff_summary,omitzero"`
	ImportError    *string                    `json:"import_error,omitzero"`
	SnapshotDigest *string                    `json:"snapshot_digest,omitzero"`
	ProjectID      *string                    `json:"project_id,omitzero"`
	AnalyzePaths   []string                   `json:"analyze_paths,omitempty"`
	DenyReadPaths  []string                   `json:"deny_read_paths,omitempty"`
	FileCount      int                        `json:"file_count,omitzero"`
	Runs           []runItem                  `json:"runs"`
	CreatedAt      time.Time                  `json:"created_at"`
}

func (a api) scanDetails(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	ctx := c.Request.Context()
	details, err := a.svc.TaskDetails(ctx, id)
	if errors.Is(err, store.ErrTaskNotFound) {
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	runs, err := a.svc.Store.TaskRuns(ctx, id)
	if err != nil {
		respondInternal(c, err)
		return
	}
	// source_path 属于服务端内部信息，接口只返回摘要与文件数。
	body := scanDetail{
		ID:            details.Task.ID,
		Goal:          details.Task.Goal,
		ImportStatus:  details.Task.ImportStatus,
		SourceKind:    details.Task.SourceKind,
		GitURL:        details.Task.GitURL,
		GitRef:        details.Task.GitRef,
		GitCommit:     details.Task.GitCommit,
		BaseTaskID:    details.Task.BaseTaskID,
		DiffSummary:   details.Task.DiffSummary,
		ImportError:   details.Task.ImportError,
		ProjectID:     details.Task.ProjectID,
		AnalyzePaths:  details.Task.AnalyzePaths,
		DenyReadPaths: details.Task.DenyReadPaths,
		Runs:          make([]runItem, 0, len(runs)),
		CreatedAt:     details.Task.CreatedAt,
	}
	if details.Task.ImportStatus == "ready" {
		body.SnapshotDigest = details.Task.SourceDigest
		body.FileCount = len(details.Files)
	}
	for _, r := range runs {
		var workItems []workItemView
		if len(r.WorkItems) > 0 {
			workItems = make([]workItemView, 0, len(r.WorkItems))
			for _, w := range r.WorkItems {
				workItems = append(workItems, workItemViewOf(w))
			}
		}
		body.Runs = append(body.Runs, runItem{
			ID: r.ID, Status: r.Status, Focus: r.Focus,
			Generation: r.Generation, ControlState: r.ControlState,
			UsedCalls: r.UsedCalls, UsedTokens: r.UsedTokens,
			PauseReason:     r.PauseReason,
			BusinessContext: r.BusinessContext,
			WorkItems:       workItems,
			WorkEdges:       r.WorkEdges,
			StageTimings:    stageTimingsOf(r.WorkItems),
			StartedAt:       r.StartedAt, FinishedAt: r.FinishedAt,
		})
	}
	respondJSON(c, http.StatusOK, body)
}

var stageTimingOrder = [...]string{"plan", "investigate", "verify", "finalize"}

// stageTimingsOf 按阶段聚合单次运行的墙钟耗时（max(FinishedAt)-min(StartedAt)）与调用量。
// 缺少完整起止时间的项不补 0；整个阶段均无已知耗时时省略 duration_ms。
func stageTimingsOf(items []store.WorkItem) []stageTimingView {
	if len(items) == 0 {
		return nil
	}
	var out []stageTimingView
	for _, stage := range stageTimingOrder {
		var view stageTimingView
		var minStart, maxFinish time.Time
		for _, w := range items {
			if w.Kind != stage {
				continue
			}
			view.ItemCount++
			view.CallCount += w.CallCount
			view.TotalTokens += w.TotalTokens
			if w.StartedAt == nil || w.FinishedAt == nil || w.FinishedAt.Before(*w.StartedAt) {
				continue
			}
			if view.KnownCount == 0 || w.StartedAt.Before(minStart) {
				minStart = *w.StartedAt
			}
			if view.KnownCount == 0 || w.FinishedAt.After(maxFinish) {
				maxFinish = *w.FinishedAt
			}
			view.KnownCount++
		}
		if view.ItemCount == 0 {
			continue
		}
		view.Stage = stage
		if view.KnownCount > 0 {
			view.DurationMS = new(maxFinish.Sub(minStart).Milliseconds())
		}
		out = append(out, view)
	}
	return out
}

func workItemViewOf(w store.WorkItem) workItemView {
	var duration *int64
	if w.StartedAt != nil && w.FinishedAt != nil && !w.FinishedAt.Before(*w.StartedAt) {
		duration = new(w.FinishedAt.Sub(*w.StartedAt).Milliseconds())
	}
	return workItemView{
		ID: w.ID, Kind: w.Kind, WorkKey: w.WorkKey, Generation: w.Generation, Status: w.Status,
		PendingDeps: w.PendingDeps, Attempt: w.Attempt, MaxAttempts: w.MaxAttempts,
		OwnerID: w.OwnerID, UpdatedAt: w.UpdatedAt, StartedAt: w.StartedAt, FinishedAt: w.FinishedAt,
		DurationMS: duration, EvidenceCount: w.EvidenceCount, CallCount: w.CallCount, TotalTokens: w.TotalTokens,
	}
}

func (a api) workItemDetails(c *gin.Context) {
	scanID, runID, workID := c.Param("id"), c.Param("run_id"), c.Param("work_id")
	if !validUUID(scanID) || !validUUID(runID) || !validUUID(workID) {
		respondError(c, http.StatusBadRequest, "invalid_work_item_identity", "会话、运行和工作项编号须为 UUID")
		return
	}
	detail, err := a.svc.Store.InspectWorkItem(c.Request.Context(), scanID, runID, workID)
	if errors.Is(err, store.ErrWorkItemNotFound) {
		respondError(c, http.StatusNotFound, "work_item_not_found", "当前代次没有该工作项")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{
		"work_item": workItemViewOf(detail.WorkItem), "evidence": detail.Evidence, "model_calls": detail.ModelCalls,
		"activity": detail.Activity,
	})
}

func (a api) agentPlan(c *gin.Context) {
	scanID, runID := c.Param("id"), c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_identity", "会话和运行编号须为 UUID")
		return
	}
	assignments, err := a.svc.Store.AgentPlan(c.Request.Context(), scanID, runID)
	switch {
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case err != nil:
		respondInternal(c, err)
	default:
		respondJSON(c, http.StatusOK, gin.H{"assignments": assignments})
	}
}

// startScanRun 处理 POST /api/scans/:id/runs：在既有快照上按用户补充的
// 重点发起一次新的审查。这是一次明确的提交，会产生新的模型调用；已有
// 进行中的运行会被拒绝。Idempotency-Key 绑定本次提交内容：同键重试复用
// 原运行，键绑定不同内容返回冲突。
func (a api) startScanRun(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	idemKey := c.GetHeader("Idempotency-Key")
	if idemKey == "" || len(idemKey) > maxIdempotencyKeyBytes {
		respondError(c, http.StatusBadRequest, "invalid_idempotency_key", "提交键缺失或超过长度限制")
		return
	}
	var body struct {
		Focus           string            `json:"focus"`
		SkillIDs        []string          `json:"skill_ids"`
		CarryContext    bool              `json:"carry_context"`
		BusinessContext jsonv1.RawMessage `json:"business_context"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	focus := strings.TrimSpace(body.Focus)
	if !utf8.ValidString(focus) || utf8.RuneCountInString(focus) > maxPromptRunes {
		respondError(c, http.StatusBadRequest, "invalid_focus", "审查重点必须是 UTF-8 文本且不超过长度限制")
		return
	}
	var businessContext *store.BusinessContext
	if len(body.BusinessContext) > 0 {
		var err error
		businessContext, err = app.ParseBusinessContext(body.BusinessContext)
		if err != nil {
			respondError(c, http.StatusBadRequest, "invalid_business_context", err.Error())
			return
		}
	}
	run, err := a.svc.StartFollowUpRun(c.Request.Context(), id, app.FollowUpInput{
		Focus: focus, SkillIDs: body.SkillIDs, IdempotencyKey: idemKey,
		CarryContext:    body.CarryContext,
		BusinessContext: businessContext,
	})
	switch {
	case err == nil:
		respondJSON(c, http.StatusAccepted, gin.H{"run_id": run.ID, "reused": run.Reused})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, app.ErrTaskNotReady):
		respondError(c, http.StatusConflict, "scan_not_ready", "源码尚未就绪，暂不能发起审查")
	case errors.Is(err, app.ErrSkillPayload):
		respondError(c, http.StatusBadRequest, "invalid_skills", "选用的技能不存在、已删除或数量超限")
	case errors.Is(err, app.ErrRunInProgress):
		respondError(c, http.StatusConflict, "run_in_progress", "已有审查进行中，请等待完成后再补充重点")
	case errors.Is(err, app.ErrBusinessParentRequired):
		respondError(c, http.StatusConflict, "technical_review_required", "请完成技术审查后再提交业务规则")
	case errors.Is(err, app.ErrIdempotencyConflict):
		respondError(c, http.StatusConflict, "idempotency_conflict", "提交键已绑定不同的提交内容，请重新发起")
	default:
		respondInternal(c, err)
	}
}

// resumeScanRun 处理 POST /api/scans/:id/runs/:run_id/resume：从检查点恢复已暂停的运行。
func (a api) resumeScanRun(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	updated, err := a.svc.ResumeRun(c.Request.Context(), scanID, runID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusAccepted, runItem{
			ID: updated.ID, Status: updated.Status, Focus: updated.Focus,
			Generation: updated.Generation, ControlState: updated.ControlState,
			UsedCalls: updated.UsedCalls, UsedTokens: updated.UsedTokens,
			PauseReason: updated.PauseReason,
			StartedAt:   updated.StartedAt, FinishedAt: updated.FinishedAt,
		})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case errors.Is(err, app.ErrTaskNotReady):
		respondError(c, http.StatusConflict, "scan_not_ready", "源码尚未就绪，暂不能恢复审查")
	case errors.Is(err, app.ErrRunNotPaused):
		respondError(c, http.StatusConflict, "run_not_paused", "当前运行未处于暂停状态")
	case errors.Is(err, app.ErrRunInProgress):
		respondError(c, http.StatusConflict, "run_in_progress", "已有审查进行中，无法恢复")
	case errors.Is(err, app.ErrCheckpointMissing):
		respondError(c, http.StatusConflict, "checkpoint_missing", "缺少检查点，无法从断点继续")
	default:
		respondInternal(c, err)
	}
}

// stopPausedRun 处理 POST /api/scans/:id/runs/:run_id/stop：将暂停的运行直接按当前已有成果结束。
func (a api) stopPausedRun(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	_, err := a.svc.StopPausedRun(c.Request.Context(), scanID, runID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"run_id": runID, "status": "completed"})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case errors.Is(err, app.ErrRunNotPaused):
		respondError(c, http.StatusConflict, "run_not_paused", "当前运行未处于暂停状态")
	default:
		respondInternal(c, err)
	}
}

// pauseRunningRun 处理 POST /api/scans/:id/runs/:run_id/pause：请求暂停正在运行的审查。
// 暂停在当前轮次结束后的下一次模型请求生效，随后由 Python 保存检查点并提交
// 阶段报告；这里只确认请求已受理，不等待暂停落库。
func (a api) pauseRunningRun(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	err := a.svc.PauseRun(c.Request.Context(), scanID, runID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusAccepted, gin.H{"run_id": runID, "status": "pausing"})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case errors.Is(err, app.ErrRunNotRunning):
		respondError(c, http.StatusConflict, "run_not_running", "当前运行已结束或未在运行中")
	default:
		respondInternal(c, err)
	}
}

// cancelRunningRun 处理 POST /api/scans/:id/runs/:run_id/cancel：手动中止正在运行的审查。
func (a api) cancelRunningRun(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	_, err := a.svc.CancelRun(c.Request.Context(), scanID, runID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"run_id": runID, "status": "failed"})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case errors.Is(err, app.ErrRunNotRunning):
		respondError(c, http.StatusConflict, "run_not_running", "当前运行已结束或未在运行中")
	default:
		respondInternal(c, err)
	}
}

// pageParams 解析分页参数；非法值写回 400 并返回 false。
func pageParams(c *gin.Context) (limit, offset int, ok bool) {
	limit, offset = defaultPageLimit, 0
	if s := c.Query("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxPageLimit {
			respondError(c, http.StatusBadRequest, "invalid_limit", "limit 须为 1–100 的整数")
			return 0, 0, false
		}
		limit = n
	}
	if s := c.Query("offset"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_offset", "offset 须为非负整数")
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type errorBody struct {
	Error errorDetail `json:"error"`
}

func respondError(c *gin.Context, status int, code, message string) {
	respondJSON(c, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// respondInternal 记录错误详情并返回稳定错误；错误文本不回传客户端，
// 避免数据库错误把内部信息带给调用方。
func respondInternal(c *gin.Context, err error) {
	log.Printf("httpapi: %v", err)
	respondError(c, http.StatusInternalServerError, "internal_error", "服务内部错误")
}

// respondJSON 统一用 encoding/json/v2 序列化，与平台导出保持同一 JSON 行为，
// 不依赖 Gin 内置序列化。
func respondJSON(c *gin.Context, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("httpapi: 序列化响应失败: %v", err)
		c.String(http.StatusInternalServerError, "服务内部错误")
		return
	}
	c.Data(status, "application/json; charset=utf-8", data)
}

// annotateRunItem 处理 POST /api/scans/:id/runs/:run_id/annotations：保存
// 用户对候选（确认／误报）或排除项（排除正确／有误）的人工判定。标注是
// 人工记录，不进入 Agent 的调查上下文。
func (a api) annotateRunItem(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_id", "会话或运行编号须为 36 位 UUID")
		return
	}
	var body struct {
		Kind    string `json:"kind"`
		Index   int    `json:"item_index"`
		Verdict string `json:"verdict"`
		Note    string `json:"note"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || !store.ValidAnnotation(body.Kind, body.Verdict) {
		respondError(c, http.StatusBadRequest, "invalid_annotation", "标注须为合法的 kind 与 verdict 组合")
		return
	}
	if !utf8.ValidString(body.Note) || utf8.RuneCountInString(body.Note) > 500 {
		respondError(c, http.StatusBadRequest, "invalid_note", "标注理由必须是 UTF-8 文本且不超过 500 字")
		return
	}
	// 条目下标在报告条数范围内校验（报告不可变，下标稳定）。
	var count int
	err := a.svc.Store.Pool().QueryRow(c.Request.Context(),
		`SELECT jsonb_array_length(coalesce(report->CASE $2 WHEN 'candidate' THEN 'candidates' ELSE 'excluded' END, '[]'::jsonb))
		 FROM review_runs WHERE id=$1::uuid AND task_id=$3::uuid`, runID, body.Kind, scanID).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	if body.Index < 0 || body.Index >= count {
		respondError(c, http.StatusBadRequest, "invalid_index", "条目下标超出报告范围")
		return
	}
	if err := a.svc.Store.UpsertAnnotation(c.Request.Context(), scanID, runID, store.Annotation{
		Kind: body.Kind, Index: body.Index, Verdict: body.Verdict, Note: body.Note,
	}); err != nil {
		if errors.Is(err, store.ErrEvidenceNotFound) {
			respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

func (a api) deleteScan(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	err := a.svc.DeleteScan(c.Request.Context(), id)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
	case errors.Is(err, store.ErrTaskRunning):
		respondError(c, http.StatusConflict, "scan_running", "导入或审查进行中，请等待完成后再删除")
	default:
		respondInternal(c, err)
	}
}
