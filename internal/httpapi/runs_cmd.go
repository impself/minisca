package httpapi

import (
	jsonv1 "encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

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
