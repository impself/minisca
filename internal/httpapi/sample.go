package httpapi

import (
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
)

// createSample 处理 POST /api/scans/sample：从仓库公开样例一键导入，
// 走与上传完全相同的导入、校验与自动执行路径；重复请求返回原任务。
func (a api) createSample(c *gin.Context) {
	var body struct {
		Sample string `json:"sample"`
		Goal   string `json:"goal"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Sample == "" {
		respondError(c, http.StatusBadRequest, "invalid_sample", "需要样例名称")
		return
	}
	if !utf8.ValidString(body.Goal) || utf8.RuneCountInString(body.Goal) > maxPromptRunes {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明必须是 UTF-8 文本且不超过长度限制")
		return
	}
	result, err := a.svc.ImportSample(c.Request.Context(), body.Sample, body.Goal)
	switch {
	case err == nil:
		respondJSON(c, http.StatusAccepted, createBody{ScanID: result.Task.ID, ImportStatus: result.Task.ImportStatus})
	case errors.Is(err, app.ErrUnknownSample):
		respondError(c, http.StatusNotFound, "unknown_sample", "没有这个演示样例")
	case errors.Is(err, app.ErrIdempotencyConflict):
		// 换重点或换预算属于不同提交内容：返回已有会话编号，前端直接
		// 打开会话并保留草稿，新额度由用户作为明确的续审提交创建运行。
		respondJSON(c, http.StatusConflict, gin.H{
			"error":   gin.H{"code": "idempotency_conflict", "message": "相同提交键已用于不同内容"},
			"scan_id": result.Task.ID,
		})
	default:
		// 样例走 ImportTask 的既有校验，只可能命中 invalid_archive；
		// helper 的其余映射分支（skills、scope、基线）对样例不可达。
		if !respondImportError(c, err, "", "样例打包无效：须符合路径与解压限制") {
			respondInternal(c, err)
		}
	}
}
