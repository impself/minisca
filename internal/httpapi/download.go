package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

// runDownload 返回 GET /api/scans/{id}/runs/{run_id}/report.json、
// report.md 与 report.sarif 的处理函数：下载原运行的 JSON、Markdown 或 SARIF 2.1.0。
// Content-Disposition 文件名取运行编号前 8 位；重复下载返回同一持久
// 记录，不触发模型调用。
func (a api) runDownload(format string) gin.HandlerFunc {
	return func(c *gin.Context) {
		scanID, ok := scanIDParam(c)
		if !ok {
			return
		}
		runID, ok := runIDParam(c)
		if !ok {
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
