package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/store"
)

// TestRunDownloadIntegration 验证运行下载：JSON 导出 run 行与调用账本，
// Markdown 渲染五字段与汇总；重复下载逐字节一致；不匹配的会话 404。
func TestRunDownloadIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "sample.zip", readFile(t, archive), "下载测试", true, "")
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")
	task, err := svc.Store.GetTask(t.Context(), scanID)
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReview(t.Context(), scanID, *task.SourceDigest, "download-test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	report := []byte(`{"format_version":"1","stop_reason":"model_concluded",
		"candidates":[{"title":"令牌比较弱","location":{"path":"main.go","start":1,"end":1},
		"description":"测试描述","poc":"测试 PoC","verification":"未运行验证","impact":"测试影响","trace":"a.go:1 -> b.go:2"}],
		"excluded":[{"title":"已排除项","reason":"已有保护"}],
		"open_items":[{"kind":"open","detail":"待确认"}],
		"coverage":{"files_read":["main.go"],"note":"测试覆盖"}}`)
	if _, err := svc.Store.FinishRunReport(t.Context(), runID, "completed", report, nil); err != nil {
		t.Fatal(err)
	}
	// 插入一条已结算与一条用量未知调用（归属本运行），核对 md 的
	// 已知/未知分开汇总。
	if _, err := svc.Store.Pool().Exec(t.Context(),
		`INSERT INTO model_calls (scan_id, run_id, request_id, purpose, status, prompt_tokens, completion_tokens)
		 VALUES ($1::uuid, $2::uuid, 'dl-req-1', 'investigate', 'completed', 100, 50),
		        ($1::uuid, $2::uuid, 'dl-req-2', 'investigate', 'unknown', NULL, NULL)`,
		scanID, runID); err != nil {
		t.Fatal(err)
	}

	get := func(suffix string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
			"/api/scans/"+scanID+"/runs/"+runID+"/"+suffix, nil))
		return w
	}

	jsonResp := get("report.json")
	if jsonResp.Code != http.StatusOK || !strings.Contains(jsonResp.Body.String(), `"stop_reason": "model_concluded"`) ||
		!strings.Contains(jsonResp.Body.String(), `"id": "`+runID+`"`) {
		t.Fatalf("JSON 导出不符: %d %s", jsonResp.Code, jsonResp.Body.String())
	}
	if disp := jsonResp.Header().Get("Content-Disposition"); disp != `attachment; filename="minisca-run-`+runID[:8]+`.json"` {
		t.Fatalf("文件名不符: %q", disp)
	}

	mdResp := get("report.md")
	for _, want := range []string{
		"## 问题（1）", "### 1. 令牌比较弱", "`main.go:1-1`", "验证状态：未运行验证",
		"漏洞链路 Trace", "## 已排除（1）", "## 未决（1）", "已读文件：main.go",
		"## 模型调用（本运行）", "共 2 次；已知用量 prompt 100 / completion 50；未知用量 1 条。",
	} {
		if !strings.Contains(mdResp.Body.String(), want) {
			t.Fatalf("Markdown 缺少 %q:\n%s", want, mdResp.Body.String())
		}
	}

	// 重复下载逐字节一致（同一持久记录）。
	again := get("report.md")
	if again.Body.String() != mdResp.Body.String() {
		t.Fatal("重复下载内容不一致")
	}
	jsonAgain := get("report.json")
	if jsonAgain.Body.String() != jsonResp.Body.String() {
		t.Fatal("JSON 重复下载内容不一致")
	}

	// SARIF 2.1.0 导出头与内容校验。
	sarifResp := get("report.sarif")
	if sarifResp.Code != http.StatusOK {
		t.Fatalf("SARIF 导出失败: %d %s", sarifResp.Code, sarifResp.Body.String())
	}
	if ct := sarifResp.Header().Get("Content-Type"); ct != "application/sarif+json; charset=utf-8" {
		t.Fatalf("SARIF Content-Type 不符: %q", ct)
	}
	if disp := sarifResp.Header().Get("Content-Disposition"); disp != `attachment; filename="minisca-run-`+runID[:8]+`.sarif"` {
		t.Fatalf("SARIF 文件名不符: %q", disp)
	}
	for _, want := range []string{`"version": "2.1.0"`, `"name": "MiniSCA"`, `"令牌比较弱"`, `"uri": "main.go"`} {
		if !strings.Contains(sarifResp.Body.String(), want) {
			t.Fatalf("SARIF 缺少 %q:\n%s", want, sarifResp.Body.String())
		}
	}
	if sarifAgain := get("report.sarif"); sarifAgain.Body.String() != sarifResp.Body.String() {
		t.Fatal("SARIF 重复下载内容不一致")
	}

	// 会话与运行不匹配 404（同款约束）。
	mismatch := httptest.NewRecorder()
	r.ServeHTTP(mismatch, httptest.NewRequest(http.MethodGet,
		"/api/scans/00000000-0000-0000-0000-000000000000/runs/"+runID+"/report.md", nil))
	if mismatch.Code != http.StatusNotFound {
		t.Fatalf("不匹配会话应 404: %d", mismatch.Code)
	}

	// 未完成运行（report 为 null）的 md 与 sarif 按 404 处理，不渲染空报告。
	pendingRun, err := svc.Store.StartReview(t.Context(), scanID, *task.SourceDigest, "download-test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	pending := httptest.NewRecorder()
	r.ServeHTTP(pending, httptest.NewRequest(http.MethodGet,
		"/api/scans/"+scanID+"/runs/"+pendingRun+"/report.md", nil))
	if pending.Code != http.StatusNotFound {
		t.Fatalf("未完成运行应 404: %d %s", pending.Code, pending.Body.String())
	}
	pendingSarif := httptest.NewRecorder()
	r.ServeHTTP(pendingSarif, httptest.NewRequest(http.MethodGet,
		"/api/scans/"+scanID+"/runs/"+pendingRun+"/report.sarif", nil))
	if pendingSarif.Code != http.StatusNotFound {
		t.Fatalf("未完成运行 SARIF 应 404: %d %s", pendingSarif.Code, pendingSarif.Body.String())
	}
}
