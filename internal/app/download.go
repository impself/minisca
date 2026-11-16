package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ReportDownload 返回一次运行的原始记录下载（S30）：format 为 json 时
// 导出 run 行与调用账本，md 时渲染五字段报告文本。文件名取运行编号前
// 8 位（十六进制，天然安全）。
func (s *Service) ReportDownload(ctx context.Context, scanID, runID, format string) ([]byte, string, string, error) {
	// 归属校验先行：URL 会话与运行必须匹配（M03，与报告查询同一口径）。
	row, err := s.Store.RunReportForScan(ctx, scanID, runID)
	if err != nil || row == "" {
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
			ID     string `json:"id"`
			Status string `json:"status"`
			Model  string `json:"model"`
			Report struct {
				StopReason string `json:"stop_reason"`
				Candidates []struct {
					Title    string `json:"title"`
					Location struct {
						Path  string `json:"path"`
						Start int    `json:"start"`
						End   int    `json:"end"`
					} `json:"location"`
					Start        int    `json:"start"`
					End          int    `json:"end"`
					Description  string `json:"description"`
					PoC          string `json:"poc"`
					Verification string `json:"verification"`
					Impact       string `json:"impact"`
					Trace        string `json:"trace"`
					Refs         []struct {
						Path  string `json:"path"`
						Start int    `json:"start"`
						End   int    `json:"end"`
					} `json:"refs"`
				} `json:"candidates"`
				Excluded []struct {
					Title  string `json:"title"`
					Reason string `json:"reason"`
				} `json:"excluded"`
				OpenItems []struct {
					Kind   string `json:"kind"`
					Detail string `json:"detail"`
				} `json:"open_items"`
				Coverage struct {
					FilesRead []string `json:"files_read"`
					Note      string   `json:"note"`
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

	fmt.Fprintf(&b, "## 候选（%d）\n\n", len(rep.Candidates))
	for i, cand := range rep.Candidates {
		fmt.Fprintf(&b, "### %d. %s\n\n", i+1, cand.Title)
		fmt.Fprintf(&b, "- 位置：`%s:%d-%d`\n", cand.Location.Path, cand.Location.Start, cand.Location.End)
		if cand.Description != "" {
			fmt.Fprintf(&b, "- 描述：%s\n", cand.Description)
		}
		if cand.PoC != "" {
			fmt.Fprintf(&b, "- PoC／验证：%s\n", cand.PoC)
		}
		fmt.Fprintf(&b, "- 验证状态：%s\n", nonEmpty(cand.Verification, "未运行验证"))
		if cand.Impact != "" {
			fmt.Fprintf(&b, "- 影响范围：%s\n", cand.Impact)
		}
		if cand.Trace != "" {
			fmt.Fprintf(&b, "- 链路 Trace：%s\n", cand.Trace)
		}
		b.WriteString("\n")
	}

	fmt.Fprintf(&b, "## 已排除（%d）\n\n", len(rep.Excluded))
	for _, item := range rep.Excluded {
		fmt.Fprintf(&b, "- %s：%s\n", item.Title, item.Reason)
	}
	fmt.Fprintf(&b, "\n## 未决（%d）\n\n", len(rep.OpenItems))
	for _, item := range rep.OpenItems {
		fmt.Fprintf(&b, "- 【%s】%s\n", item.Kind, item.Detail)
	}

	fmt.Fprintf(&b, "\n## 覆盖\n\n")
	if rep.Coverage.Note != "" {
		fmt.Fprintf(&b, "%s\n", rep.Coverage.Note)
	}
	if len(rep.Coverage.FilesRead) > 0 {
		fmt.Fprintf(&b, "已读文件：%s\n", strings.Join(rep.Coverage.FilesRead, "、"))
	}

	var calls, prompt, completion int
	for _, call := range doc.ModelCalls {
		calls++
		if call.PromptTokens != nil {
			prompt += *call.PromptTokens
		}
		if call.CompletionTokens != nil {
			completion += *call.CompletionTokens
		}
	}
	fmt.Fprintf(&b, "\n## 模型调用（本会话累计）\n\n共 %d 次；token 用量 prompt %d / completion %d。\n",
		calls, prompt, completion)
	return []byte(b.String()), nil
}

func nonEmpty(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
