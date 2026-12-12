package app

import (
	jsonv1 "encoding/json"
	"fmt"
	"strings"

	"github.com/impself/minisca/internal/store"
)

// renderReportMarkdown 把运行导出渲染为 Markdown 报告：五字段（漏洞位置、
// 漏洞描述、PoC／验证状态、影响范围、漏洞链路 Trace）、排除、未决、覆盖与
// 调用汇总。正文保留模型输出原文，不做 HTML 渲染与二次改写。
func renderReportMarkdown(export []byte) ([]byte, error) {
	var doc reportExportDoc
	if err := jsonv1.Unmarshal(export, &doc); err != nil {
		return nil, err
	}
	// 未完成运行的 report 为 null：不渲染"看起来完成"的空报告，按不可下载处理。
	if doc.Run.Report.StopReason == "" && len(doc.Run.Report.Candidates) == 0 {
		return nil, fmt.Errorf("%w: run %s", ErrEvidenceUnavailable, doc.Run.ID)
	}
	var b strings.Builder
	writeReportHeader(&b, &doc.Run)
	writeIncrementalDecisions(&b, &doc.Run.Report)
	writeCandidates(&b, &doc.Run)
	writeExcludedAndOpenItems(&b, &doc.Run)
	writeCoverageAndModelCalls(&b, &doc.Run.Report, doc.ModelCalls)
	return []byte(b.String()), nil
}

// reportExportDoc 是 ReviewExportJSON 的输出结构，只声明渲染要读取的字段。
type reportExportDoc struct {
	Run         reportExportRun          `json:"run"`
	ModelCalls  []reportModelCall        `json:"model_calls"`
	Annotations []reportExportAnnotation `json:"annotations"`
}

type reportExportAnnotation struct {
	Kind      string `json:"kind"`
	ItemIndex int    `json:"item_index"`
	Verdict   string `json:"verdict"`
	Note      string `json:"note"`
}

type reportExportRun struct {
	ID              string                 `json:"id"`
	Status          string                 `json:"status"`
	Model           string                 `json:"model"`
	BusinessContext *store.BusinessContext `json:"business_context"`
	Report          reportExport           `json:"report"`
}

type reportExport struct {
	StopReason      string                  `json:"stop_reason"`
	BusinessProfile *reportBusinessProfile  `json:"business_profile"`
	AttackChains    []reportAttackChain     `json:"attack_chains"`
	Candidates      []reportExportCandidate `json:"candidates"`
	Excluded        []reportExportExcluded  `json:"excluded"`
	OpenItems       []reportOpenItem        `json:"open_items"`
	AttackSurface   *reportAttackSurface    `json:"attack_surface"`
	Coverage        reportExportCoverage    `json:"coverage"`
	ScopeExpansions []gitHubScopeExpansion  `json:"scope_expansions"`
	PriorFindings   []gitHubFindingReview   `json:"prior_findings_review"`
}

func writeIncrementalDecisions(b *strings.Builder, report *reportExport) {
	if len(report.ScopeExpansions) > 0 {
		b.WriteString("## 扩大审查范围\n\n")
		for _, expansion := range report.ScopeExpansions {
			fmt.Fprintf(b, "- `%s`：%s\n", strings.Join(expansion.Paths, "`、`"), expansion.Reason)
			for _, ref := range expansion.Refs {
				fmt.Fprintf(b, "  - `%s:%d-%d`（证据编号：`%s`）\n", ref.Path, ref.Start, ref.End, ref.EvidenceID)
			}
		}
		b.WriteByte('\n')
	}
	if len(report.PriorFindings) > 0 {
		b.WriteString("## 旧漏洞复核\n\n")
		for _, finding := range report.PriorFindings {
			fmt.Fprintf(b, "- %s · %s：%s\n", priorFindingStatusLabel(finding.Status), finding.Title, finding.Reason)
			if finding.LastResult != "" && (finding.Status == "not_rechecked" || finding.Status == "needs_review") {
				fmt.Fprintf(b, "  - 上次明确结论：%s\n", priorFindingStatusLabel(finding.LastResult))
			}
			for _, ref := range finding.Refs {
				fmt.Fprintf(b, "  - `%s:%d-%d`（证据编号：`%s`）\n", ref.Path, ref.Start, ref.End, ref.EvidenceID)
			}
		}
		b.WriteByte('\n')
	}
}

func priorFindingStatusLabel(status string) string {
	switch status {
	case "fixed":
		return "已修复"
	case "still_present":
		return "仍存在"
	case "not_rechecked":
		return "本轮未复核"
	default:
		return "待人工核对"
	}
}

type reportAttackChain struct {
	Title            string   `json:"title"`
	Severity         string   `json:"severity"`
	CandidateIndices []int    `json:"candidate_indices"`
	Steps            []string `json:"steps"`
	BusinessImpact   string   `json:"business_impact"`
}

