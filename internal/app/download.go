package app

import (
	"context"
	"fmt"
)

// ReportDownload 返回一次运行的原始记录下载：format 为 json 时
// 导出 run 行与调用账本，md 时渲染五字段报告文本，sarif 时输出 SARIF 2.1.0。
// 文件名取运行编号前 8 位（十六进制，天然安全）。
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
	case "sarif":
		export, err := s.Store.ReviewExportJSON(ctx, runID)
		if err != nil {
			return nil, "", "", err
		}
		sarif, err := renderReportSARIF([]byte(export))
		if err != nil {
			return nil, "", "", err
		}
		return sarif, base + ".sarif", "application/sarif+json; charset=utf-8", nil
	default:
		return nil, "", "", fmt.Errorf("unknown download format %q", format)
	}
}
