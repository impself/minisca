package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
)

func (a api) controlScanFlow(c *gin.Context) {
	scanID := c.Param("id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	var input struct {
		RunID      string `json:"run_id"`
		Generation int    `json:"generation"`
		Action     string `json:"action"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || !validUUID(input.RunID) || input.Generation < 1 ||
		(input.Action != "pause" && input.Action != "resume" && input.Action != "cancel") {
		respondError(c, http.StatusBadRequest, "invalid_control", "请输入有效的运行编号、正整数代次和控制操作")
		return
	}
	state, err := a.svc.Store.ControlScanFlow(c.Request.Context(), scanID, input.RunID, input.Action, input.Generation)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, state)
	case errors.Is(err, store.ErrRunNotFound):
		respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
	case errors.Is(err, store.ErrNotScanFlow):
		respondError(c, http.StatusConflict, "not_scanflow_run", "该运行不使用分布式控制接口")
	case errors.Is(err, store.ErrRunControlConflict):
		respondError(c, http.StatusConflict, "run_control_conflict", "运行状态或代次已变化，请刷新后再操作")
	case errors.Is(err, store.ErrRunAlreadyRunning):
		respondError(c, http.StatusConflict, "run_in_progress", "该会话已有其他审查正在运行")
	default:
		respondInternal(c, err)
	}
}
