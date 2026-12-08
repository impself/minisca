package app

import (
	"context"
	jsonv1 "encoding/json"
	"strings"

	"github.com/impself/minisca/internal/skillpkg"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

func (s *Service) handleToolRequest(ctx context.Context, svc *tools.Service, snapshotDigest, runID string, sourceState *runSourceState, msg map[string]jsonv1.RawMessage) map[string]any {
	var tool string
	if err := jsonv1.Unmarshal(msg["tool"], &tool); err != nil {
		return failResult("bad tool name")
	}
	// skill_read 只查技能库，不依赖快照服务；其余工具在无快照时统一拒绝。
	switch tool {
	case "skill_read":
		return s.handleSkillRead(ctx, runID, msg)
	case "tree", "search", "read", "read_symbol", "symbols", "attack_surface", "semgrep":
		if svc == nil {
			return failResult("no snapshot bound for tool probes")
		}
	}
	switch tool {
	case "tree":
		var params struct {
			Prefix string `json:"prefix"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad tree params")
		}
		result, err := svc.Tree(params.Prefix, params.Offset, params.Limit)
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "tree", "files": result.Files, "next": result.Next, "total": result.Total}
	case "search":
		var params struct {
			Needle          string `json:"needle"`
			FromPath        string `json:"from_path"`
			FromLine        int    `json:"from_line"`
			Limit           int    `json:"limit"`
			Path            string `json:"path"`
			Regex           bool   `json:"regex"`
			CaseInsensitive bool   `json:"case_insensitive"`
			ContextLines    int    `json:"context_lines"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad search params")
		}
		result, err := svc.SearchWithOptions(tools.SearchOptions{
			Needle:          params.Needle,
			FromPath:        params.FromPath,
			FromLine:        params.FromLine,
			Limit:           params.Limit,
			PathPrefix:      params.Path,
			Regex:           params.Regex,
			CaseInsensitive: params.CaseInsensitive,
			ContextLines:    params.ContextLines,
		})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "search", "hits": result.Hits, "has_more": result.HasMore, "next_path": result.NextPath, "next_line": result.NextLine}
	case "read_symbol":
		var params struct {
			Symbol           string `json:"symbol"`
			Path             string `json:"path"`
			IncludeRelations *bool  `json:"include_relations"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil || strings.TrimSpace(params.Symbol) == "" {
			return failResult("bad read_symbol params")
		}
		symName := strings.TrimSpace(params.Symbol)
		found, err := svc.Symbols(tools.SymbolsQuery{
			Path:   params.Path,
			Symbol: symName,
			Mode:   "definitions",
			Limit:  10,
		})
		if err != nil {
			return failResult(err.Error())
		}
		if len(found.Items) == 0 {
			return failResult("symbol definition not found: " + params.Symbol)
		}
		target := found.Items[0]
		result, err := svc.Read(target.Path, target.Start, target.End)
		if err != nil {
			return failResult(err.Error())
		}
		evidenceID, err := s.Store.RecordEvidence(ctx, runID, store.Evidence{
			SnapshotDigest: snapshotDigest,
			Path:           result.Path,
			StartLine:      result.Start,
			EndLine:        result.End,
			ContentSHA256:  result.SHA256,
			Role:           rawString(msg, "role"),
			WorkID:         rawString(msg, "work_id"),
		})
		if err != nil {
			return failResult(err.Error())
		}
		if sourceState != nil {
			sourceState.coverage.Record(result.Path, result.Start, result.End, result.TotalLines)
		}
		res := map[string]any{
			"type": "tool.result", "ok": true, "tool": "read_symbol",
			"symbol": target.Symbol, "path": result.Path,
			"start": result.Start, "end": result.End,
			"total_lines": result.TotalLines, "sha256": result.SHA256,
			"lines": result.Lines, "truncated": result.Truncated,
			"continue_line": result.ContinueLine, "role": result.Role.String(),
			"evidence_id": evidenceID,
		}
		if len(found.Items) > 1 {
			res["other_definitions"] = found.Items[1:]
		}
		includeRel := params.IncludeRelations == nil || *params.IncludeRelations
		if includeRel {
			if callers, cerr := svc.Symbols(tools.SymbolsQuery{Symbol: target.Symbol, Mode: "callers", Limit: 10}); cerr == nil && len(callers.Items) > 0 {
				res["callers"] = callers.Items
			}
			if callees, cerr := svc.Symbols(tools.SymbolsQuery{Path: target.Path, Symbol: target.Symbol, Mode: "callees", Limit: 15}); cerr == nil && len(callees.Items) > 0 {
				res["callees"] = callees.Items
			}
		}
		return res
	case "read":
		var params struct {
			Path  string `json:"path"`
			Start int    `json:"start"`
			End   int    `json:"end"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad read params")
		}
		result, err := svc.Read(params.Path, params.Start, params.End)
		if err != nil {
			return failResult(err.Error())
		}
		// role/work_id 是读取归属（planner/worker/verifier 及其工作项），
		// 供「双方独立确认」核对取证来自独立复核会话。
		evidenceID, err := s.Store.RecordEvidence(ctx, runID, store.Evidence{
			SnapshotDigest: snapshotDigest,
			Path:           result.Path,
			StartLine:      result.Start,
			EndLine:        result.End,
			ContentSHA256:  result.SHA256,
			Role:           rawString(msg, "role"),
			WorkID:         rawString(msg, "work_id"),
		})
		if err != nil {
			return failResult(err.Error())
		}
		if sourceState != nil {
			sourceState.coverage.Record(result.Path, result.Start, result.End, result.TotalLines)
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "read",
			"path": result.Path, "start": result.Start, "end": result.End,
			"total_lines": result.TotalLines, "sha256": result.SHA256,
			"lines": result.Lines, "truncated": result.Truncated,
			"continue_line": result.ContinueLine, "role": result.Role.String(),
			"evidence_id": evidenceID}
	case "symbols":
		var params struct {
			Path   string `json:"path"`
			Symbol string `json:"symbol"`
			Mode   string `json:"mode"`
			Limit  int    `json:"limit"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad symbols params")
		}
		result, err := svc.Symbols(tools.SymbolsQuery{
			Path: params.Path, Symbol: params.Symbol, Mode: params.Mode, Limit: params.Limit,
		})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "symbols",
			"tool_version": result.ToolVersion, "items": result.Items,
			"ambiguous": result.Ambiguous, "truncated": result.Truncated,
			"skipped_denied": result.SkippedDenied, "unsupported_files": result.UnsupportedFiles}
	case "attack_surface":
		var params tools.AttackSurfaceQuery
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad attack_surface params")
		}
		result, err := svc.AttackSurface(ctx, params)
		if err != nil {
			return failResult(err.Error())
		}
		// 只有全快照预检可成为报告清单；按路径或带自定义上限的查询不会替换它。
		if runID != "" && sourceState != nil && sourceState.surface == nil && params == (tools.AttackSurfaceQuery{}) {
			sourceState.surface = &result
		}
		return map[string]any{"type": "tool.result", "ok": true, "tool": "attack_surface",
			"tool_version": result.ToolVersion, "entrypoints": result.Entrypoints, "complete": result.Complete,
			"incomplete_reasons": result.IncompleteReasons, "dynamic_notes": result.DynamicNotes,
			"truncated": result.Truncated, "skipped_denied": result.SkippedDenied, "unsupported_files": result.UnsupportedFiles}
	case "semgrep":
		var params struct {
			Path  string `json:"path"`
			Limit int    `json:"limit"`
		}
		if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
			return failResult("bad semgrep params")
		}
		result, err := svc.Semgrep(ctx, tools.SemgrepOptions{Path: params.Path, Limit: params.Limit})
		if err != nil {
			return failResult(err.Error())
		}
		return map[string]any{"type": "tool.result", "ok": result.Status != "failed", "tool": "semgrep",
			"status": result.Status, "error": result.Error,
			"tool_version": result.ToolVersion, "rules_version": result.RulesVersion,
			"rules_digest": result.RulesDigest, "scanned_files": result.ScannedFiles,
			"skipped_denied": result.SkippedDenied, "unsupported_files": result.UnsupportedFiles,
			"truncated": result.Truncated, "findings": result.Findings}
	default:
		return failResult("unsupported tool " + tool)
	}
}

// handleSkillRead 仅允许 Agent 只读查阅技能包内的附属文档或脚本原文，
// 不执行脚本、不触碰宿主机文件系统、不计入受审源码证据或覆盖率。
func (s *Service) handleSkillRead(ctx context.Context, runID string, msg map[string]jsonv1.RawMessage) map[string]any {
	if s.Store == nil || runID == "" {
		return failResult("skill store unavailable")
	}
	var params struct {
		SkillID string `json:"skill_id"`
		Path    string `json:"path"`
		Start   int    `json:"start"`
		End     int    `json:"end"`
	}
	if err := jsonv1.Unmarshal(msg["params"], &params); err != nil {
		return failResult("bad skill_read params")
	}
	cleanPath, err := skillpkg.ValidateAttachedPath(params.Path)
	if err != nil {
		return failResult(err.Error())
	}
	content, err := s.Store.ReadRunSkillFile(ctx, runID, strings.TrimSpace(params.SkillID), cleanPath)
	if err != nil {
		return failResult("skill file not found")
	}
	allLines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	total := len(allLines)
	start := max(params.Start, 1)
	if start > total {
		start = total
	}
	end := params.End
	if end <= 0 || end > total {
		end = total
	}
	if end < start {
		end = start
	}
	const maxLines = 200
	truncated := false
	if end-start+1 > maxLines {
		end = start + maxLines - 1
		truncated = true
	}
	slice := allLines[start-1 : end]
	return map[string]any{
		"type":        "tool.result",
		"ok":          true,
		"tool":        "skill_read",
		"skill_id":    strings.TrimSpace(params.SkillID),
		"path":        cleanPath,
		"start":       start,
		"end":         end,
		"total_lines": total,
		"truncated":   truncated,
		"read_only":   true,
		"lines":       slice,
	}
}
