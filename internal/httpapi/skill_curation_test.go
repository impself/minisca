package httpapi

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/skillpkg"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

func writeMultiFileZip(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "src.zip")
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func postJSON(t *testing.T, r http.Handler, path, body string, want int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("POST %s 返回 %d，期望 %d：%s", path, rec.Code, want, rec.Body.String())
	}
	return rec.Body.String()
}

func TestSkillDraftAndRecommendation(t *testing.T) {
	r, svc := newTestRouter(t)
	ctx := t.Context()

	goZip := writeMultiFileZip(t, map[string]string{
		"go.mod":                    "module example.com/acme-secret-service\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"internal/secret/orders.go": "package secret\n\nfunc DeleteAcmeOrder(id string) error { return nil }\n",
	})
	task, err := svc.ImportTask(ctx, goZip, app.ScanInput{Goal: "核查订单删除越权"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReview(ctx, task.Task.ID, *task.Task.SourceDigest, "test-model", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}

	// 写入包含独特标题、业务规则、项目路径、代码片段与 PoC 的持久化报告，并附带双方独立复核 confirmed_both。
	const (
		secretTitle    = "AcmeUltraUniqueOrderIDORTitle-9917"
		secretRuleText = "BIZ-RULE-VIP-9917-ONLY-TREASURER-MAY-DELETE"
		secretPath     = "internal/secret/orders.go"
		secretCode     = "DeleteAcmeOrder(id string)"
		secretPoC      = "curl -X DELETE https://internal.acme.local/api/v9/orders/9917 -H 'X-Acme-Token: fake'"
	)
	reportJSON := `{
		"format_version": "2",
		"stop_reason": "model_concluded",
		"candidates": [
			{
				"title": "` + secretTitle + `",
				"location": {"path": "` + secretPath + `", "start": 3, "end": 3},
				"description": "缺少对象归属与权限校验（越权 IDOR），代码 ` + secretCode + ` 直接删除订单，违反 ` + secretRuleText + `",
				"poc": "` + secretPoC + `",
				"verification": "未运行验证",
				"impact": "普通用户可越权删除他人订单",
				"rule_ids": ["BR-9917"],
				"verification_review": {"status": "confirmed_both", "verifier_verdict": "confirmed", "reason": "独立复核一致"}
			},
			{
				"title": "SecondCandidateFalsePositive",
				"location": {"path": "` + secretPath + `", "start": 1, "end": 1},
				"description": "误报样例",
				"poc": "none",
				"verification": "未运行验证",
				"impact": "无",
				"verification_review": {"status": "confirmed_both", "verifier_verdict": "confirmed"}
			}
		],
		"excluded": [],
		"open_items": [],
		"coverage": {"files": []}
	}`
	if _, err := svc.Store.Pool().Exec(ctx,
		`UPDATE review_runs SET status='completed', finished_at=now(), report=$2::jsonb, business_context=$3::jsonb WHERE id=$1::uuid`,
		runID, reportJSON, `{"rules":[{"id":"BR-9917","text":"`+secretRuleText+`"}]}`); err != nil {
		t.Fatal(err)
	}

	draftPath0 := "/api/scans/" + task.Task.ID + "/runs/" + runID + "/findings/0/skill-draft"
	draftPath1 := "/api/scans/" + task.Task.ID + "/runs/" + runID + "/findings/1/skill-draft"

	// 1. 即使 Agent 独立复核为 confirmed_both，未经人工 verdict=confirmed 仍必须拒绝（409）。
	errBody := postJSON(t, r, draftPath0, `{}`, http.StatusConflict)
	if !strings.Contains(errBody, "finding_not_confirmed") {
		t.Fatalf("未人工确认时应返回 finding_not_confirmed：%s", errBody)
	}

	// 2. 人工标为 false_positive 同样必须拒绝（409）。
	postJSON(t, r, "/api/scans/"+task.Task.ID+"/runs/"+runID+"/annotations",
		`{"kind":"candidate","item_index":1,"verdict":"false_positive","note":"确认误报"}`, http.StatusOK)
	postJSON(t, r, draftPath1, `{}`, http.StatusConflict)

	// 3. 越界下标返回 404，无效下标返回 400。
	postJSON(t, r, "/api/scans/"+task.Task.ID+"/runs/"+runID+"/findings/99/skill-draft", `{}`, http.StatusNotFound)
	postJSON(t, r, "/api/scans/"+task.Task.ID+"/runs/"+runID+"/findings/-1/skill-draft", `{}`, http.StatusBadRequest)

	// 4. 人工标为 verdict=confirmed 后生成固定模板草稿，严禁包含任何报告原文/路径/代码/PoC/业务规则。
	postJSON(t, r, "/api/scans/"+task.Task.ID+"/runs/"+runID+"/annotations",
		`{"kind":"candidate","item_index":0,"verdict":"confirmed","note":"已人工确认"}`, http.StatusOK)
	rawDraft := postJSON(t, r, draftPath0, `{}`, http.StatusOK)

	for _, forbidden := range []string{secretTitle, secretRuleText, secretPath, secretCode, secretPoC, "BR-9917", "acme-secret-service", "9917"} {
		if strings.Contains(rawDraft, forbidden) {
			t.Fatalf("技能草稿不得复制原报告或项目内容 %q：%s", forbidden, rawDraft)
		}
	}

	var draft app.SkillDraft
	if err := json.Unmarshal([]byte(rawDraft), &draft); err != nil {
		t.Fatal(err)
	}
	if draft.Category != "authz" || draft.SourceRunID != runID || !slices.Contains(draft.Tags, "go") || !slices.Contains(draft.Tags, "gin") {
		t.Fatalf("草稿类别、来源运行或技术标签不符合预期：%+v", draft)
	}
	parsed, err := skillpkg.ParseSkillMD(draft.SkillMD, draft.Slug)
	if err != nil {
		t.Fatalf("生成的草稿 SKILL.md 必须能通过标准解析：%v", err)
	}
	if !slices.Contains(parsed.Tags, "gin") {
		t.Fatalf("草稿 frontmatter 应包含技术标签：%+v", parsed.Tags)
	}

	// 5. 用户编辑草稿后经既有 POST /api/skills 保存，验证 tags 与 source_run_id 落库。
	editedMD := draft.SkillMD + "\n- 补充检查多租户请求头与上下文透传。\n"
	createPayload, err := json.Marshal(map[string]any{
		"skill_md":      editedMD,
		"tags":          draft.Tags,
		"source_run_id": draft.SourceRunID,
	})
	if err != nil {
		t.Fatal(err)
	}
	createdBody := postJSON(t, r, "/api/skills", string(createPayload), http.StatusCreated)
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(createdBody), &created); err != nil || created.ID == "" {
		t.Fatalf("保存技能响应异常：%s", createdBody)
	}
	savedBody := getJSON(t, r, "/api/skills/"+created.ID, http.StatusOK)
	var saved store.SkillDetail
	if err := json.Unmarshal([]byte(savedBody), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.SourceRunID == nil || *saved.SourceRunID != runID || !slices.Contains(saved.Tags, "gin") {
		t.Fatalf("保存的技能缺少 tags 或 source_run_id：%+v", saved)
	}

	// 再保存一条仅匹配 go 的通用技能，验证框架+语言双匹配排序靠前。
	goOnlyPayload, _ := json.Marshal(map[string]any{
		"title":        "Go 通用错误处理核查",
		"description":  "通用 Go 核查",
		"instructions": "检查错误吞噬与边界条件。",
		"tags":         []string{"go"},
	})
	goOnlyBody := postJSON(t, r, "/api/skills", string(goOnlyPayload), http.StatusCreated)
	var goOnly struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(goOnlyBody), &goOnly)

	// 6. 新快照就绪后按语言与依赖清单显式推荐并排序。
	newGoZip := writeMultiFileZip(t, map[string]string{
		"go.mod":  "module example.com/fresh-gin-app\n\ngo 1.24\n\nrequire github.com/gin-gonic/gin v1.10.0\n",
		"main.go": "package main\n\nfunc main() {}\n",
	})
	freshGo, err := svc.ImportTask(ctx, newGoZip, app.ScanInput{Goal: "新 Go+Gin 项目"})
	if err != nil {
		t.Fatal(err)
	}
	recBody := getJSON(t, r, "/api/scans/"+freshGo.Task.ID+"/recommended-skills", http.StatusOK)
	var recs app.SkillRecommendations
	if err := json.Unmarshal([]byte(recBody), &recs); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(recs.DetectedTags, "go") || !slices.Contains(recs.DetectedTags, "gin") {
		t.Fatalf("应识别出 go 与 gin 标签：%+v", recs.DetectedTags)
	}
	if len(recs.Recommendations) < 2 || recs.Recommendations[0].Skill.ID != created.ID || recs.Recommendations[1].Skill.ID != goOnly.ID {
		t.Fatalf("推荐排序应将同时匹配 go+gin 的技能排在仅匹配 go 之前：%+v", recs.Recommendations)
	}

	// 7. 禁止读取的清单文件不得参与标签提取。
	deniedZip := writeMultiFileZip(t, map[string]string{
		"secret/requirements.txt": "fastapi==0.115.0\n",
		"README.md":               "# docs only\n",
	})
	deniedTask, err := svc.ImportTask(ctx, deniedZip, app.ScanInput{
		Goal:  "禁读目录边界测试",
		Scope: tools.Scope{DenyRead: []string{"secret"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	deniedRecBody := getJSON(t, r, "/api/scans/"+deniedTask.Task.ID+"/recommended-skills", http.StatusOK)
	var deniedRecs app.SkillRecommendations
	if err := json.Unmarshal([]byte(deniedRecBody), &deniedRecs); err != nil {
		t.Fatal(err)
	}
	if len(deniedRecs.DetectedTags) != 0 || len(deniedRecs.Recommendations) != 0 {
		t.Fatalf("禁止读取的依赖清单不得进入推荐标签提取：%+v", deniedRecs)
	}

	// 8. 全程零模型调用。
	var calls int
	if err := svc.Store.Pool().QueryRow(ctx, `SELECT count(*) FROM model_calls`).Scan(&calls); err != nil || calls != 0 {
		t.Fatalf("技能草稿、保存与推荐全程不得新增模型调用：%d，%v", calls, err)
	}
}
