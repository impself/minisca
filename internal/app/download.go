package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/impself/minisca/internal/store"
)

// ReportDownload 返回一次运行的原始记录下载：format 为 json 时
// 导出 run 行与调用账本，md 时渲染五字段报告文本。文件名取运行编号前
// 8 位（十六进制，天然安全）。
func (s *Service) ReportDownload(ctx context.Context, scanID, runID, format string) ([]byte, string, string, error) {
	// 归属校验先行：URL 会话与运行必须匹配（与报告查询同一口径）。
	if _, err := s.Store.RunReportForScan(ctx, scanID, runID); err != nil {
		return nil, "", "", err
	}
	base := "minisca-run-" + runID[:8]
	switch format {
	case "json":
		out, err := s.Store.ReviewExportJSON(ctx, runID)
		if err != nil {
			return nil, "", "", err
		}
		return []byte(out), base + ".json", "application/json; charset=utf-8", nil
	case "md":
		export, err := s.Store.ReviewExportJSON(ctx, runID)
		if err != nil {
			return nil, "", "", err
		}
		md, err := renderReportMarkdown([]byte(export))
		if err != nil {
			return nil, "", "", err
		}
		return md, base + ".md", "text/markdown; charset=utf-8", nil
	default:
		return nil, "", "", fmt.Errorf("unknown download format %q", format)
	}
}

