package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

type gitScanBody struct {
	GitURL        string   `json:"git_url"`
	Ref           string   `json:"ref"`
	Prompt        string   `json:"prompt"`
	ProjectID     string   `json:"project_id"`
	BaseTaskID    string   `json:"base_task_id"`
	SkillIDs      []string `json:"skill_ids"`
	AnalyzePaths  []string `json:"analyze_paths"`
	DenyReadPaths []string `json:"deny_read_paths"`
}

type gitCreateBody struct {
	ScanID       string  `json:"scan_id"`
	ImportStatus string  `json:"import_status"`
	GitCommit    *string `json:"git_commit,omitzero"`
}

// createGitScan 处理 POST /api/scans/git：校验受控 HTTP/HTTPS Git URL 与引用，
// 导出纯净只读快照（不含 .git/）并按既有流程入库。
func (a api) createGitScan(c *gin.Context) {
	var body gitScanBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	if !utf8.ValidString(body.Prompt) || utf8.RuneCountInString(body.Prompt) > maxPromptRunes {
		respondError(c, http.StatusBadRequest, "invalid_prompt", "需求说明须为有效 UTF-8 且不超过长度限制")
		return
	}
	idemKey := c.GetHeader("Idempotency-Key")
	if len(idemKey) > maxIdempotencyKeyBytes {
		respondError(c, http.StatusBadRequest, "invalid_idempotency_key", "提交键超过长度限制")
		return
	}
	var projectID *string
	if id := strings.TrimSpace(body.ProjectID); id != "" {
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
	baseTaskID := strings.TrimSpace(body.BaseTaskID)
	if baseTaskID != "" && !validUUID(baseTaskID) {
		respondError(c, http.StatusBadRequest, "invalid_base_task_id", "基线会话编号须为 36 位 UUID")
		return
	}
	for _, field := range [][]string{body.AnalyzePaths, body.DenyReadPaths} {
		for _, entry := range field {
			if !utf8.ValidString(entry) || strings.ContainsRune(entry, 0) {
				respondError(c, http.StatusBadRequest, "invalid_scope", "路径必须为有效的 UTF-8 文本")
				return
			}
		}
	}
	var skillIDs []string
	for _, id := range body.SkillIDs {
		id = strings.TrimSpace(id)
		if id != "" {
			skillIDs = append(skillIDs, id)
		}
	}

	result, err := a.svc.ImportGitTask(c.Request.Context(), app.GitScanInput{
		GitURL:     body.GitURL,
		GitRef:     body.Ref,
		Goal:       body.Prompt,
		Key:        idemKey,
		BaseTaskID: baseTaskID,
		SkillIDs:   skillIDs,
		Scope:      tools.Scope{Analyze: body.AnalyzePaths, DenyRead: body.DenyReadPaths},
	})
	switch {
	case err == nil:
		if projectID != nil {
			if err := a.svc.Store.SetTaskProject(c.Request.Context(), result.Task.ID, projectID); err != nil {
				respondInternal(c, err)
				return
			}
		}
		respondJSON(c, http.StatusAccepted, gitCreateBody{
			ScanID:       result.Task.ID,
			ImportStatus: result.Task.ImportStatus,
			GitCommit:    result.Task.GitCommit,
		})
	case errors.Is(err, workspace.ErrInvalidGitURL):
		respondError(c, http.StatusBadRequest, "invalid_git_url", err.Error())
	case errors.Is(err, workspace.ErrInvalidGitRef):
		respondError(c, http.StatusBadRequest, "invalid_git_ref", err.Error())
	case errors.Is(err, workspace.ErrGitFetchFailed):
		respondError(c, http.StatusBadGateway, "git_fetch_failed", err.Error())
	case errors.Is(err, app.ErrIdempotencyConflict):
		respondError(c, http.StatusConflict, "idempotency_conflict", "相同提交键已用于不同内容")
	case errors.Is(err, app.ErrBaseTaskNotReady):
		respondError(c, http.StatusBadRequest, "invalid_base_task", "增量基线会话不存在或快照尚未就绪")
	case errors.Is(err, app.ErrNoChangedFiles):
		respondError(c, http.StatusBadRequest, "no_changes", "新快照相对基线没有新增或修改的文件，已取消增量审查")
	case errors.Is(err, app.ErrSkillPayload):
		respondError(c, http.StatusBadRequest, "invalid_skills", err.Error())
	case errors.Is(err, tools.ErrInvalidScope):
		respondError(c, http.StatusBadRequest, "invalid_scope", "分析及禁止读取的路径必须存在于源码快照中，使用相对路径")
	case errors.Is(err, workspace.ErrInvalidArchive):
		respondError(c, http.StatusBadRequest, "invalid_archive", "导出的源码归档超过大小或路径安全限制")
	default:
		respondInternal(c, err)
	}
}
