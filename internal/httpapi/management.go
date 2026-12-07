package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/llm"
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
	jsonBodyBytes       = 2 << 20
	skillImportBytes    = 12 << 20
)

func limitSmallBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, smallJSONBodyBytes)
		c.Next()
	}
}

func limitJSONBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, jsonBodyBytes)
		c.Next()
	}
}

func limitSkillImportBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, skillImportBytes)
		c.Next()
	}
}

// validField 校验管理字段是 UTF-8 且不超过长度上限。
func validField(s string, maxRunes int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= maxRunes
}

const maxAPIKeyRunes = 512

type modelProfileBody struct {
	Name           string  `json:"name"`
	Provider       string  `json:"provider"`
	BaseURL        string  `json:"base_url"`
	Model          string  `json:"model"`
	APIKey         *string `json:"api_key"`
	ClearAPIKey    bool    `json:"clear_api_key"`
	TimeoutSeconds int     `json:"timeout_seconds"`
	Enabled        *bool   `json:"enabled"`
	IsActive       *bool   `json:"is_active"`
}

type parsedModelProfile struct {
	input       store.ModelProfileInput
	enabledSet  bool
	isActiveSet bool
}

func parseModelProfileBody(c *gin.Context, isUpdate bool) (parsedModelProfile, bool) {
	var body modelProfileBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return parsedModelProfile{}, false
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
	if body.IsActive != nil {
		in.IsActive = *body.IsActive
	}
	if body.ClearAPIKey {
		in.APIKey = ""
		in.KeepAPIKey = false
	} else if body.APIKey != nil && strings.TrimSpace(*body.APIKey) != "" {
		in.APIKey = strings.TrimSpace(*body.APIKey)
		in.KeepAPIKey = false
	} else if isUpdate {
		in.KeepAPIKey = true
	}
	if in.Name == "" || !validField(in.Name, maxProjectNameRunes) ||
		!validField(in.Provider, maxProviderRunes) ||
		!validField(in.BaseURL, maxBaseURLRunes) ||
		!validField(in.Model, maxModelFieldRunes) ||
		!validField(in.APIKey, maxAPIKeyRunes) ||
		in.TimeoutSeconds < 0 || in.TimeoutSeconds > maxTimeoutSeconds {
		respondError(c, http.StatusBadRequest, "invalid_profile", "模型配置字段非法或超过长度限制")
		return parsedModelProfile{}, false
	}
	if in.BaseURL != "" {
		if err := llm.ValidateBaseURL(in.BaseURL); err != nil {
			respondError(c, http.StatusBadRequest, "invalid_base_url", "Base URL 不受允许：仅支持 http/https 且禁止访问云元数据或未白名单私网地址")
			return parsedModelProfile{}, false
		}
	}
	return parsedModelProfile{
		input:       in,
		enabledSet:  body.Enabled != nil,
		isActiveSet: body.IsActive != nil,
	}, true
}

func (a api) createModelProfile(c *gin.Context) {
	parsed, ok := parseModelProfileBody(c, false)
	if !ok {
		return
	}
	if parsed.input.IsActive && parsed.input.Enabled {
		candidate := store.ModelProfile{
			Provider:       parsed.input.Provider,
			BaseURL:        parsed.input.BaseURL,
			Model:          parsed.input.Model,
			APIKey:         parsed.input.APIKey,
			TimeoutSeconds: parsed.input.TimeoutSeconds,
			Enabled:        true,
		}
		if err := a.svc.ValidateActiveProfile(candidate); err != nil {
			respondError(c, http.StatusConflict, "invalid_active_profile", err.Error())
			return
		}
	}
	p, err := a.svc.Store.CreateModelProfile(c.Request.Context(), parsed.input)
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
	parsed, ok := parseModelProfileBody(c, true)
	if !ok {
		return
	}
	in := parsed.input
	// enabled / is_active 省略时保留原值，避免只改名称就把已停用或已生效状态冲掉。
	if !parsed.enabledSet {
		in.Enabled = current.Enabled
	}
	if !parsed.isActiveSet {
		in.IsActive = current.IsActive
	}
	// 保留密钥时地址不得变化：专属密钥只对保存它的服务地址有效，
	// 与连接测试共用同一条规则。
	if err := a.svc.ValidateProfileKeyBinding(current, in.BaseURL, in.KeepAPIKey); err != nil {
		respondError(c, http.StatusConflict, "api_key_address_changed", err.Error())
		return
	}
	if in.IsActive && in.Enabled {
		effectiveKey := in.APIKey
		if in.KeepAPIKey {
			effectiveKey = current.APIKey
		}
		candidate := store.ModelProfile{
			Provider:       in.Provider,
			BaseURL:        in.BaseURL,
			Model:          in.Model,
			APIKey:         effectiveKey,
			TimeoutSeconds: in.TimeoutSeconds,
			Enabled:        true,
		}
		if err := a.svc.ValidateActiveProfile(candidate); err != nil {
			respondError(c, http.StatusConflict, "invalid_active_profile", err.Error())
			return
		}
	}
	updated, err := a.svc.Store.UpdateModelProfile(ctx, id, in)
	if err != nil {
		if errors.Is(err, store.ErrModelProfileNotFound) {
			respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true, "profile": updated})
}

func (a api) activateModelProfile(c *gin.Context) {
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
	current.Enabled = true
	if err := a.svc.ValidateActiveProfile(current); err != nil {
		respondError(c, http.StatusConflict, "invalid_active_profile", err.Error())
		return
	}
	p, err := a.svc.Store.ActivateModelProfile(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrModelProfileNotFound) {
			respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, p)
}

func (a api) testModelConnection(c *gin.Context) {
	var body struct {
		ProfileID      string `json:"profile_id"`
		Provider       string `json:"provider"`
		BaseURL        string `json:"base_url"`
		Model          string `json:"model"`
		APIKey         string `json:"api_key"`
		TimeoutSeconds int    `json:"timeout_seconds"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	profileID := strings.TrimSpace(body.ProfileID)
	if profileID != "" && !validUUID(profileID) {
		respondError(c, http.StatusBadRequest, "invalid_profile_id", "模型配置编号须为 36 位 UUID")
		return
	}
	if !validField(strings.TrimSpace(body.Provider), maxProviderRunes) ||
		!validField(strings.TrimSpace(body.BaseURL), maxBaseURLRunes) ||
		!validField(strings.TrimSpace(body.Model), maxModelFieldRunes) ||
		!validField(strings.TrimSpace(body.APIKey), maxAPIKeyRunes) ||
		body.TimeoutSeconds < 0 || body.TimeoutSeconds > maxTimeoutSeconds {
		respondError(c, http.StatusBadRequest, "invalid_profile", "测试参数非法或超过长度限制")
		return
	}
	if trimmedURL := strings.TrimSpace(body.BaseURL); trimmedURL != "" {
		if err := llm.ValidateBaseURL(trimmedURL); err != nil {
			respondError(c, http.StatusBadRequest, "invalid_base_url", "Base URL 不受允许：仅支持 http/https 且禁止访问云元数据或未白名单私网地址")
			return
		}
	}
	res := a.svc.TestModelConnection(c.Request.Context(), app.TestModelConnectionInput{
		ProfileID:      profileID,
		Provider:       strings.TrimSpace(body.Provider),
		BaseURL:        strings.TrimSpace(body.BaseURL),
		Model:          strings.TrimSpace(body.Model),
		APIKey:         strings.TrimSpace(body.APIKey),
		TimeoutSeconds: body.TimeoutSeconds,
	})
	respondJSON(c, http.StatusOK, res)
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
