package httpapi

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"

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
		{
			"name": "attack_surface", "status": "available",
			"summary": "从可读源码识别 HTTP 与命令行入口，返回位置及不完整原因",
			"limits":  gin.H{"tool_version": tools.AttackSurfaceVersion, "max_items_per_call": tools.MaxAttackSurfaceLimit, "languages": "go,python,java,ts,tsx"},
		},
	}
}

// listTools 实现 GET /api/tools：平台工具注册表（只读展示）。
func (a api) listTools(c *gin.Context) {
	respondJSON(c, http.StatusOK, gin.H{"tools": toolRegistry(c.Request.Context())})
}

// isRowNotFound 匹配 store 的通用 not-found sentinel（ErrEvidenceNotFound）；
// 证据、技能等各表共用这一个 sentinel，由调用点按自身语义转为各自的 404 文案。
func isRowNotFound(err error) bool {
	return errors.Is(err, store.ErrEvidenceNotFound)
}

// listSnapshotFiles 实现 GET /api/scans/:id/files：快照清单（浏览）。
func (a api) listSnapshotFiles(c *gin.Context) {
	id, ok := scanIDParam(c)
	if !ok {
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
	id, ok := scanIDParam(c)
	if !ok {
		return
	}
	path := c.Query("path")
	if !isSafeBrowsePath(path) {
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
	if isRowNotFound(err) || errors.Is(err, app.ErrTaskNotReady) {
		respondError(c, http.StatusNotFound, "scan_not_found", "会话不存在或源码未就绪")
		return
	}
	respondInternal(c, err)
}

// isSafeBrowsePath 拒绝空路径、绝对路径、反斜杠与空段/./.. 段，但不误杀 foo..bar.go 这类合法文件名。
func isSafeBrowsePath(path string) bool {
	if path == "" || strings.HasPrefix(path, "/") || strings.Contains(path, "\\") {
		return false
	}
	segs := strings.Split(path, "/")
	return !slices.ContainsFunc(segs, func(seg string) bool {
		return seg == "" || seg == "." || seg == ".."
	})
}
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

// registerWorkspaceRoutes 注册工具表路由。
func (a api) registerWorkspaceRoutes(r gin.IRoutes) {
	r.GET("/api/tools", a.listTools)
}
