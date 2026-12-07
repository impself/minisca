package httpapi

import (
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
)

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
