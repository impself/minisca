package app

import (
	"strings"
	"testing"
)

func TestRenderReportMarkdownIncludesVerificationReview(t *testing.T) {
	payload := []byte(`{
		"run": {
			"id": "01a10000-0000-0000-0000-000000000001",
			"status": "completed",
			"model": "test-model",
			"report": {
				"format_version": "2",
				"stop_reason": "model_concluded",
				"candidates": [
					{
						"title": "命令注入",
						"location": {"path": "cli.py", "start": 10, "end": 12},
						"description": "shell=True",
						"verification": "未运行验证",
						"impact": "命令执行",
						"verification_review": {
							"status": "confirmed_both",
							"verifier_verdict": "support",
							"reason": "独立核对确认为非受信入参拼接"
						}
					},
					{
						"title": "疑似硬编码",
						"location": {"path": "token.ts", "start": 5, "end": 5},
						"description": "默认密钥",
						"verification": "未运行验证",
						"impact": "伪造令牌",
						"verification_review": {
							"status": "disputed",
							"verifier_verdict": "exclude",
							"reason": "生产配置由环境注入且仅测试回退"
						}
					}
				],
				"excluded": [],
				"open_items": [],
				"coverage": {"files_read": ["cli.py", "token.ts"], "note": "done"}
			}
		},
		"model_calls": []
	}`)

	md, err := renderReportMarkdown(payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(md)
	for _, want := range []string{
		"- 独立复核：双方独立确认（独立核对确认为非受信入参拼接）",
		"- 独立复核：存在分歧（生产配置由环境注入且仅测试回退）",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("Markdown 缺少 %q:\n%s", want, text)
		}
	}
}

func TestRenderReportMarkdownDistinguishesInsufficientEvidence(t *testing.T) {
	md, err := renderReportMarkdown([]byte(`{"run":{"report":{"stop_reason":"model_concluded","candidates":[{
		"title":"归档显示","verification_review":{"status":"disputed","verifier_verdict":"insufficient","reason":"缺少关联文件"}
	}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "- 独立复核：复核证据不足（缺少关联文件）") {
		t.Fatalf("Markdown 应显示证据不足：%s", md)
	}
}
