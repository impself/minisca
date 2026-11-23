package httpapi

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

// 上传总量在 ZIP 上限之外留出 multipart 编码与表单字段余量。
var maxUploadBytes = workspace.DefaultLimits().MaxZipBytes + 1<<20

// prompt 是用户原文，只限制长度防止异常超大输入，内容不做解释。
const maxPromptRunes = 4000

// Idempotency-Key 由调用方生成，只限制长度防止异常超大输入。
const maxIdempotencyKeyBytes = 128

// createScan 处理 POST /api/scans：接收一个 archive ZIP 与可选 prompt，
// 同步导入固定快照后返回 scan_id。入口只做能立即判定的检查（字段、大小、
// 长度）；压缩包内容、路径与解压总量由导入流程校验。上传失败不触发模型调用。
func (a api) createScan(c *gin.Context) {
	// Content-Length 预检在解析请求体之前完成，超限请求不进入读取。
	if c.Request.ContentLength > maxUploadBytes {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return
	}
	file, err := c.FormFile("archive")
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadRequest, "missing_archive", "必须以 multipart 提供一个 archive ZIP 文件")
		return
	}
	if len(c.Request.MultipartForm.File) != 1 || len(c.Request.MultipartForm.File["archive"]) != 1 {
		respondError(c, http.StatusBadRequest, "invalid_archive_count", "一次只能提交一个 archive ZIP 文件")
		return
	}
	if file.Size > workspace.DefaultLimits().MaxZipBytes {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return
	}
	if file.Size == 0 {
		respondError(c, http.StatusBadRequest, "empty_archive", "压缩包为空文件")
		return
	}
	prompt := c.PostForm("prompt")
	// 非法编码在入口拒绝：直接写库会被 PostgreSQL 以 22021 拒绝并表现为服务端错误。
	if !utf8.ValidString(prompt) {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明必须是 UTF-8 文本")
		return
	}
	if utf8.RuneCountInString(prompt) > maxPromptRunes {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明超过长度限制")
		return
	}
	skillIDs := parseSkillIDs(c.PostForm("skills"))
	if len(skillIDs) > 0 {
		if _, err := a.svc.Store.SkillsByIDs(c.Request.Context(), skillIDs); err != nil {
			respondError(c, http.StatusBadRequest, "invalid_skills", "选用的技能不存在或已删除")
			return
		}
	}
	idemKey := c.GetHeader("Idempotency-Key")
	if len(idemKey) > maxIdempotencyKeyBytes {
		respondError(c, http.StatusBadRequest, "invalid_idempotency_key", "提交键超过长度限制")
		return
	}
	// 可选项目归属：选中项目范围时新会话直接挂到该项目下。
	var projectID *string
	if id := c.PostForm("project_id"); id != "" {
		if !validUUID(id) {
			respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID")
			return
		}
		if _, err := a.svc.Store.GetProject(c.Request.Context(), id); err != nil {
			respondError(c, http.StatusBadRequest, "project_not_found", "项目不存在或已删除")
			return
		}
		projectID = &id
	}

	path, err := saveUpload(file)
	if err != nil {
		respondInternal(c, err)
		return
	}
	defer os.Remove(path)

	scope := tools.Scope{Analyze: c.PostFormArray("analyze_paths"), DenyRead: c.PostFormArray("deny_read_paths")}
	for _, field := range [][]string{scope.Analyze, scope.DenyRead} {
		for _, entry := range field {
			if !utf8.ValidString(entry) || strings.ContainsRune(entry, 0) {
				respondError(c, http.StatusBadRequest, "invalid_scope", "路径必须为有效的 UTF-8 文本")
				return
			}
		}
	}
	maxCalls, okCalls := parseOptionalNonNegInt(c.PostForm("max_calls"))
	maxTokens, okTokens := parseOptionalNonNegInt(c.PostForm("max_tokens"))
	if !okCalls || !okTokens || !validBudgetBounds(maxCalls, maxTokens) {
		respondError(c, http.StatusBadRequest, "invalid_budget", "预算须为合理范围内的非负整数（调用 <= 500，Token <= 10000000）")
		return
	}
	result, err := a.svc.ImportTask(c.Request.Context(), path, app.ScanInput{
		Goal: prompt, Key: idemKey, SkillIDs: skillIDs, Scope: scope,
		MaxCalls: maxCalls, MaxTokens: maxTokens,
	})
	switch {
	case err == nil:
		// 归属在任务落库后单独写入：导入事务保持不变，幂等命中时同步为本次选择。
		if projectID != nil {
			if err := a.svc.Store.SetTaskProject(c.Request.Context(), result.Task.ID, projectID); err != nil {
				respondInternal(c, err)
				return
			}
		}
		respondJSON(c, http.StatusAccepted, createBody{ScanID: result.Task.ID, ImportStatus: result.Task.ImportStatus})
	case errors.Is(err, app.ErrIdempotencyConflict):
		respondError(c, http.StatusConflict, "idempotency_conflict", "相同提交键已用于不同内容")
	case errors.Is(err, tools.ErrInvalidScope):
		respondError(c, http.StatusBadRequest, "invalid_scope", "分析及禁止读取的路径必须存在于压缩包中，使用相对路径")
	case errors.Is(err, workspace.ErrInvalidArchive):
		// 具体校验原因不回传，避免携带服务端路径；failed 会话行可按列表查询。
		respondError(c, http.StatusBadRequest, "invalid_archive", "压缩包无效：须为合法 ZIP 且符合路径与解压限制")
	default:
		respondInternal(c, err)
	}
}

type createBody struct {
	ScanID       string `json:"scan_id"`
	ImportStatus string `json:"import_status"`
}

func parseOptionalNonNegInt(raw string) (int, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, true
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

// limitBody 限制请求体总量；实际超限时 multipart 解析返回 MaxBytesError，
// 由 createScan 转为 413。
func limitBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxUploadBytes)
		c.Next()
	}
}

// saveUpload 把上传文件落到系统临时目录，交给按路径工作的导入流程。
func saveUpload(fh *multipart.FileHeader) (string, error) {
	src, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()
	dst, err := os.CreateTemp("", "minisca-upload-*.zip")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		os.Remove(dst.Name())
		return "", err
	}
	if err := dst.Close(); err != nil {
		os.Remove(dst.Name())
		return "", err
	}
	return dst.Name(), nil
}
