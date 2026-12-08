package app

import (
	jsonv1 "encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestRenderReportSARIFZeroCandidates(t *testing.T) {
	export := []byte(`{
		"run": {
			"id": "11111111-2222-3333-4444-555555555555",
			"status": "completed",
			"model": "gpt-test",
			"report": {
				"stop_reason": "model_concluded",
				"candidates": [],
				"excluded": [],
				"open_items": [],
				"coverage": {"files_read": ["main.go"]}
			}
		},
		"model_calls": [],
		"annotations": []
	}`)

	raw, err := renderReportSARIF(export)
	if err != nil {
		t.Fatalf("renderReportSARIF: %v", err)
	}
	// 验证 results 与 rules 序列化为 [] 而非 null。
	if !strings.Contains(string(raw), `"results": []`) || !strings.Contains(string(raw), `"rules": []`) {
		t.Fatalf("期望 rules 与 results 为空数组:\n%s", raw)
	}

	var doc sarifLog
	if err := jsonv1.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal sarif: %v", err)
	}
	if doc.Schema != sarifSchemaURI || doc.Version != "2.1.0" {
		t.Fatalf("SARIF 头字段不符: schema=%q version=%q", doc.Schema, doc.Version)
	}
	if len(doc.Runs) != 1 || doc.Runs[0].Tool.Driver.Name != "MiniSCA" {
		t.Fatalf("runs/driver 不符: %+v", doc.Runs)
	}
	if len(doc.Runs[0].Results) != 0 || len(doc.Runs[0].Tool.Driver.Rules) != 0 {
		t.Fatalf("0 候选应无 rules/results: %+v", doc.Runs[0])
	}
}

func TestRenderReportSARIFIncompleteRunUnavailable(t *testing.T) {
	export := []byte(`{"run":{"id":"run-pending","status":"running","report":null},"model_calls":[],"annotations":[]}`)
	if _, err := renderReportSARIF(export); !errors.Is(err, ErrEvidenceUnavailable) {
		t.Fatalf("未完成运行应返回 ErrEvidenceUnavailable，实际: %v", err)
	}
}