type reportBusinessProfile struct {
	Summary             string                        `json:"summary"`
	Domain              string                        `json:"domain"`
	Roles               []reportBusinessRole          `json:"roles"`
	CoreFlows           []reportBusinessFlow          `json:"core_flows"`
	TrustBoundaries     []reportBusinessTrustBoundary `json:"trust_boundaries"`
	SecurityAssumptions []reportBusinessAssumption    `json:"security_assumptions"`
	AuditPriorities     []string                      `json:"audit_priorities"`
}

type reportBusinessRole struct {
	Name        string      `json:"name"`
	Permissions string      `json:"permissions"`
	Basis       string      `json:"basis"`
	Refs        []reportRef `json:"refs"`
}

type reportBusinessFlow struct {
	Name        string      `json:"name"`
	Assets      string      `json:"assets"`
	Entrypoints []string    `json:"entrypoints"`
	Basis       string      `json:"basis"`
	Refs        []reportRef `json:"refs"`
}

type reportBusinessTrustBoundary struct {
	Boundary string `json:"boundary"`
	Detail   string `json:"detail"`
	Basis    string `json:"basis"`
}

type reportBusinessAssumption struct {
	Kind   string      `json:"kind"`
	Detail string      `json:"detail"`
	Refs   []reportRef `json:"refs"`
}

type reportExportCandidate struct {
	Title              string              `json:"title"`
	CWE                string              `json:"cwe"`
	Confidence         string              `json:"confidence"`
	Severity           string              `json:"severity"`
	Location           reportRef           `json:"location"`
	Refs               []reportRef         `json:"refs"`
	Description        string              `json:"description"`
	PoC                string              `json:"poc"`
	Verification       string              `json:"verification"`
	Impact             string              `json:"impact"`
	Trace              string              `json:"trace"`
	RuleIDs            []string            `json:"rule_ids"`
	TraceSteps         []reportTraceStep   `json:"trace_steps"`
	MergedFrom         []string            `json:"merged_from"`
	VerificationReview *reportExportReview `json:"verification_review"`
}

type reportExportReview struct {
	Status          string      `json:"status"`
	WorkerVerdict   string      `json:"worker_verdict"`
	VerifierVerdict string      `json:"verifier_verdict"`
	WorkID          string      `json:"work_id"`
	Reason          string      `json:"reason"`
	VerifierRefs    []reportRef `json:"verifier_refs"`
	ArbiterVerdict  string      `json:"arbiter_verdict"`
	ArbiterReason   string      `json:"arbiter_reason"`
	ArbiterWorkID   string      `json:"arbiter_work_id"`
	ArbiterRefs     []reportRef `json:"arbiter_refs"`
}

type reportExportExcluded struct {
	Title      string            `json:"title"`
	Reason     string            `json:"reason"`
	RuleIDs    []string          `json:"rule_ids"`
	TraceSteps []reportTraceStep `json:"trace_steps"`
}

type reportExportCoverage struct {
	Files     []CoverageFile `json:"files"`
	FilesRead []string       `json:"files_read"`
	Note      string         `json:"note"`
}

type reportModelCall struct {
	PromptTokens     *int `json:"prompt_tokens"`
	CompletionTokens *int `json:"completion_tokens"`
}

func writeReportHeader(b *strings.Builder, run *reportExportRun) {
	fmt.Fprintf(b, "# MiniSCA 审查报告\n\n")
	fmt.Fprintf(b, "- 运行编号：`%s`\n- 状态：%s\n- 模型：%s\n- 停止原因：`%s`\n\n",
		run.ID, run.Status, run.Model, run.Report.StopReason)
	if business := run.BusinessContext; business != nil {
		b.WriteString("## 用户业务规则\n\n")
		for _, rule := range business.Rules {
			fmt.Fprintf(b, "### %s\n\n", rule.ID)
			for line := range strings.SplitSeq(rule.Text, "\n") {
				fmt.Fprintf(b, "    %s\n", line)
			}
			b.WriteByte('\n')
		}
	}
	if prof := run.Report.BusinessProfile; prof != nil && strings.TrimSpace(prof.Summary) != "" {
		writeBusinessProfileMarkdown(b, prof)
	}
	if len(run.Report.AttackChains) > 0 {
		writeAttackChainsMarkdown(b, run.Report.AttackChains)
	}
}

