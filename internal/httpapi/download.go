package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

// runDownload 返回 GET /api/scans/{id}/runs/{run_id}/report.json 与
// report.md 的处理函数（S30）：下载原运行的 JSON 与 Markdown。
// Content-Disposition 文件名取运行编号前 8 位；重复下载返回同一持久
// 记录，不触发模型调用。
func (a api) runDownload(format string) gin.HandlerFunc {
	return func(c *gin.Context) {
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
		data, filename, contentType, err := a.svc.ReportDownload(c.Request.Context(), scanID, runID, format)
		switch {
		case err == nil:
		case errors.Is(err, app.ErrEvidenceUnavailable), errors.Is(err, store.ErrEvidenceNotFound):
			respondError(c, http.StatusNotFound, "run_not_found", "运行不存在或与会话不匹配")
			return
		default:
			respondInternal(c, err)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="`+filename+`"`)
		c.Data(http.StatusOK, contentType, data)
	}
}
