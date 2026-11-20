package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

type evidenceBody struct {
	EvidenceID string   `json:"evidence_id"`
	Path       string   `json:"path"`
	Start      int      `json:"start"`
	End        int      `json:"end"`
	TotalLines int      `json:"total_lines"`
	SHA256     string   `json:"sha256"`
	Lines      []string `json:"lines"`
}

// scanEvidence 按本次运行已登记的
// 读取记录返回授权原文与行号。查询只读快照，不触发工具或模型。
func (a api) scanEvidence(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	evidenceID := c.Param("evidence_id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	if !validUUID(evidenceID) {
		respondError(c, http.StatusBadRequest, "invalid_evidence_id", "证据编号须为 36 位 UUID")
		return
	}
	if !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_run_id", "运行编号须为 36 位 UUID")
		return
	}
	ev, lines, total, err := a.svc.EvidenceDetail(c.Request.Context(), scanID, runID, evidenceID)
	switch {
	case err == nil:
	case errors.Is(err, app.ErrEvidenceUnavailable),
		errors.Is(err, store.ErrEvidenceNotFound):
		respondError(c, http.StatusNotFound, "evidence_not_found", "本次运行没有这条证据")
		return
	case errors.Is(err, app.ErrEvidenceDrift):
		respondError(c, http.StatusConflict, "evidence_drift", "快照内容与取证登记不一致，原文不可回查")
		return
	case errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在")
		return
	default:
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, evidenceBody{
		EvidenceID: ev.ID,
		Path:       ev.Path,
		Start:      ev.StartLine,
		End:        ev.EndLine,
		TotalLines: total,
		SHA256:     ev.ContentSHA256,
		Lines:      lines,
	})
}
