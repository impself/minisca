package app

import (
	"fmt"
	"strings"
	"testing"
)

func TestPriorFindingsBlock(t *testing.T) {
	report := []byte(`{
		"candidates": [
			{"title": "命令注入", "location": {"path": "cli.py", "start": 1, "end": 2},
			 "verification_review": {"status": "confirmed_both"}},
			{"title": "越权访问", "location": {"path": "api/user.py", "start": 30, "end": 44},
			 "verification_review": {"status": "disputed"}},
			{"title": "信息泄露", "location": {"path": "api/log.py", "start": 9, "end": 12}}
		],
		"open_items": [
			{"kind": "open", "detail": "上传目录是否限制文件类型待确认"},
			{"kind": "investigation_stopped", "detail": "第 3 轮模型请求未执行"}
		]
	}`)
	block, err := priorFindingsBlock(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(block, priorFindingsMark) {
		t.Fatalf("线索应以固定标记开头: %q", block)
	}
	for _, want := range []string{
		"已发现候选（共 3 项）：",
		"1. 「命令注入」 cli.py:1-2 ｜ 独立复核确认",
		"2. 「越权访问」 api/user.py:30-44 ｜ 复核有分歧",
		"3. 「信息泄露」 api/log.py:9-12 ｜ 未完成独立复核",
		"待核查事项（共 1 项）：",
		"1. 上传目录是否限制文件类型待确认",
		"须重新读取对应源码后才能写入本轮报告",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("线索缺少 %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "第 3 轮模型请求未执行") {
		t.Fatalf("运行中止说明不是待核查事项:\n%s", block)
	}

	// 没有可带入的内容时不产生线索段。
	for _, tc := range []struct {
		name   string
		report string
	}{
		{"空报告", `{}`},
		{"只有中止说明", `{"candidates":[],"open_items":[{"kind":"investigation_stopped","detail":"x"}]}`},
	} {
		got, err := priorFindingsBlock([]byte(tc.report))
		if err != nil || got != "" {
			t.Fatalf("%s不应产生线索: %q err=%v", tc.name, got, err)
		}
	}
}

func TestPriorFindingsBlockLimits(t *testing.T) {
	candidates := make([]string, 0, priorCandidatesLimit+1)
	for i := 0; i <= priorCandidatesLimit; i++ {
		candidates = append(candidates, fmt.Sprintf(
			`{"title":"%s","location":{"path":"f%d.go","start":1,"end":2}}`,
			strings.Repeat("长", priorTitleRunes+20), i))
	}
	block, err := priorFindingsBlock([]byte(fmt.Sprintf(
		`{"candidates":[%s],"open_items":[]}`, strings.Join(candidates, ","))))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(block, fmt.Sprintf("共 %d 项，列出前 %d 项", priorCandidatesLimit+1, priorCandidatesLimit)) {
		t.Fatalf("超出上限时应说明只列出前若干项:\n%s", block)
	}
	if !strings.Contains(block, strings.Repeat("长", priorTitleRunes)+"…") || strings.Contains(block, strings.Repeat("长", priorTitleRunes+1)) {
		t.Fatalf("标题应按字符数截断:\n%s", block)
	}
	if strings.Contains(block, fmt.Sprintf("%d. ", priorCandidatesLimit+1)) {
		t.Fatalf("超出上限的候选不应列出:\n%s", block)
	}
}

func TestFollowUpDigestDistinguishesCarry(t *testing.T) {
	plain := followUpDigest(FollowUpInput{Focus: "复核"}, "digest")
	if carry := followUpDigest(FollowUpInput{Focus: "复核", CarryContext: true}, "digest"); carry == plain {
		t.Fatal("是否带入上一轮线索属于提交内容，摘要应不同")
	}
	if repeat := followUpDigest(FollowUpInput{Focus: "复核"}, "digest"); repeat != plain {
		t.Fatal("相同提交内容的摘要应稳定")
	}
}
