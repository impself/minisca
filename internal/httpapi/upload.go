package httpapi

import (
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"os"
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

// respondImportError 把上传、Git 导入与样例导入共享的导入错误映射为响应；
// scopeMsg 与 archiveMsg 由调用点传入，同一错误码在不同入口保留各自的文案。
// 返回 false 表示 err 不在这组共享映射里。
func respondImportError(c *gin.Context, err error, scopeMsg, archiveMsg string) bool {
	switch {
	case errors.Is(err, app.ErrIdempotencyConflict):
		respondError(c, http.StatusConflict, "idempotency_conflict", "相同提交键已用于不同内容")
	case errors.Is(err, app.ErrBaseTaskNotReady):
		respondError(c, http.StatusBadRequest, "invalid_base_task", "增量基线会话不存在或快照尚未就绪")
	case errors.Is(err, app.ErrNoChangedFiles):
		respondError(c, http.StatusBadRequest, "no_changes", "新快照相对基线没有新增或修改的文件，已取消增量审查")
	case errors.Is(err, app.ErrSkillPayload):
		respondError(c, http.StatusBadRequest, "invalid_skills", err.Error())
	case errors.Is(err, tools.ErrInvalidScope):
		respondError(c, http.StatusBadRequest, "invalid_scope", scopeMsg)
	case errors.Is(err, workspace.ErrInvalidArchive):
		// 具体校验原因不回传，避免携带服务端路径；failed 会话行可按列表查询。
		respondError(c, http.StatusBadRequest, "invalid_archive", archiveMsg)
	default:
		return false
	}
	return true
}

// validScopePaths 校验读取范围路径为不含 NUL 的有效 UTF-8 文本；非法时写回 400。
func validScopePaths(c *gin.Context, analyze, denyRead []string) bool {
	for _, field := range [][]string{analyze, denyRead} {
		for _, entry := range field {
			if !utf8.ValidString(entry) || strings.ContainsRune(entry, 0) {
				respondError(c, http.StatusBadRequest, "invalid_scope", "路径必须为有效的 UTF-8 文本")
				return false
			}
		}
	}
	return true
}

type uploadForm struct {
	file       *multipart.FileHeader
	prompt     string
	skillIDs   []string
	idemKey    string
	projectID  *string
	baseTaskID string
}

// validateUploadForm 校验上传表单的文件与字段：文件数量与大小、需求原文
// 编码与长度、提交键长度、项目与基线编号。非法时写回 400 并返回 false。
func (a api) validateUploadForm(c *gin.Context) (uploadForm, bool) {
	file, err := c.FormFile("archive")
	if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return uploadForm{}, false
	}
	if err != nil {
		respondError(c, http.StatusBadRequest, "missing_archive", "必须以 multipart 提供一个 archive ZIP 文件")
		return uploadForm{}, false
	}
	if len(c.Request.MultipartForm.File) != 1 || len(c.Request.MultipartForm.File["archive"]) != 1 {
		respondError(c, http.StatusBadRequest, "invalid_archive_count", "一次只能提交一个 archive ZIP 文件")
		return uploadForm{}, false
	}
	if file.Size > workspace.DefaultLimits().MaxZipBytes {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return uploadForm{}, false
	}
	if file.Size == 0 {
		respondError(c, http.StatusBadRequest, "empty_archive", "压缩包为空文件")
		return uploadForm{}, false
	}
	prompt := c.PostForm("prompt")
	// 非法编码在入口拒绝：直接写库会被 PostgreSQL 以 22021 拒绝并表现为服务端错误。
	if !utf8.ValidString(prompt) {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明必须是 UTF-8 文本")
		return uploadForm{}, false
	}
	if utf8.RuneCountInString(prompt) > maxPromptRunes {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明超过长度限制")
		return uploadForm{}, false
	}
	form := uploadForm{
		file:     file,
		prompt:   prompt,
		skillIDs: parseSkillIDs(c.PostForm("skills")),
		idemKey:  c.GetHeader("Idempotency-Key"),
	}
	if len(form.idemKey) > maxIdempotencyKeyBytes || strings.HasPrefix(form.idemKey, app.GitHubReviewKeyPrefix) {
		respondError(c, http.StatusBadRequest, "invalid_idempotency_key", "提交键超过长度限制或使用了保留前缀")
		return uploadForm{}, false
	}
	// 可选项目归属：选中项目范围时新会话直接挂到该项目下。
	if id := c.PostForm("project_id"); id != "" {
		if !validUUID(id) {
			respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID")
			return uploadForm{}, false
		}
		if _, err := a.svc.Store.GetProject(c.Request.Context(), id); err != nil {
			respondError(c, http.StatusBadRequest, "project_not_found", "项目不存在或已删除")
			return uploadForm{}, false
		}
		form.projectID = &id
	}
	form.baseTaskID = strings.TrimSpace(c.PostForm("base_task_id"))
	if form.baseTaskID != "" && !validUUID(form.baseTaskID) {
		respondError(c, http.StatusBadRequest, "invalid_base_task_id", "基线会话编号须为 36 位 UUID")
		return uploadForm{}, false
	}
	return form, true
}

// createScan 处理 POST /api/scans：接收一个 archive ZIP 与可选 prompt，
// 同步导入固定快照后返回 scan_id。入口只做能立即判定的检查（字段、大小、
// 长度）；压缩包内容、路径与解压总量由导入流程校验。上传失败不触发模型调用。
func (a api) createScan(c *gin.Context) {
	// Content-Length 预检在解析请求体之前完成，超限请求不进入读取。
	if c.Request.ContentLength > maxUploadBytes {
		respondError(c, http.StatusRequestEntityTooLarge, "archive_too_large", "上传内容超过大小限制")
		return
	}
	form, ok := a.validateUploadForm(c)
	if !ok {
		return
	}
	path, err := saveUpload(form.file)
	if err != nil {
		respondInternal(c, err)
		return
	}
	defer os.Remove(path)

	scope := tools.Scope{Analyze: c.PostFormArray("analyze_paths"), DenyRead: c.PostFormArray("deny_read_paths")}
	if !validScopePaths(c, scope.Analyze, scope.DenyRead) {
		return
	}
	result, err := a.svc.ImportTask(c.Request.Context(), path, app.ScanInput{
		Goal: form.prompt, Key: form.idemKey, BaseTaskID: form.baseTaskID, SkillIDs: form.skillIDs, Scope: scope,
	})
	if err != nil {
		if !respondImportError(c, err,
			"分析及禁止读取的路径必须存在于压缩包中，使用相对路径",
			"压缩包无效：须为合法 ZIP 且符合路径与解压限制") {
			respondInternal(c, err)
		}
		return
	}
	// 归属在任务落库后单独写入：导入事务保持不变，幂等命中时同步为本次选择。
	if form.projectID != nil {
		if err := a.svc.Store.SetTaskProject(c.Request.Context(), result.Task.ID, form.projectID); err != nil {
			respondInternal(c, err)
			return
		}
	}
	respondJSON(c, http.StatusAccepted, createBody{ScanID: result.Task.ID, ImportStatus: result.Task.ImportStatus})
}

type createBody struct {
	ScanID       string `json:"scan_id"`
	ImportStatus string `json:"import_status"`
}

// limitBody 限制请求体总量；实际超限时下游解析返回 MaxBytesError，
// 由各入口转为自己的超限响应。
func limitBody(n int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, n)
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