func TestRenderReportSARIFMultiCandidatesCodeFlowsAndChains(t *testing.T) {
	export := []byte(`{
		"run": {
			"id": "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee",
			"status": "completed",
			"model": "deepseek-v3",
			"report": {
				"stop_reason": "model_concluded",
				"attack_chains": [
					{
						"title": "越权读取配置并拼接 SQL 提权",
						"severity": "critical",
						"candidate_indices": [0, 1, 99, -1],
						"steps": ["利用 CWE-89 注入获取 token", "复用 token 触发二次注入"],
						"business_impact": "接管管理员账户"
					}
				],
				"candidates": [
					{
						"title": "登录接口 SQL 注入",
						"cwe": "cwe-89",
						"confidence": "high",
						"location": {"path": "./src\\auth\\login.go", "start": 42, "end": 48, "evidence_id": "ev-1"},
						"refs": [
							{"path": "src/auth/login.go", "start": 42, "end": 48, "evidence_id": "ev-1"},
							{"path": "src/db/query.go", "start": 10, "end": 18, "evidence_id": "ev-2"}
						],
						"description": "用户输入直接拼接进 SQL 语句",
						"poc": "POST /login user=admin'--",
						"verification": "未运行验证",
						"impact": "绕过登录认证",
						"merged_from": ["W1-C1", "W2-C3"],
						"trace_steps": [
							{"path": "src/http/handler.go", "start": 15, "end": 20, "evidence_id": "ev-t1", "description": "接收未校验参数 username"},
							{"path": "src/auth/login.go", "start": 42, "end": 48, "evidence_id": "ev-1", "description": "fmt.Sprintf 拼接查询"}
						],
						"verification_review": {
							"status": "arbitrated_confirmed",
							"worker_verdict": "candidate",
							"verifier_verdict": "exclude",
							"work_id": "VB-1",
							"reason": "复核怀疑存在白名单",
							"verifier_refs": [
								{"path": "src/auth/sanitize.go", "start": 5, "end": 9, "evidence_id": "ev-v1"}
							],
							"arbiter_verdict": "uphold",
							"arbiter_reason": "白名单分支在登录路径未触发",
							"arbiter_work_id": "finalize/A-1",
							"arbiter_refs": [
								{"path": "src/auth/login.go", "start": 30, "end": 35, "evidence_id": "ev-a1"}
							]
						}
					},
					{
						"title": "搜索接口 SQL 注入",
						"cwe": "CWE-89",
						"confidence": "medium",
						"location": {"path": "src/search/query.go", "start": 88, "end": 80},
						"description": "疑似拼接排序字段",
						"verification": "未运行验证",
						"verification_review": {
							"status": "disputed",
							"verifier_verdict": "insufficient",
							"reason": "缺少表结构定义"
						}
					},
					{
						"title": "订单状态绕过业务规则",
						"rule_ids": ["R1"],
						"location": {"path": "/orders/pay.go", "start": 12, "end": 20},
						"description": "未校验订单是否已支付"
					}
				],
				"excluded": [],
				"open_items": [],
				"coverage": {"files_read": ["src/auth/login.go"]}
			}
		},
		"model_calls": [],
		"annotations": [
			{"kind": "candidate", "item_index": 0, "verdict": "confirmed", "note": "人工复现确认"},
			{"kind": "candidate", "item_index": 1, "verdict": "false_positive", "note": "ORM 已白名单校验"}
		]
	}`)

	raw, err := renderReportSARIF(export)
	if err != nil {
		t.Fatalf("renderReportSARIF: %v", err)
	}
	var doc sarifLog
	if err := jsonv1.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal sarif: %v", err)
	}
	run := doc.Runs[0]

	// CWE-89 出现两次，规则表应去重为 2 条（CWE-89 + MINISCA-RULE-R1）。
	if len(run.Tool.Driver.Rules) != 2 {
		t.Fatalf("期望 2 条去重规则，实际 %d: %+v", len(run.Tool.Driver.Rules), run.Tool.Driver.Rules)
	}
	if run.Tool.Driver.Rules[0].ID != "CWE-89" || run.Tool.Driver.Rules[1].ID != "MINISCA-RULE-R1" {
		t.Fatalf("规则 ID 顺序或规范化不符: %+v", run.Tool.Driver.Rules)
	}

	if len(run.Results) != 3 {
		t.Fatalf("期望 3 条结果，实际 %d", len(run.Results))
	}

	r0 := run.Results[0]
	if r0.RuleID != "CWE-89" || r0.Level != "error" {
		t.Fatalf("候选 0 ruleId/level 不符: %s / %s", r0.RuleID, r0.Level)
	}
	if len(r0.Locations) != 1 || r0.Locations[0].PhysicalLocation.ArtifactLocation.URI != "src/auth/login.go" {
		t.Fatalf("候选 0 路径规范化失败: %+v", r0.Locations)
	}
	// relatedLocations 应跳过与主位置相同的 ev-1，保留 ev-2 + verifier_refs(ev-v1) + arbiter_refs(ev-a1) 共 3 条。
	if len(r0.RelatedLocations) != 3 {
		t.Fatalf("候选 0 期望 3 条 relatedLocations，实际 %d: %+v", len(r0.RelatedLocations), r0.RelatedLocations)
	}
	if r0.RelatedLocations[0].ID != 1 || r0.RelatedLocations[2].ID != 3 {
		t.Fatalf("relatedLocations 编号应连续递增: %+v", r0.RelatedLocations)
	}
	// 跨文件 trace_steps -> codeFlows。
	if len(r0.CodeFlows) != 1 || len(r0.CodeFlows[0].ThreadFlows) != 1 || len(r0.CodeFlows[0].ThreadFlows[0].Locations) != 2 {
		t.Fatalf("候选 0 codeFlows 不符: %+v", r0.CodeFlows)
	}
	cfLocs := r0.CodeFlows[0].ThreadFlows[0].Locations
	if cfLocs[0].Location.PhysicalLocation.ArtifactLocation.URI != "src/http/handler.go" ||
		cfLocs[1].Location.PhysicalLocation.ArtifactLocation.URI != "src/auth/login.go" ||
		cfLocs[0].ExecutionOrder != 1 || cfLocs[1].ExecutionOrder != 2 {
		t.Fatalf("跨文件 codeFlows 内容不符: %+v", cfLocs)
	}
	if r0.Properties == nil || r0.Properties.VerificationReview == nil ||
		r0.Properties.VerificationReview.ArbiterVerdict != "uphold" ||
		len(r0.Properties.MergedFrom) != 2 ||
		r0.Properties.Annotation == nil || r0.Properties.Annotation.Verdict != "confirmed" {
		t.Fatalf("候选 0 properties 缺少复核/仲裁/归并/标注字段: %+v", r0.Properties)
	}

	// 候选 1：人工标误报 -> level=note + suppressions，且 end<start 应钳位为 start。
	r1 := run.Results[1]
	if r1.Level != "note" || len(r1.Suppressions) != 1 || r1.Suppressions[0].Justification != "ORM 已白名单校验" {
		t.Fatalf("候选 1 误报抑制映射不符: level=%s suppressions=%+v", r1.Level, r1.Suppressions)
	}
	if r1.Locations[0].PhysicalLocation.Region.StartLine != 88 || r1.Locations[0].PhysicalLocation.Region.EndLine != 88 {
		t.Fatalf("end<start 行号未钳位: %+v", r1.Locations[0].PhysicalLocation.Region)
	}

	// 候选 2：去掉前导斜杠。
	r2 := run.Results[2]
	if r2.Locations[0].PhysicalLocation.ArtifactLocation.URI != "orders/pay.go" {
		t.Fatalf("前导斜杠未规范化: %+v", r2.Locations)
	}

	// runs[0].properties.attack_chains 越界索引应被过滤，仅保留 [0, 1]。
	if run.Properties == nil || len(run.Properties.AttackChains) != 1 {
		t.Fatalf("attack_chains 缺失: %+v", run.Properties)
	}
	gotIndices := run.Properties.AttackChains[0].CandidateIndices
	if len(gotIndices) != 2 || gotIndices[0] != 0 || gotIndices[1] != 1 {
		t.Fatalf("attack_chains 越界索引未过滤: %+v", gotIndices)
	}
	if r0.RuleIndex != 0 || r1.RuleIndex != 0 || r2.RuleIndex != 1 {
		t.Fatalf("ruleIndex 映射不符: r0=%d r1=%d r2=%d", r0.RuleIndex, r1.RuleIndex, r2.RuleIndex)
	}
}