func writeAttackChainsMarkdown(b *strings.Builder, chains []reportAttackChain) {
	b.WriteString("## 组合攻击链\n\n")
	for i, ch := range chains {
		refs := make([]string, 0, len(ch.CandidateIndices))
		for _, idx := range ch.CandidateIndices {
			refs = append(refs, fmt.Sprintf("#%d", idx+1))
		}
		fmt.Fprintf(b, "### %d. [%s] %s", i+1, strings.ToUpper(ch.Severity), ch.Title)
		if len(refs) > 0 {
			fmt.Fprintf(b, "（关联问题：%s）", strings.Join(refs, " → "))
		}
		b.WriteString("\n\n")
		for sIdx, step := range ch.Steps {
			fmt.Fprintf(b, "%d. %s\n", sIdx+1, step)
		}
		if strings.TrimSpace(ch.BusinessImpact) != "" {
			fmt.Fprintf(b, "\n- 综合业务影响：%s\n", ch.BusinessImpact)
		}
		b.WriteByte('\n')
	}
}

func writeBusinessProfileMarkdown(b *strings.Builder, prof *reportBusinessProfile) {
	b.WriteString("## 业务背景画像\n\n")
	if prof.Domain != "" {
		fmt.Fprintf(b, "- 业务域与技术栈：%s\n", prof.Domain)
	}
	fmt.Fprintf(b, "- 概述：%s\n\n", prof.Summary)
	if len(prof.Roles) > 0 {
		b.WriteString("### 角色与权限\n\n")
		for _, r := range prof.Roles {
			fmt.Fprintf(b, "- **%s**（%s）：%s\n", r.Name, basisLabel(r.Basis), r.Permissions)
		}
		b.WriteString("\n")
	}
	if len(prof.CoreFlows) > 0 {
		b.WriteString("### 核心业务流程与资产\n\n")
		for _, f := range prof.CoreFlows {
			fmt.Fprintf(b, "- **%s**（%s）：资产=%s", f.Name, basisLabel(f.Basis), f.Assets)
			if len(f.Entrypoints) > 0 {
				fmt.Fprintf(b, "；入口=%s", strings.Join(f.Entrypoints, ", "))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(prof.TrustBoundaries) > 0 {
		b.WriteString("### 信任边界\n\n")
		for _, t := range prof.TrustBoundaries {
			fmt.Fprintf(b, "- **%s**（%s）：%s\n", t.Boundary, basisLabel(t.Basis), t.Detail)
		}
		b.WriteString("\n")
	}
	if len(prof.SecurityAssumptions) > 0 {
		b.WriteString("### 安全假设与未知项\n\n")
		for _, a := range prof.SecurityAssumptions {
			fmt.Fprintf(b, "- [%s] %s\n", basisLabel(a.Kind), a.Detail)
		}
		b.WriteString("\n")
	}
	if len(prof.AuditPriorities) > 0 {
		b.WriteString("### 结合业务的优先审计方向\n\n")
		for _, p := range prof.AuditPriorities {
			fmt.Fprintf(b, "- %s\n", p)
		}
		b.WriteString("\n")
	}
}

func basisLabel(raw string) string {
	switch raw {
	case "source":
		return "源码依据"
	case "unknown":
		return "未知"
	default:
		return "推断"
	}
}

func writeCandidates(b *strings.Builder, run *reportExportRun) {
	candidates := run.Report.Candidates
	fmt.Fprintf(b, "## 问题（%d）\n\n", len(candidates))
	for i, cand := range candidates {
		fmt.Fprintf(b, "### %d. %s\n\n", i+1, cand.Title)
		fmt.Fprintf(b, "- 漏洞位置：`%s:%d-%d`\n", cand.Location.Path, cand.Location.Start, cand.Location.End)
		if review := cand.VerificationReview; review != nil {
			if review.Reason != "" {
				fmt.Fprintf(b, "- 复核：%s（%s）\n", reviewLabel(review), review.Reason)
			} else {
				fmt.Fprintf(b, "- 复核：%s\n", reviewLabel(review))
			}
			if run.BusinessContext != nil {
				for _, ref := range review.VerifierRefs {
					fmt.Fprintf(b, "  - `%s:%d-%d`（证据编号：`%s`）\n", ref.Path, ref.Start, ref.End, ref.EvidenceID)
				}
			}
		}
		if cand.Description != "" {
			fmt.Fprintf(b, "- 漏洞描述：%s\n", cand.Description)
		}
		if cand.PoC != "" {
			fmt.Fprintf(b, "- PoC／验证：%s\n", cand.PoC)
		}
		fmt.Fprintf(b, "- 验证状态：%s\n", cand.Verification)
		if cand.Impact != "" {
			fmt.Fprintf(b, "- 影响范围：%s\n", cand.Impact)
		}
		if cand.Trace != "" && len(cand.TraceSteps) == 0 {
			fmt.Fprintf(b, "- 漏洞链路 Trace：%s\n", cand.Trace)
		}
		writeBusinessEvidence(b, cand.RuleIDs, cand.TraceSteps)
		b.WriteString("\n")
	}
}

// reviewLabel 把复核状态转成报告用词。
func reviewLabel(review *reportExportReview) string {
	switch review.Status {
	case "confirmed_both":
		return "双方独立确认"
	case "arbitrated_confirmed":
		return "争议仲裁确认"
	case "disputed":
		if review.VerifierVerdict == "insufficient" {
			return "复核证据不足"
		}
		return "存在分歧"
	}
	return "未经复核"
}

func writeExcludedAndOpenItems(b *strings.Builder, run *reportExportRun) {
	excluded := run.Report.Excluded
	fmt.Fprintf(b, "## 已排除（%d）\n\n", len(excluded))
	for i, item := range excluded {
		if run.BusinessContext == nil {
			fmt.Fprintf(b, "- %s：%s\n", item.Title, item.Reason)
			continue
		}
		fmt.Fprintf(b, "### %d. %s\n\n- 排除依据：%s\n", i+1, item.Title, item.Reason)
		writeBusinessEvidence(b, item.RuleIDs, item.TraceSteps)
		b.WriteByte('\n')
	}
	openItems := run.Report.OpenItems
	fmt.Fprintf(b, "\n## 未决（%d）\n\n", len(openItems))
	for _, item := range openItems {
		fmt.Fprintf(b, "- 【%s】%s", item.Kind, item.Detail)
		if item.EntrypointID != "" {
			fmt.Fprintf(b, "（入口：%s）", item.EntrypointID)
		}
		if len(item.RuleIDs) > 0 {
			fmt.Fprintf(b, "（适用业务规则：%s）", strings.Join(item.RuleIDs, "、"))
		}
		b.WriteByte('\n')
	}
}

func writeCoverageAndModelCalls(b *strings.Builder, rep *reportExport, calls []reportModelCall) {
	fmt.Fprintf(b, "\n## 覆盖\n\n")
	if rep.Coverage.Note != "" {
		fmt.Fprintf(b, "%s\n", rep.Coverage.Note)
	}
	if len(rep.Coverage.Files) > 0 {
		for _, f := range rep.Coverage.Files {
			fmt.Fprintf(b, "- `%s`（%s）：%s\n", f.Path, f.Role, f.CoverageLine())
		}
	} else if len(rep.Coverage.FilesRead) > 0 {
		// 旧格式报告只有已读文件概要。
		fmt.Fprintf(b, "已读文件：%s\n", strings.Join(rep.Coverage.FilesRead, "、"))
	}
	if rep.AttackSurface != nil {
		rep.AttackSurface.writeMarkdown(b)
	}

	var total, prompt, completion, unknown int
	for _, call := range calls {
		total++
		if call.PromptTokens == nil || call.CompletionTokens == nil {
			unknown++
		}
		if call.PromptTokens != nil {
			prompt += *call.PromptTokens
		}
		if call.CompletionTokens != nil {
			completion += *call.CompletionTokens
		}
	}
	fmt.Fprintf(b, "\n## 模型调用（本运行）\n\n共 %d 次；已知用量 prompt %d / completion %d；未知用量 %d 条。\n",
		total, prompt, completion, unknown)
}

func writeBusinessEvidence(b *strings.Builder, ruleIDs []string, steps []reportTraceStep) {
	if len(ruleIDs) > 0 {
		fmt.Fprintf(b, "- 适用业务规则：%s\n", strings.Join(ruleIDs, "、"))
	}
	if len(steps) > 0 {
		b.WriteString("- 源码步骤：\n")
		for i, step := range steps {
			fmt.Fprintf(b, "  %d. %s · `%s:%d-%d`（证据编号：`%s`）\n",
				i+1, step.Description, step.Path, step.Start, step.End, step.EvidenceID)
		}
	}
}

// CoverageFile 是逐文件覆盖状态：已读区间、行数与未读原因。
type CoverageFile struct {
	Path       string   `json:"path"`
	Role       string   `json:"role"`
	Ranges     [][2]int `json:"ranges"`
	ReadLines  int      `json:"read_lines"`
	TotalLines int      `json:"total_lines"`
	Partial    bool     `json:"partial"`
	UnreadNote string   `json:"unread_reason"`
}

// CoverageLine 渲染单行覆盖说明：未读给原因，已读给区间与行数。
func (f CoverageFile) CoverageLine() string {
	if f.UnreadNote != "" {
		return f.UnreadNote
	}
	parts := make([]string, 0, len(f.Ranges))
	for _, r := range f.Ranges {
		parts = append(parts, fmt.Sprintf("%d-%d", r[0], r[1]))
	}
	line := "已读 " + strings.Join(parts, "、")
	if f.TotalLines > 0 {
		line += fmt.Sprintf("（%d/%d 行", f.ReadLines, f.TotalLines)
		if f.Partial {
			line += "，部分读取"
		}
		line += "）"
	}
	return line
}
