package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/store"
)

const (
	maxProjectNameRunes = 100
	maxDescriptionRunes = 500
	maxProviderRunes    = 50
	maxModelFieldRunes  = 100
	maxBaseURLRunes     = 500
	maxTimeoutSeconds   = 600
	smallJSONBodyBytes  = 1 << 16
)

func limitSmallBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, smallJSONBodyBytes)
		c.Next()
	}
}

// validField 校验管理字段是 UTF-8 且不超过长度上限。
func validField(s string, maxRunes int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxRunes
}

// optionalRef 把请求体中的可空关联字段转成 store 参数；空串表示清空关联。
func optionalRef(s string) (*string, bool) {
	if s == "" {
		return nil, true
	}
	if !validUUID(s) {
		return nil, false
	}
	return &s, true
}

type projectBody struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func parseProjectBody(c *gin.Context) (store.ProjectInput, bool) {
	var body projectBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return store.ProjectInput{}, false
	}
	in := store.ProjectInput{
		Name:        strings.TrimSpace(body.Name),
		Description: strings.TrimSpace(body.Description),
	}
	if in.Name == "" || !validField(in.Name, maxProjectNameRunes) || !validField(in.Description, maxDescriptionRunes) {
		respondError(c, http.StatusBadRequest, "invalid_project", "项目名称与描述须为合法 UTF-8 文本且不超过长度限制")
		return store.ProjectInput{}, false
	}
	return in, true
}

func (a api) createProject(c *gin.Context) {
	in, ok := parseProjectBody(c)
	if !ok {
		return
	}
	p, err := a.svc.Store.CreateProject(c.Request.Context(), in)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, p)
}

func (a api) listProjects(c *gin.Context) {
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		respondError(c, http.StatusBadRequest, "invalid_query", "搜索词超过长度限制")
		return
	}
	projects, total, err := a.svc.Store.ListProjects(c.Request.Context(), 200, 0, query)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"projects": projects, "total": total})
}

func (a api) updateProject(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID")
		return
	}
	in, ok := parseProjectBody(c)
	if !ok {
		return
	}
	if _, err := a.svc.Store.UpdateProject(c.Request.Context(), id, in); err != nil {
		if errors.Is(err, store.ErrProjectNotFound) {
			respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

func (a api) deleteProject(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID")
		return
	}
	if err := a.svc.Store.DeleteProject(c.Request.Context(), id); err != nil {
		if errors.Is(err, store.ErrProjectNotFound) {
			respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

type modelProfileBody struct {
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	BaseURL        string `json:"base_url"`
	Model          string `json:"model"`
	TimeoutSeconds int    `json:"timeout_seconds"`
	Enabled        *bool  `json:"enabled"`
}

func parseModelProfileBody(c *gin.Context) (store.ModelProfileInput, bool, bool) {
	var body modelProfileBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return store.ModelProfileInput{}, false, false
	}
	in := store.ModelProfileInput{
		Name:           strings.TrimSpace(body.Name),
		Provider:       strings.TrimSpace(body.Provider),
		BaseURL:        strings.TrimSpace(body.BaseURL),
		Model:          strings.TrimSpace(body.Model),
		TimeoutSeconds: body.TimeoutSeconds,
		Enabled:        true,
	}
	if body.Enabled != nil {
		in.Enabled = *body.Enabled
	}
	if in.Name == "" || !validField(in.Name, maxProjectNameRunes) ||
		!validField(in.Provider, maxProviderRunes) ||
		!validField(in.BaseURL, maxBaseURLRunes) ||
		!validField(in.Model, maxModelFieldRunes) ||
		in.TimeoutSeconds < 0 || in.TimeoutSeconds > maxTimeoutSeconds {
		respondError(c, http.StatusBadRequest, "invalid_profile", "模型配置字段非法或超过长度限制")
		return store.ModelProfileInput{}, false, false
	}
	return in, true, body.Enabled != nil
}

func (a api) createModelProfile(c *gin.Context) {
	in, ok, _ := parseModelProfileBody(c)
	if !ok {
		return
	}
	p, err := a.svc.Store.CreateModelProfile(c.Request.Context(), in)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, p)
}

func (a api) listModelProfiles(c *gin.Context) {
	limit, offset, ok := pageParams(c)
	if !ok {
		return
	}
	profiles, _, err := a.svc.Store.ListModelProfiles(c.Request.Context(), limit, offset)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"profiles": profiles})
}

func (a api) updateModelProfile(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_profile_id", "模型配置编号须为 36 位 UUID")
		return
	}
	ctx := c.Request.Context()
	current, err := a.svc.Store.GetModelProfile(ctx, id)
	if errors.Is(err, store.ErrModelProfileNotFound) {
		respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	in, ok, enabledSet := parseModelProfileBody(c)
	if !ok {
		return
	}
	// enabled 省略时保留原值，避免只改名称就把已停用配置重新启用。
	if !enabledSet {
		in.Enabled = current.Enabled
	}
	if _, err := a.svc.Store.UpdateModelProfile(ctx, id, in); err != nil {
		if errors.Is(err, store.ErrModelProfileNotFound) {
			respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

func (a api) deleteModelProfile(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_profile_id", "模型配置编号须为 36 位 UUID")
		return
	}
	if err := a.svc.Store.DeleteModelProfile(c.Request.Context(), id); err != nil {
		if errors.Is(err, store.ErrModelProfileNotFound) {
			respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

func (a api) setAgentSessionProject(c *gin.Context) {
	a.setProjectRef(c, "session_id", "invalid_session_id", "会话编号须为 36 位 UUID",
		a.svc.Store.SetAgentSessionProject, "session_not_found", "会话不存在")
}

func (a api) setTaskProject(c *gin.Context) {
	a.setProjectRef(c, "id", "invalid_scan_id", "会话编号须为 36 位 UUID",
		a.svc.Store.SetTaskProject, "scan_not_found", "会话不存在")
}

func (a api) setProjectRef(c *gin.Context, idParam, invalidCode, invalidMessage string,
	set func(context.Context, string, *string) error, notFoundCode, notFoundMessage string) {
	id := c.Param(idParam)
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, invalidCode, invalidMessage)
		return
	}
	var body struct {
		ProjectID *string `json:"project_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	var projectID *string
	if body.ProjectID != nil {
		var ok bool
		projectID, ok = optionalRef(*body.ProjectID)
		if !ok {
			respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID 或空串")
			return
		}
	}
	err := set(c.Request.Context(), id, projectID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrProjectNotFound):
		respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
	case errors.Is(err, store.ErrAgentSessionNotFound), errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, notFoundCode, notFoundMessage)
	default:
		respondInternal(c, err)
	}
}

func (a api) setAgentSessionModel(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	var body struct {
		ProfileID *string `json:"profile_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	var profileID *string
	if body.ProfileID != nil {
		var ok bool
		profileID, ok = optionalRef(*body.ProfileID)
		if !ok {
			respondError(c, http.StatusBadRequest, "invalid_profile_id", "模型配置编号须为 36 位 UUID 或空串")
			return
		}
	}
	err := a.svc.Store.SetAgentSessionModel(c.Request.Context(), id, profileID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrModelProfileNotFound):
		respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
	case errors.Is(err, store.ErrAgentSessionNotFound):
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
	default:
		respondInternal(c, err)
	}
}
