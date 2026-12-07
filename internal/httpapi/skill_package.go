package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/skillpkg"
	"github.com/impself/minisca/internal/store"
)

type skillFileWriteBody struct {
	Binary  bool   `json:"binary"`
	Path    string `json:"path"`
	Content string `json:"content"`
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
