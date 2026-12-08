package app

import (
	"fmt"
	"strings"

	"github.com/impself/minisca/internal/tools"
)

type reportEntrypoint struct {
	tools.AttackSurfaceEntry
	CoverageStatus string `json:"coverage_status"`
}

type reportAttackSurface struct {
	tools.AttackSurfaceResult
	Entrypoints []reportEntrypoint `json:"entrypoints"`
	GapSummary  map[string]int     `json:"gap_summary"`
}

func (state *runSourceState) attachAttackSurface(doc map[string]any, candidates, excluded []reportFinding) {
	refsByPath := make(map[string][]reportRef)
	for _, group := range [][]reportFinding{candidates, excluded} {
		for _, finding := range group {
			for _, ref := range finding.Refs {
				refsByPath[ref.Path] = append(refsByPath[ref.Path], ref)
			}
			for _, step := range finding.TraceSteps {
				refsByPath[step.Path] = append(refsByPath[step.Path], step.reportRef)
			}
		}
	}
	audit := reportAttackSurface{
		AttackSurfaceResult: *state.surface,
		Entrypoints:         make([]reportEntrypoint, 0, len(state.surface.Entrypoints)),
		GapSummary:          map[string]int{"unread": 0, "read_unconcluded": 0, "covered": 0},
	}
	// open_items 已由 handleRunFinish 校验为非空数组，这里直接断言类型。
	openItems := doc["open_items"].([]any)
	statuses := make([]string, len(state.surface.Entrypoints))
	details := make([]string, len(state.surface.Entrypoints))
	coveredRoutes := make(map[string]bool)
	for i, entry := range state.surface.Entrypoints {
		status := "unread"
		detail := "入口定位行尚未读取"
		// 入口首行已读即记入已读；只要候选或排除项引用落在入口函数体区间 [Start, End] 内，即视为已覆盖。
		if state.coverage.Contains(entry.Path, entry.Start, entry.Start) {
			status = "read_unconcluded"
			detail = "已读取入口定位行，尚无引用该位置的结论"
			if overlapsReportRef(refsByPath[entry.Path], entry.Start, entry.End) {
				status = "covered"
				if entry.Route != "" {
					coveredRoutes[entry.Path+"\x00"+entry.Route] = true
				}
			}
		}
		statuses[i] = status
		details[i] = detail
	}
	// 同文件同路由的薄委托入口（如 Servlet doGet 转发至同文件 doPost）已读且主入口已覆盖时，归入已覆盖。
	for i, entry := range state.surface.Entrypoints {
		if statuses[i] == "read_unconcluded" && entry.Route != "" && entry.End-entry.Start <= 20 &&
			coveredRoutes[entry.Path+"\x00"+entry.Route] {
			statuses[i] = "covered"
		}
		audit.GapSummary[statuses[i]]++
		audit.Entrypoints = append(audit.Entrypoints, reportEntrypoint{AttackSurfaceEntry: entry, CoverageStatus: statuses[i]})
		if statuses[i] != "covered" && entry.Role == tools.RolePrimary.String() {
			openItems = append(openItems, reportOpenItem{Kind: "entrypoint_gap", Detail: details[i], EntrypointID: entry.ID})
		}
	}
	doc["attack_surface"] = audit
	doc["open_items"] = openItems
}

func overlapsReportRef(refs []reportRef, start, end int) bool {
	if end < start {
		end = start
	}
	for _, ref := range refs {
		if ref.Start <= end && ref.End >= start {
			return true
		}
	}
	return false
}

func (audit reportAttackSurface) writeMarkdown(b *strings.Builder) {
	b.WriteString("\n## 攻击面清单与覆盖核对\n\n")
	fmt.Fprintf(b, "已有关联结论 %d；已读待核对 %d；未读 %d。\n\n",
		audit.GapSummary["covered"], audit.GapSummary["read_unconcluded"], audit.GapSummary["unread"])
	if !audit.Complete {
		fmt.Fprintf(b, "清单不完整：%s。\n\n", strings.Join(audit.IncompleteReasons, "、"))
	}
	for _, entry := range audit.Entrypoints {
		label := "未读"
		switch entry.CoverageStatus {
		case "covered":
			label = "已有关联结论"
		case "read_unconcluded":
			label = "已读待核对"
		}
		if entry.Role == tools.RoleAuxiliary.String() {
			label += "（辅助取证）"
		}
		fmt.Fprintf(b, "    %s %s %q %q — %q:%d-%d，%s\n", entry.ID, entry.Kind,
			strings.TrimSpace(entry.Method+" "+entry.Route), entry.HandlerSymbol, entry.Path, entry.Start, entry.End, label)
	}
	if len(audit.DynamicNotes) > 0 {
		b.WriteString("\n动态注册位置：\n\n")
		for _, note := range audit.DynamicNotes {
			fmt.Fprintf(b, "    %q:%d-%d — %s\n", note.Path, note.Start, note.End, note.Reason)
		}
	}
}
