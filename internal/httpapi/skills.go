package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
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

type skillFileWriteBody struct {
	Binary  bool   `json:"binary"`
	Path    string `json:"path"`
	Content string `json:"content"`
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
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	detail, err := a.svc.Store.GetSkill(c.Request.Context(), id)
	if err != nil {
		if isNotFound(err) {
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
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	sk, ok := bindSkill(c)
	if !ok {
		return
	}
	if err := a.svc.Store.UpdateSkill(c.Request.Context(), id, sk); err != nil {
		if isNotFound(err) {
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
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	if err := a.svc.Store.DeleteSkill(c.Request.Context(), id); err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

// importSkill 支持上传 .zip 技能压缩包（含 SKILL.md 与 scripts/references 等附属文件）
// 或单个 .md / SKILL.md 文件。可选表单字段 skill_id 用于覆盖已有技能包。
func (a api) importSkill(c *gin.Context) {
	fh, err := c.FormFile("file")
	if err != nil {
		respondError(c, http.StatusBadRequest, "missing_file", "请上传 .zip 技能压缩包或 .md 文件")
		return
	}
	if fh.Size <= 0 || fh.Size > skillpkg.MaxZipBytes {
		respondError(c, http.StatusBadRequest, "invalid_skill_package", "上传文件为空或超过 10 MiB 上限")
		return
	}
	src, err := fh.Open()
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill_package", "无法读取上传文件")
		return
	}
	defer src.Close()
	raw, err := io.ReadAll(io.LimitReader(src, skillpkg.MaxZipBytes+1))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill_package", "读取上传文件失败")
		return
	}
	if int64(len(raw)) > skillpkg.MaxZipBytes {
		respondError(c, http.StatusBadRequest, "invalid_skill_package", "上传文件超过 10 MiB 上限")
		return
	}

	ext := strings.ToLower(path.Ext(strings.ReplaceAll(fh.Filename, "\\", "/")))
	var pkg skillpkg.Package
	switch ext {
	case ".zip":
		pkg, err = skillpkg.ParseZip(raw, fh.Filename)
	case ".md", ".markdown":
		pkg, err = skillpkg.ParseMarkdownFile(fh.Filename, raw)
	default:
		respondError(c, http.StatusBadRequest, "unsupported_skill_file", "仅支持上传 .zip 技能压缩包或 .md / SKILL.md 文件")
		return
	}
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill_package", err.Error())
		return
	}

	sk := store.Skill{
		Slug:         pkg.Slug,
		Title:        pkg.Title,
		Description:  pkg.Description,
		Instructions: pkg.Instructions,
		SkillMD:      pkg.SkillMD,
		IconKey:      pkg.IconKey,
		Tags:         pkg.Tags,
	}
	files := make([]store.SkillFile, 0, len(pkg.Files))
	for _, f := range pkg.Files {
		files = append(files, store.SkillFile{
			Path:      f.Path,
			Content:   f.Content,
			SizeBytes: f.Size,
			Binary:    f.Binary,
		})
	}

	targetID := strings.TrimSpace(c.PostForm("skill_id"))
	if targetID != "" {
		if !validUUID(targetID) {
			respondError(c, http.StatusBadRequest, "invalid_skill_id", "目标技能编号须为 36 位 UUID")
			return
		}
		if err := a.svc.Store.ReplaceSkillPackage(c.Request.Context(), targetID, sk, files); err != nil {
			if isNotFound(err) {
				respondError(c, http.StatusNotFound, "skill_not_found", "目标技能不存在")
				return
			}
			respondInternal(c, err)
			return
		}
		detail, err := a.svc.Store.GetSkill(c.Request.Context(), targetID)
		if err != nil {
			respondInternal(c, err)
			return
		}
		respondJSON(c, http.StatusOK, detail)
		return
	}

	id, err := a.svc.Store.CreateSkillPackage(c.Request.Context(), sk, files)
	if err != nil {
		respondInternal(c, err)
		return
	}
	detail, err := a.svc.Store.GetSkill(c.Request.Context(), id)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, detail)
}

func (a api) exportSkillZip(c *gin.Context) {
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	detail, err := a.svc.Store.GetSkill(c.Request.Context(), id)
	if err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	storedFiles, err := a.svc.Store.ListSkillFilesWithContent(c.Request.Context(), id)
	if err != nil {
		respondInternal(c, err)
		return
	}
	pkgFiles := make([]skillpkg.File, 0, len(storedFiles))
	for _, f := range storedFiles {
		pkgFiles = append(pkgFiles, skillpkg.File{Path: f.Path, Content: f.Content, Size: f.SizeBytes, Binary: f.Binary})
	}
	slug := skillpkg.NormalizeSlug(detail.Slug)
	if slug == "custom-skill" && detail.Title != "" {
		slug = skillpkg.NormalizeSlug(detail.Title)
	}
	data, err := skillpkg.ExportZip(skillpkg.Package{
		Slug:         slug,
		Title:        detail.Title,
		Description:  detail.Description,
		Instructions: detail.Instructions,
		SkillMD:      detail.SkillMD,
		Files:        pkgFiles,
	})
	if err != nil {
		respondInternal(c, err)
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.zip"`, slug))
	c.Data(http.StatusOK, "application/zip", data)
}

func (a api) getSkillFile(c *gin.Context) {
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	cleanPath, err := skillpkg.ValidateAttachedPath(c.Query("path"))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	f, err := a.svc.Store.GetSkillFile(c.Request.Context(), id, cleanPath)
	if err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "file_not_found", "技能文件不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, f)
}

func (a api) upsertSkillFile(c *gin.Context) {
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	var body skillFileWriteBody
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_file", "请求须为 JSON 对象")
		return
	}
	cleanPath, err := skillpkg.ValidateAttachedPath(body.Path)
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	size, err := skillpkg.AttachmentSize(cleanPath, body.Content, body.Binary)
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_file", err.Error())
		return
	}
	existing, err := a.svc.Store.ListSkillFiles(c.Request.Context(), id)
	if err != nil {
		respondInternal(c, err)
		return
	}
	exists := false
	for _, item := range existing {
		if item.Path == cleanPath {
			exists = true
			break
		}
	}
	if !exists && len(existing) >= skillpkg.MaxEntries-1 {
		respondError(c, http.StatusBadRequest, "too_many_files", "技能包附属文件数量已达上限")
		return
	}
	saved, err := a.svc.Store.UpsertSkillFile(c.Request.Context(), id, store.SkillFile{
		Path: cleanPath, Content: body.Content, SizeBytes: size, Binary: body.Binary,
	})
	if err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, saved)
}

