package app

import (
	"archive/zip"
	jsonv1 "encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

func TestArbiterBusinessCoverage(t *testing.T) {
	target := reportRef{Path: "handler.go", Start: 3, End: 5}
	rule := reportRef{Path: "rules.go", Start: 7, End: 8}
	trace := reportRef{Path: "storage.go", Start: 20, End: 21}
	finding := reportFinding{Location: target, Refs: []reportRef{target, rule}, TraceSteps: []reportTraceStep{{reportRef: trace}}}
	for _, tc := range []struct {
		name string
		refs []reportRef
		want string
	}{
		{"target only", []reportRef{target}, "arbiter references miss a business evidence range"},
		{"without trace", []reportRef{target, rule}, "arbiter references miss a trace step"},
		{"complete", []reportRef{target, rule, trace}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateIndependentCoverage(finding, tc.refs, "arbiter", true, true)
			if tc.want == "" && err == nil {
				return
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

func TestBusinessReportEvidenceIntegration(t *testing.T) {
	service := newTestService(t)
	ctx := t.Context()
	archive := filepath.Join(t.TempDir(), "orders.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	zipWriter := zip.NewWriter(file)
	for name, content := range map[string]string{
		"handler.go": "package orders\n\nfunc label(status string) string {\n\treturn displayStatus(status)\n}\n",
		"rules.go":   "package orders\n\nfunc displayStatus(status string) string {\n\treturn status\n}\n",
		"titles.go":  "package orders\n\nconst title = \"Orders\"\n",
	} {
		entry, err := zipWriter.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	scope := tools.Scope{Analyze: []string{"handler.go"}}
	imported, err := service.ImportTask(ctx, archive, ScanInput{Goal: "检查订单显示", Scope: scope})
	if err != nil {
		t.Fatal(err)
	}
	scanID, digest := imported.Task.ID, *imported.Task.SourceDigest
	source, err := service.SourceTools(ctx, scanID, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()

	read := func(runID, role, workID, path string, start, end int) reportRef {
		t.Helper()
		params, err := jsonv1.Marshal(reportRef{Path: path, Start: start, End: end})
		if err != nil {
			t.Fatal(err)
		}
		response := service.handleToolRequest(ctx, source, digest, runID, nil, map[string]jsonv1.RawMessage{
			"tool": jsonv1.RawMessage(`"read"`), "params": params,
			"role": jsonv1.RawMessage(`"` + role + `"`), "work_id": jsonv1.RawMessage(`"` + workID + `"`),
		})
		id, ok := response["evidence_id"].(string)
		if response["ok"] != true || !ok || id == "" {
			t.Fatalf("读取 %s 失败：%v", path, response)
		}
		return reportRef{EvidenceID: id, Path: path, Start: start, End: end}
	}
	submit := func(runID, version string, scope tools.Scope, candidates, excluded []reportFinding, openItems ...reportOpenItem) map[string]any {
		t.Helper()
		report, err := jsonv1.Marshal(map[string]any{
			"format_version": version, "stop_reason": "model_concluded",
			"candidates": candidates, "excluded": excluded, "open_items": append([]reportOpenItem{}, openItems...),
		})
		if err != nil {
			t.Fatal(err)
		}
		handler := service.protocolHandler(ctx, source, digest, scope, nil, scanID, runID, "", nil, new(atomic.Bool))
		return handler(map[string]jsonv1.RawMessage{"type": jsonv1.RawMessage(`"report.submit"`), "report": report})
	}

	technical, err := service.Store.StartReview(ctx, scanID, digest, "technical", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	prior := read(technical, "worker", "W1", "titles.go", 3, 3)
	original := read(technical, "worker", "W1", "handler.go", 3, 5)
	if res := submit(technical, "1", scope, []reportFinding{{Location: original, Refs: []reportRef{original}}}, []reportFinding{}); res["type"] != "report.accepted" {
		t.Fatalf("技术报告应成功保存：%v", res)
	}
	businessContext, err := ParseBusinessContext([]byte(`{"rules":["已关闭订单应显示为归档。"]}`))
	if err != nil {
		t.Fatal(err)
	}
	run, err := service.CreateFollowUpRun(ctx, scanID, FollowUpInput{BusinessContext: businessContext})
	if err != nil {
		t.Fatal(err)
	}
	target := read(run.ID, "worker", "W1", "handler.go", 3, 5)
	step := read(run.ID, "worker", "W1", "rules.go", 3, 5)
	verifierTarget := read(run.ID, "verifier", "V-C1", "handler.go", 3, 5)
	if verifierTarget != target {
		t.Fatal("同一快照区间应共享读取凭证编号")
	}
	finding := reportFinding{
		Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R1"},
		TraceSteps: []reportTraceStep{{reportRef: step, Description: "显示函数返回原状态"}},
		VerificationReview: &reportVerification{
			Status: "confirmed_both", WorkID: "V-C1", VerifierRefs: []reportRef{verifierTarget},
		},
	}
	unread := step
	unread.End++
	arbiterTarget := read(run.ID, "arbiter", "A-C1", "handler.go", 3, 5)
	arbitrated := finding
	arbitrated.VerificationReview = &reportVerification{
		Status: "arbitrated_confirmed", ArbiterWorkID: "A-C1", ArbiterRefs: []reportRef{arbiterTarget},
	}
	for _, tc := range []struct {
		name       string
		scope      tools.Scope
		candidates []reportFinding
		excluded   []reportFinding
		want       string
	}{
		{"missing candidate rule", scope, []reportFinding{{Location: target, Refs: []reportRef{target}}}, []reportFinding{}, "requires business rule IDs"},
		{"unknown candidate rule", scope, []reportFinding{{Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R9"}}}, []reportFinding{}, "unknown business rule"},
		{"missing exclusion rule", scope, []reportFinding{}, []reportFinding{{Refs: []reportRef{target}}}, "excluded 0 requires business rule IDs"},
		{"unread trace line", scope, []reportFinding{{Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R1"},
			TraceSteps: []reportTraceStep{{reportRef: unread, Description: "核对状态"}}}}, []reportFinding{}, "trace step 1: reference outside run evidence"},
		{"borrowed trace evidence", scope, []reportFinding{{Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R1"},
			TraceSteps: []reportTraceStep{{reportRef: prior, Description: "核对标题"}}}}, []reportFinding{}, "trace step 1: reference outside run evidence"},
		{"trace outside read scope", tools.Scope{Analyze: scope.Analyze, DenyRead: []string{"rules.go"}}, []reportFinding{finding}, []reportFinding{}, "trace step 1: reference outside read scope"},
		{"incomplete verifier", scope, []reportFinding{finding}, []reportFinding{}, "verifier references miss a trace step"},
		{"incomplete arbiter", scope, []reportFinding{arbitrated}, []reportFinding{}, "arbiter references miss a trace step"},
		{"borrowed worker evidence", scope, []reportFinding{{Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R1"},
			VerificationReview: &reportVerification{Status: "disputed", WorkID: "V-C1", VerifierRefs: []reportRef{step}}}}, []reportFinding{}, "reference not read by verifier work item"},
		{"wrong verifier work", scope, []reportFinding{{Location: target, Refs: []reportRef{target}, RuleIDs: []string{"R1"},
			VerificationReview: &reportVerification{Status: "confirmed_both", WorkID: "V-C2", VerifierRefs: []reportRef{target}}}}, []reportFinding{}, "reference not read by verifier work item"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := submit(run.ID, "2", tc.scope, tc.candidates, tc.excluded)
			message, _ := res["error"].(string)
			if res["type"] != "error" || !strings.Contains(message, tc.want) {
				t.Fatalf("应拒绝报告（%s）：%v", tc.want, res)
			}
		})
	}

	arbitrated.VerificationReview.ArbiterRefs = append(arbitrated.VerificationReview.ArbiterRefs, read(run.ID, "arbiter", "A-C1", "rules.go", 3, 5))
	if err := service.validateReportEvidence(ctx, scanID, run.ID, scope, []reportFinding{arbitrated}, nil, nil); err != nil {
		t.Fatalf("补齐业务引用后应接受仲裁结论：%v", err)
	}

	finding.VerificationReview.VerifierRefs = append(finding.VerificationReview.VerifierRefs, read(run.ID, "verifier", "V-C1", "rules.go", 3, 5))
	excluded := reportFinding{RuleIDs: []string{"R1"}, Refs: []reportRef{step}, TraceSteps: []reportTraceStep{
		{reportRef: step, Description: "这里仅整理状态显示"},
	}}
	openItem := reportOpenItem{Kind: "open", Detail: "缺少归档策略", RuleIDs: []string{"R1"}}
	unknownRule := openItem
	unknownRule.RuleIDs = []string{"R9"}
	res := submit(run.ID, "2", scope, []reportFinding{finding}, []reportFinding{excluded}, unknownRule)
	if res["type"] != "error" || res["error"] != "open item 0 references an unknown business rule" {
		t.Fatalf("应拒绝引用未知业务条款的未决项：%v", res)
	}
	if res := submit(run.ID, "2", scope, []reportFinding{finding}, []reportFinding{excluded}, openItem); res["type"] != "report.accepted" {
		t.Fatalf("补全独立读取后应保存报告：%v", res)
	}
	saved, err := service.Store.GetRun(ctx, scanID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Candidates []reportFinding  `json:"candidates"`
		OpenItems  []reportOpenItem `json:"open_items"`
	}
	if err := jsonv1.Unmarshal(saved.Report, &output); err != nil {
		t.Fatal(err)
	}
	if saved.Status != "completed" || len(output.Candidates) != 1 {
		t.Fatalf("业务报告未完成保存：%s %s", saved.Status, saved.Report)
	}
	if len(output.OpenItems) != 1 || len(output.OpenItems[0].RuleIDs) != 1 || output.OpenItems[0].RuleIDs[0] != "R1" {
		t.Fatalf("业务未决项未保存条款编号：%s", saved.Report)
	}
	actual := output.Candidates[0]
	if len(actual.RuleIDs) != 1 || actual.RuleIDs[0] != "R1" || len(actual.TraceSteps) != 1 ||
		actual.TraceSteps[0] != finding.TraceSteps[0] || actual.VerificationReview == nil || len(actual.VerificationReview.VerifierRefs) != 2 {
		t.Fatalf("保存的业务字段不完整：%s", saved.Report)
	}
	old, err := service.Store.GetRun(ctx, scanID, technical)
	if err != nil {
		t.Fatal(err)
	}
	if old.BusinessContext != nil || !strings.Contains(string(old.Report), `"format_version": "1"`) {
		t.Fatalf("历史技术报告应保留原有版本：%s", old.Report)
	}

	for _, ref := range []reportRef{target, step} {
		evidence, lines, _, err := service.EvidenceDetail(ctx, scanID, run.ID, ref.EvidenceID)
		if err != nil {
			t.Fatal(err)
		}
		if evidence.Path != ref.Path || evidence.StartLine != ref.Start || evidence.EndLine != ref.End || len(lines) != 3 {
			t.Fatalf("引用未返回对应源码：%+v %v", evidence, lines)
		}
	}
	markdown, _, _, err := service.ReportDownload(ctx, scanID, run.ID, "md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## 用户业务规则", "已关闭订单应显示为归档。", "- 适用业务规则：R1", "双方独立确认",
		"缺少归档策略（适用业务规则：R1）",
		"显示函数返回原状态 · `rules.go:3-5`", "这里仅整理状态显示 · `rules.go:3-5`",
		"`handler.go:3-5`（证据编号：`" + target.EvidenceID + "`）",
		"`rules.go:3-5`（证据编号：`" + step.EvidenceID + "`）",
	} {
		if !strings.Contains(string(markdown), want) {
			t.Fatalf("业务 Markdown 缺少 %q：%s", want, markdown)
		}
	}
	for range 2 {
		raw, _, _, err := service.ReportDownload(ctx, scanID, run.ID, "json")
		if err != nil {
			t.Fatal(err)
		}
		var export struct {
			Run struct {
				BusinessContext *store.BusinessContext `json:"business_context"`
			} `json:"run"`
			ModelCalls []jsonv1.RawMessage `json:"model_calls"`
		}
		if err := jsonv1.Unmarshal(raw, &export); err != nil {
			t.Fatal(err)
		}
		if export.Run.BusinessContext == nil || export.Run.BusinessContext.SHA256 != businessContext.SHA256 ||
			export.ModelCalls == nil || len(export.ModelCalls) != 0 {
			t.Fatalf("重复下载应返回相同规则原文且不新增模型调用：%s", raw)
		}
	}
}