// renderReportMarkdown 把运行导出渲染为 Markdown 报告：五字段（位置、
// 描述、PoC／验证状态、影响、链路）、排除、未决、覆盖与调用汇总。正文
// 保留模型输出原文，不做 HTML 渲染与二次改写。
func renderReportMarkdown(export []byte) ([]byte, error) {
	var doc struct {
		Run struct {
			ID              string                 `json:"id"`
			Status          string                 `json:"status"`
			Model           string                 `json:"model"`
			BusinessContext *store.BusinessContext `json:"business_context"`
			Report          struct {
				StopReason string `json:"stop_reason"`
				Candidates []struct {
					Title    string `json:"title"`
					Location struct {
						Path  string `json:"path"`
						Start int    `json:"start"`
						End   int    `json:"end"`
					} `json:"location"`
					Start        int               `json:"start"`
					End          int               `json:"end"`
					Description  string            `json:"description"`
					PoC          string            `json:"poc"`
					Verification string            `json:"verification"`
					Impact       string            `json:"impact"`
					Trace        string            `json:"trace"`
					RuleIDs      []string          `json:"rule_ids"`
					TraceSteps   []reportTraceStep `json:"trace_steps"`
					Refs         []struct {
						Path  string `json:"path"`
						Start int    `json:"start"`
						End   int    `json:"end"`
					} `json:"refs"`
					VerificationReview *struct {
						Status          string      `json:"status"`
						VerifierVerdict string      `json:"verifier_verdict"`
						Reason          string      `json:"reason"`
						VerifierRefs    []reportRef `json:"verifier_refs"`
					} `json:"verification_review"`
				} `json:"candidates"`
				Excluded []struct {
					Title      string            `json:"title"`
					Reason     string            `json:"reason"`
					RuleIDs    []string          `json:"rule_ids"`
					TraceSteps []reportTraceStep `json:"trace_steps"`
				} `json:"excluded"`
				OpenItems     []reportOpenItem     `json:"open_items"`
				AttackSurface *reportAttackSurface `json:"attack_surface"`
				Coverage      struct {
					Files     []CoverageFile `json:"files"`
					FilesRead []string       `json:"files_read"`
					Note      string         `json:"note"`
				} `json:"coverage"`
			} `json:"report"`
		} `json:"run"`
		ModelCalls []struct {
			Status           string `json:"status"`
			PromptTokens     *int   `json:"prompt_tokens"`
			CompletionTokens *int   `json:"completion_tokens"`
		} `json:"model_calls"`
	}
	if err := json.Unmarshal(export, &doc); err != nil {
		return nil, err
	}
	// 未完成运行的 report 为 null：不渲染"看起来完成"的空报告，按不可下载处理。
	if doc.Run.Report.StopReason == "" && len(doc.Run.Report.Candidates) == 0 {
		return nil, fmt.Errorf("%w: run %s", ErrEvidenceUnavailable, doc.Run.ID)
	}
	rep := doc.Run.Report
	var b strings.Builder
	fmt.Fprintf(&b, "# MiniSCA 审查报告\n\n")
	fmt.Fprintf(&b, "- 运行编号：`%s`\n- 状态：%s\n- 模型：%s\n- 停止原因：`%s`\n\n",
		doc.Run.ID, doc.Run.Status, doc.Run.Model, rep.StopReason)

	if business := doc.Run.BusinessContext; business != nil {
		b.WriteString("## 用户业务规则\n\n")
		for _, rule := range business.Rules {
			fmt.Fprintf(&b, "### %s\n\n", rule.ID)
			for line := range strings.SplitSeq(rule.Text, "\n") {
				fmt.Fprintf(&b, "    %s\n", line)
			}
			b.WriteByte('\n')
		}
	}

	fmt.Fprintf(&b, "## 候选（%d）\n\n", len(rep.Candidates))
	for i, cand := range rep.Candidates {
		fmt.Fprintf(&b, "### %d. %s\n\n", i+1, cand.Title)
		fmt.Fprintf(&b, "- 位置：`%s:%d-%d`\n", cand.Location.Path, cand.Location.Start, cand.Location.End)
		if cand.VerificationReview != nil {
			label := "未经独立复核"
			switch cand.VerificationReview.Status {
			case "confirmed_both":
				label = "双方独立确认"
			case "disputed":
				label = "存在分歧"
				if cand.VerificationReview.VerifierVerdict == "insufficient" {
					label = "复核证据不足"
				}
			}
			if cand.VerificationReview.Reason != "" {
				fmt.Fprintf(&b, "- 独立复核：%s（%s）\n", label, cand.VerificationReview.Reason)
			} else {
				fmt.Fprintf(&b, "- 独立复核：%s\n", label)
			}
			if doc.Run.BusinessContext != nil {
				for _, ref := range cand.VerificationReview.VerifierRefs {
					fmt.Fprintf(&b, "  - `%s:%d-%d`（证据编号：`%s`）\n", ref.Path, ref.Start, ref.End, ref.EvidenceID)
				}
			}
		}
		if cand.Description != "" {
			fmt.Fprintf(&b, "- 描述：%s\n", cand.Description)
		}
		if cand.PoC != "" {
			fmt.Fprintf(&b, "- PoC／验证：%s\n", cand.PoC)
		}
		fmt.Fprintf(&b, "- 验证状态：%s\n", cand.Verification)
		if cand.Impact != "" {
			fmt.Fprintf(&b, "- 影响范围：%s\n", cand.Impact)
		}
		if cand.Trace != "" && len(cand.TraceSteps) == 0 {
			fmt.Fprintf(&b, "- 链路 Trace：%s\n", cand.Trace)
		}
		writeBusinessEvidence(&b, cand.RuleIDs, cand.TraceSteps)
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "## 已排除（%d）\n\n", len(rep.Excluded))
	for i, item := range rep.Excluded {
		if doc.Run.BusinessContext == nil {
			fmt.Fprintf(&b, "- %s：%s\n", item.Title, item.Reason)
			continue
		}
		fmt.Fprintf(&b, "### %d. %s\n\n- 排除依据：%s\n", i+1, item.Title, item.Reason)
		writeBusinessEvidence(&b, item.RuleIDs, item.TraceSteps)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\n## 未决（%d）\n\n", len(rep.OpenItems))
	for _, item := range rep.OpenItems {
		fmt.Fprintf(&b, "- 【%s】%s", item.Kind, item.Detail)
		if item.EntrypointID != "" {
			fmt.Fprintf(&b, "（入口：%s）", item.EntrypointID)
		}
		if len(item.RuleIDs) > 0 {
			fmt.Fprintf(&b, "（适用业务规则：%s）", strings.Join(item.RuleIDs, "、"))
		}
		b.WriteByte('\n')
	}

	fmt.Fprintf(&b, "\n## 覆盖\n\n")
	if rep.Coverage.Note != "" {
		fmt.Fprintf(&b, "%s\n", rep.Coverage.Note)
	}
	if len(rep.Coverage.Files) > 0 {
		for _, f := range rep.Coverage.Files {
			fmt.Fprintf(&b, "- `%s`（%s）：%s\n", f.Path, f.Role, f.CoverageLine())
		}
	} else if len(rep.Coverage.FilesRead) > 0 {
		// 旧格式报告只有已读文件概要。
		fmt.Fprintf(&b, "已读文件：%s\n", strings.Join(rep.Coverage.FilesRead, "、"))
	}
	if rep.AttackSurface != nil {
		rep.AttackSurface.writeMarkdown(&b)
	}

	var calls, prompt, completion, unknown int
	for _, call := range doc.ModelCalls {
		calls++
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
	fmt.Fprintf(&b, "\n## 模型调用（本运行）\n\n共 %d 次；已知用量 prompt %d / completion %d；未知用量 %d 条。\n",
		calls, prompt, completion, unknown)
	return []byte(b.String()), nil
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
