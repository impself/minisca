package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/skillpkg"
	"github.com/impself/minisca/internal/store"
)

const (
	maxSkillTitleRunes = 80
	maxSkillDescRunes  = 300
)

type skillWriteBody struct {
	Slug         string   `json:"slug"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Instructions string   `json:"instructions"`
	SkillMD      string   `json:"skill_md"`
	IconKey      string   `json:"icon_key"`
	Tags         []string `json:"tags"`
	SourceRunID  string   `json:"source_run_id"`
}

func (a api) listSkills(c *gin.Context) {
	skills, err := a.svc.Store.ListSkills(c.Request.Context())
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"skills": skills})
}

func (a api) getSkill(c *gin.Context) {
	id, ok := skillIDParam(c)
	if !ok {
		return
	}
	detail, err := a.svc.Store.GetSkill(c.Request.Context(), id)
	if err != nil {
		if isRowNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, detail)
}

func (a api) createSkill(c *gin.Context) {
	sk, ok := bindSkill(c)
	if !ok {
		return
	}
	id, err := a.svc.Store.CreateSkill(c.Request.Context(), sk)
	if err != nil {
		if errors.Is(err, store.ErrSourceRunNotFound) {
			respondError(c, http.StatusBadRequest, "invalid_source_run", "指定的来源运行不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, gin.H{"id": id})
}

func (a api) updateSkill(c *gin.Context) {
	id, ok := skillIDParam(c)
	if !ok {
		return
	}
	sk, ok := bindSkill(c)
	if !ok {
		return
	}
	if err := a.svc.Store.UpdateSkill(c.Request.Context(), id, sk); err != nil {
		if isRowNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	detail, err := a.svc.Store.GetSkill(c.Request.Context(), id)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, detail)
}

func (a api) deleteSkill(c *gin.Context) {
	id, ok := skillIDParam(c)
	if !ok {
		return
	}
	if err := a.svc.Store.DeleteSkill(c.Request.Context(), id); err != nil {
		if isRowNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

// bindSkill 解析技能写入请求体：SKILL.md 文本优先，其次按结构化字段处理。
func bindSkill(c *gin.Context) (store.Skill, bool) {
	var body skillWriteBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill", "技能须为 JSON 对象")
		return store.Skill{}, false
	}

	var sourceRunID *string
	if trimmed := strings.TrimSpace(body.SourceRunID); trimmed != "" {
		if !validUUID(trimmed) {
			respondError(c, http.StatusBadRequest, "invalid_source_run", "来源运行编号须为 36 位 UUID")
			return store.Skill{}, false
		}
		sourceRunID = &trimmed
	}

	if strings.TrimSpace(body.SkillMD) != "" {
		return bindSkillMD(c, body, sourceRunID)
	}
	return bindStructuredSkill(c, body, sourceRunID)
}

// bindSkillMD 从标准 SKILL.md 文本自动提取 frontmatter（name/title/description/tags）
// 与正文指令，请求体中的同名字段作为覆盖值。
func bindSkillMD(c *gin.Context, body skillWriteBody, sourceRunID *string) (store.Skill, bool) {
	fallback := strings.TrimSpace(body.Slug)
	if fallback == "" {
		fallback = strings.TrimSpace(body.Title)
	}
	parsed, err := skillpkg.ParseSkillMD(body.SkillMD, fallback)
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill", err.Error())
		return store.Skill{}, false
	}
	title := parsed.Title
	if t := strings.TrimSpace(body.Title); t != "" {
		title = t
	}
	desc := parsed.Description
	if d := strings.TrimSpace(body.Description); d != "" {
		desc = d
	}
	slug := parsed.Slug
	if s := strings.TrimSpace(body.Slug); s != "" {
		slug = skillpkg.NormalizeSlug(s)
	}
	icon := parsed.IconKey
	if ik := normalizeSkillIcon(body.IconKey); ik != "" {
		icon = ik
	}
	tags := parsed.Tags
	if body.Tags != nil {
		tags = skillpkg.NormalizeTags(body.Tags)
	}
	if title == "" || utf8.RuneCountInString(title) > maxSkillTitleRunes || utf8.RuneCountInString(desc) > maxSkillDescRunes {
		respondError(c, http.StatusBadRequest, "invalid_skill", "技能名称不超过 80 字，说明不超过 300 字")
		return store.Skill{}, false
	}
	return store.Skill{
		Slug:         slug,
		Title:        title,
		Description:  desc,
		Instructions: parsed.Body,
		SkillMD:      parsed.Raw,
		IconKey:      icon,
		Tags:         tags,
		SourceRunID:  sourceRunID,
	}, true
}

// bindStructuredSkill 兼容按结构化字段（title + instructions）提交，自动生成标准 SKILL.md。
func bindStructuredSkill(c *gin.Context, body skillWriteBody, sourceRunID *string) (store.Skill, bool) {
	title := strings.TrimSpace(body.Title)
	desc := strings.TrimSpace(body.Description)
	inst := strings.TrimSpace(body.Instructions)
	if title == "" || inst == "" || !utf8.ValidString(title) || !utf8.ValidString(inst) ||
		utf8.RuneCountInString(title) > maxSkillTitleRunes ||
		utf8.RuneCountInString(desc) > maxSkillDescRunes ||
		int64(len(inst)) > skillpkg.MaxSkillMDBytes {
		respondError(c, http.StatusBadRequest, "invalid_skill", "标题（80 字内）与调查指令必填，说明不超过 300 字")
		return store.Skill{}, false
	}
	slug := skillpkg.NormalizeSlug(body.Slug)
	if strings.TrimSpace(body.Slug) == "" {
		slug = skillpkg.NormalizeSlug(title)
	}
	icon := normalizeSkillIcon(body.IconKey)
	if icon == "" {
		icon = "custom"
	}
	tags := skillpkg.NormalizeTags(body.Tags)
	return store.Skill{
		Slug:         slug,
		Title:        title,
		Description:  desc,
		Instructions: inst,
		SkillMD:      skillpkg.BuildSkillMD(slug, title, desc, inst, tags...),
		IconKey:      icon,
		Tags:         tags,
		SourceRunID:  sourceRunID,
	}, true
}

func normalizeSkillIcon(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "audit", "auth", "inject", "secret", "custom":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}

// registerSkillRoutes 注册技能增删改查、包导入导出与附属文件路由。
func (a api) registerSkillRoutes(r gin.IRoutes) {
	r.GET("/api/skills", a.listSkills)
	r.POST("/api/skills", limitBody(jsonBodyBytes), a.createSkill)
	r.POST("/api/skills/import", limitBody(skillImportBytes), a.importSkill)
	r.GET("/api/skills/:skill_id", a.getSkill)
	r.PUT("/api/skills/:skill_id", limitBody(jsonBodyBytes), a.updateSkill)
	r.DELETE("/api/skills/:skill_id", a.deleteSkill)
	r.GET("/api/skills/:skill_id/export.zip", a.exportSkillZip)
	r.GET("/api/skills/:skill_id/file", a.getSkillFile)
	r.PUT("/api/skills/:skill_id/file", limitBody(jsonBodyBytes), a.upsertSkillFile)
	r.DELETE("/api/skills/:skill_id/file", a.deleteSkillFile)
}