func TestRenderReportSARIFRuleLevelURIEscapingAndInvalidChains(t *testing.T) {
	// 覆盖：首条共享规则被标为误报不应污染全局规则级别；路径含空格/#/中文按 RFC 3986 编码；
	// end<start 与主位置相同 refs 归一化去重；全越界攻击链被丢弃且相邻重复去重。
	export := []byte(`{
		"run": {
			"id": "bbbbbbbb-1111-2222-3333-444444444444",
			"status": "completed",
			"model": "test-model",
			"report": {
				"stop_reason": "model_concluded",
				"attack_chains": [
					{"title": "全越界链", "severity": "medium", "candidate_indices": [-1, 9], "steps": [], "business_impact": ""},
					{"title": "相邻重复链", "severity": "high", "candidate_indices": [0, 0, 1, 1], "steps": ["s1"], "business_impact": "impact"}
				],
				"candidates": [
					{
						"title": "误报 SQL 注入",
						"cwe": "CWE-89",
						"confidence": "low",
						"location": {"path": "src/支付 模块/order#1.go", "start": 10, "end": 0},
						"refs": [{"path": "src/支付 模块/order#1.go", "start": 10, "end": 10}]
					},
					{
						"title": "确认 SQL 注入",
						"cwe": "CWE-89",
						"severity": "critical",
						"location": {"path": "src/auth/login.go", "start": 20, "end": 25}
					}
				],
				"excluded": [],
				"open_items": [],
				"coverage": {"files_read": []}
			}
		},
		"model_calls": [],
		"annotations": [
			{"kind": "candidate", "item_index": 0, "verdict": "false_positive", "note": "误报"}
		]
	}`)

	raw, err := renderReportSARIF(export)
	if err != nil {
		t.Fatalf("renderReportSARIF: %v", err)
	}
	var doc sarifLog
	if err := jsonv1.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal sarif: %v", err)
	}
	run := doc.Runs[0]
	if len(run.Tool.Driver.Rules) != 1 || run.Tool.Driver.Rules[0].DefaultConfiguration.Level != "error" {
		t.Fatalf("共享规则级别不应被误报候选污染，期望 error，实际: %+v", run.Tool.Driver.Rules)
	}
	r0 := run.Results[0]
	wantURI := "src/%E6%94%AF%E4%BB%98%20%E6%A8%A1%E5%9D%97/order%231.go"
	if r0.Locations[0].PhysicalLocation.ArtifactLocation.URI != wantURI {
		t.Fatalf("URI 编码不符: got=%q want=%q", r0.Locations[0].PhysicalLocation.ArtifactLocation.URI, wantURI)
	}
	if len(r0.RelatedLocations) != 0 {
		t.Fatalf("与归一化主位置相同的 ref 应去重，实际: %+v", r0.RelatedLocations)
	}
	if run.Properties == nil || len(run.Properties.AttackChains) != 1 {
		t.Fatalf("全越界攻击链应被过滤，仅保留 1 条有效链，实际: %+v", run.Properties)
	}
	gotIdx := run.Properties.AttackChains[0].CandidateIndices
	if len(gotIdx) != 2 || gotIdx[0] != 0 || gotIdx[1] != 1 {
		t.Fatalf("相邻重复索引应去重为 [0, 1]，实际: %+v", gotIdx)
	}
}
