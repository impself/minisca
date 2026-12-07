package httpapi

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

// createFindingSkillDraft 处理 POST /api/scans/:id/runs/:run_id/findings/:index/skill-draft：
// 严格要求对应漏洞候选的人工判定为 verdict=confirmed，仅用预定义模板与技术栈标签组装 SKILL.md 草稿。
func (a api) createFindingSkillDraft(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_id", "会话或运行编号须为 36 位 UUID")
		return
	}
	index, err := strconv.Atoi(c.Param("index"))
	if err != nil || index < 0 {
		respondError(c, http.StatusBadRequest, "invalid_index", "候选下标须为非负整数")
		return
	}
	var body struct {
		Category string `json:"category"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
			respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
			return
		}
	}
	draft, err := a.svc.BuildFindingSkillDraft(c.Request.Context(), scanID, runID, index, body.Category)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, draft)
	case errors.Is(err, store.ErrEvidenceNotFound):
		respondError(c, http.StatusNotFound, "finding_not_found", "运行不存在或漏洞候选下标超出范围")
	case errors.Is(err, app.ErrFindingNotConfirmed):
		respondError(c, http.StatusConflict, "finding_not_confirmed", "仅人工确认为已确认（verdict=confirmed）的漏洞候选可生成技能草稿")
	case errors.Is(err, app.ErrInvalidSkillCategory):
		respondError(c, http.StatusBadRequest, "invalid_category", "指定的漏洞模板类别不受支持")
	default:
		respondInternal(c, err)
	}
}

// recommendSkills 处理 GET /api/scans/:id/recommended-skills：
// 只读提取就绪快照的语言与框架标签，匹配已有技能的 tags 并排序返回；由用户点击后显式加入审查。
func (a api) recommendSkills(c *gin.Context) {
	scanID := c.Param("id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	out, err := a.svc.RecommendSkills(c.Request.Context(), scanID)
	if err != nil {
		respondScanOrInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, out)
}