func (a api) deleteSkillFile(c *gin.Context) {
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	cleanPath, err := skillpkg.ValidateAttachedPath(c.Query("path"))
	if err != nil {
		respondError(c, http.StatusBadRequest, "invalid_path", err.Error())
		return
	}
	if err := a.svc.Store.DeleteSkillFile(c.Request.Context(), id, cleanPath); err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "file_not_found", "技能文件不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
}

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

	// 优先采用标准 SKILL.md 文本：自动提取 frontmatter（name/title/description/tags）与正文指令。
	if strings.TrimSpace(body.SkillMD) != "" {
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

	// 兼容按结构化字段（title + instructions）提交，自动生成标准 SKILL.md。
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

// createFindingSkillDraft 处理 POST /api/scans/:id/runs/:run_id/findings/:index/skill-draft：
// 严格要求对应漏洞候选的人工判定为 verdict=confirmed，仅用预定义模板与技术栈标签组装 SKILL.md 草稿。
func (a api) createFindingSkillDraft(c *gin.Context) {
	scanID := c.Param("id")
	runID := c.Param("run_id")
	if !validUUID(scanID) || !validUUID(runID) {
		respondError(c, http.StatusBadRequest, "invalid_id", "会话或运行编号须为 36 位 UUID")
		return
	}
	index, err := strconv.Atoi(c.Param("index"))
	if err != nil || index < 0 {
		respondError(c, http.StatusBadRequest, "invalid_index", "候选下标须为非负整数")
		return
	}
	var body struct {
		Category string `json:"category"`
	}
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&body); err != nil && !errors.Is(err, io.EOF) {
			respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
			return
		}
	}
	draft, err := a.svc.BuildFindingSkillDraft(c.Request.Context(), scanID, runID, index, body.Category)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, draft)
	case errors.Is(err, store.ErrEvidenceNotFound):
		respondError(c, http.StatusNotFound, "finding_not_found", "运行不存在或漏洞候选下标超出范围")
	case errors.Is(err, app.ErrFindingNotConfirmed):
		respondError(c, http.StatusConflict, "finding_not_confirmed", "仅人工确认为已确认（verdict=confirmed）的漏洞候选可生成技能草稿")
	case errors.Is(err, app.ErrInvalidSkillCategory):
		respondError(c, http.StatusBadRequest, "invalid_category", "指定的漏洞模板类别不受支持")
	default:
		respondInternal(c, err)
	}
}

// recommendSkills 处理 GET /api/scans/:id/recommended-skills：
// 只读提取就绪快照的语言与框架标签，匹配已有技能的 tags 并排序返回；由用户点击后显式加入审查。
func (a api) recommendSkills(c *gin.Context) {
	scanID := c.Param("id")
	if !validUUID(scanID) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	out, err := a.svc.RecommendSkills(c.Request.Context(), scanID)
	if err != nil {
		respondScanOrInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, out)
}

func normalizeSkillIcon(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "audit", "auth", "inject", "secret", "custom":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return ""
	}
}
