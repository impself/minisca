package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

// 工具注册表：反映服务端真实能力与限制，值取自 tools 包常量与本地实时检测结果。
func toolRegistry(ctx context.Context) []gin.H {
	inv := tools.InspectSemgrep(ctx, tools.SemgrepOptions{})
	semgrepLimits := gin.H{
		"driver":                inv.Driver,
		"rules_version":         inv.RulesVersion,
		"rule_files_count":      inv.RuleFilesCount,
		"rule_count":            inv.RuleCount,
		"languages":             strings.Join(inv.Languages, ","),
		"max_findings_per_call": tools.MaxSemgrepLimit,
		"offline_metrics":       true,
	}
	if inv.EngineVersion != "" {
		semgrepLimits["engine_version"] = inv.EngineVersion
	}
	semgrepDetails := gin.H{
		"rules_dir":    inv.RulesDir,
		"rules_digest": inv.RulesDigest,
		"rules":        inv.Rules,
	}
	if inv.Error != "" {
		semgrepDetails["error"] = inv.Error
	}
	return []gin.H{
		{
			"name": "tree", "status": "available",
			"summary": "分页浏览快照文件清单（前缀过滤）",
			"limits":  gin.H{"page": gin.H{"default": 50}},
		},
		{
			"name": "search", "status": "available",
			"summary": "大小写敏感子串检索，返回命中片段与续查游标",
			"limits":  gin.H{"snippet_width_chars": tools.SearchLineWidth, "page_default": 50},
		},
		{
			"name": "read", "status": "available",
			"summary": "分段读取原文，读取区间进入覆盖与证据登记",
			"limits":  gin.H{"max_lines_per_read": tools.MaxReadLines, "max_bytes_per_read": tools.ReadMaxBytes},
		},
		{
			"name": "symbols", "status": "available",
			"summary": "基于 Tree-sitter 官方 Go 绑定的定义与调用引用导航，保留同名符号歧义",
			"limits":  gin.H{"tool_version": tools.TreeSitterVersion, "max_items_per_call": tools.MaxSymbolsLimit, "languages": "go,python,java,ts"},
		},
		{
			"name": "semgrep", "status": inv.Status,
			"summary": "受控运行本地固定 Semgrep 规则集生成安全线索（不含在线规则库，结果须回读源码核对）",
			"limits":  semgrepLimits,
			"details": semgrepDetails,
		},
	}
}

// listTools 实现 GET /api/tools：平台工具注册表（只读展示）。
func (a api) listTools(c *gin.Context) {
	respondJSON(c, http.StatusOK, gin.H{"tools": toolRegistry(c.Request.Context())})
}

// listSkills 实现 GET /api/skills 与 POST /api/skills。
func (a api) listSkills(c *gin.Context) {
	skills, err := a.svc.Store.ListSkills(c.Request.Context())
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"skills": skills})
}

func (a api) createSkill(c *gin.Context) {
	body, ok := bindSkill(c)
	if !ok {
		return
	}
	id, err := a.svc.Store.CreateSkill(c.Request.Context(), body)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, gin.H{"id": id})
}

// updateSkill / deleteSkill 实现 PUT、DELETE /api/skills/:skill_id。
func (a api) updateSkill(c *gin.Context) {
	id := c.Param("skill_id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_skill_id", "技能编号须为 36 位 UUID")
		return
	}
	body, ok := bindSkill(c)
	if !ok {
		return
	}
	if err := a.svc.Store.UpdateSkill(c.Request.Context(), id, body); err != nil {
		if isNotFound(err) {
			respondError(c, http.StatusNotFound, "skill_not_found", "技能不存在")
			return
		}
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"ok": true})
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

func bindSkill(c *gin.Context) (store.Skill, bool) {
	var body store.Skill
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_skill", "技能须为 JSON 对象")
		return store.Skill{}, false
	}
	body.Title = strings.TrimSpace(body.Title)
	body.Instructions = strings.TrimSpace(body.Instructions)
	if body.Title == "" || body.Instructions == "" || !utf8.ValidString(body.Title) || !utf8.ValidString(body.Instructions) ||
		utf8.RuneCountInString(body.Title) > 20 || utf8.RuneCountInString(body.Instructions) > 2000 ||
		utf8.RuneCountInString(body.Description) > 40 {
		respondError(c, http.StatusBadRequest, "invalid_skill", "标题（20 字内）与调查指令（2000 字内）必填，说明不超过 40 字")
		return store.Skill{}, false
	}
	return body, true
}

func isNotFound(err error) bool {
	return errors.Is(err, store.ErrEvidenceNotFound)
}

// listSnapshotFiles 实现 GET /api/scans/:id/files：快照清单（浏览）。
func (a api) listSnapshotFiles(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	files, err := a.svc.SnapshotFiles(c.Request.Context(), id)
	if err != nil {
		respondScanOrInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"files": files})
}

// browseSnapshotFile 实现 GET /api/scans/:id/file?path=：只读浏览，
// 不写入覆盖与证据。
func (a api) browseSnapshotFile(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	path := c.Query("path")
	if path == "" || strings.Contains(path, "..") || strings.Contains(path, "\\") {
		respondError(c, http.StatusBadRequest, "invalid_path", "缺少 path 或路径非规范")
		return
	}
	lines, err := a.svc.BrowseFile(c.Request.Context(), id, path)
	if err != nil {
		if os.IsNotExist(err) {
			respondError(c, http.StatusNotFound, "file_not_found", "文件不在快照清单中")
			return
		}
		respondScanOrInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"path": path, "lines": lines})
}

// respondScanOrInternal 把浏览层的任务级错误归一为 404，其余走内部错误。
func respondScanOrInternal(c *gin.Context, err error) {
	if isNotFound(err) || errors.Is(err, app.ErrTaskNotReady) {
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在或源码未就绪")
		return
	}
	respondInternal(c, err)
}

// parseSkillIDs 解析上传表单的 skills 字段（逗号分隔的技能编号）。
func parseSkillIDs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if id := strings.TrimSpace(part); id != "" {
			out = append(out, id)
		}
	}
	return out
}
