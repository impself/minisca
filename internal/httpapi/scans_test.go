package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
	"github.com/jackc/pgx/v5"
)

// newTestRouter 在测试库的随机 schema 中建立迁移后的真实服务，返回路由与应用层。
func newTestRouter(t *testing.T) (*gin.Engine, *app.Service) {
	t.Helper()
	dsn := os.Getenv("MINISCA_TEST_PG_DSN")
	if dsn == "" {
		t.Skip("设置 MINISCA_TEST_PG_DSN 后执行真实 PostgreSQL 集成测试")
	}
	admin, err := pgx.Connect(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := admin.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	// rand.Text() 在当前工具链返回大写 base32；未加引号的 search_path
	// 值会被 PostgreSQL 折叠为小写，因此 schema 名统一转小写保持两侧一致。
	schema := "minisca_httpapi_" + strings.ToLower(rand.Text())
	quoted := pgx.Identifier{schema}.Sanitize()
	if _, err := admin.Exec(t.Context(), "CREATE SCHEMA "+quoted); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP SCHEMA "+quoted+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	testDSN := dsn + " search_path=" + schema
	if strings.HasPrefix(dsn, "postgres://") || strings.HasPrefix(dsn, "postgresql://") {
		connection, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		query := connection.Query()
		query.Set("search_path", schema)
		connection.RawQuery = query.Encode()
		testDSN = connection.String()
	}
	st, err := store.Connect(t.Context(), testDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	if _, err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	svc := &app.Service{Store: st, DataDir: t.TempDir()}
	return NewRouter(svc), svc
}

// writeSourceZip 生成包含一个文件的最小源码包。
func writeSourceZip(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.zip")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// getJSON 执行请求并断言状态码，返回响应体。
func getJSON(t *testing.T, r *gin.Engine, path string, wantStatus int) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != wantStatus {
		t.Fatalf("GET %s status = %d, want %d, body = %s", path, w.Code, wantStatus, w.Body.String())
	}
	return w.Body.String()
}

func TestListScansEmpty(t *testing.T) {
	r, _ := newTestRouter(t)
	body := getJSON(t, r, "/api/scans", http.StatusOK)
	if !strings.Contains(body, `"scans":[]`) || !strings.Contains(body, `"total":0`) {
		t.Fatalf("空库应返回空列表与 0 总数: %s", body)
	}
}

func TestListScansSearch(t *testing.T) {
	r, svc := newTestRouter(t)
	for _, goal := range []string{"审查令牌保险箱", "审查日志工具", "核对时间处理"} {
		if _, err := svc.Store.CreateTask(t.Context(), store.TaskInput{Goal: goal}); err != nil {
			t.Fatal(err)
		}
	}
	// 中文关键词过滤。
	body := getJSON(t, r, "/api/scans?q="+url.QueryEscape("令牌"), http.StatusOK)
	if !strings.Contains(body, `"total":1`) || !strings.Contains(body, "审查令牌保险箱") {
		t.Fatalf("搜索应只命中令牌会话: %s", body)
	}
	// % 与 _ 按字面匹配，不作为通配符。
	if body := getJSON(t, r, "/api/scans?q="+url.QueryEscape("%"), http.StatusOK); !strings.Contains(body, `"total":0`) {
		t.Fatalf("百分号应按字面匹配: %s", body)
	}
	if body := getJSON(t, r, "/api/scans?q="+url.QueryEscape("_"), http.StatusOK); !strings.Contains(body, `"total":0`) {
		t.Fatalf("下划线应按字面匹配: %s", body)
	}
	if getJSON(t, r, "/api/scans?q="+strings.Repeat("长", 101), http.StatusBadRequest) == "" {
		t.Fatal("超长搜索词应返回 400")
	}
}

func TestListScansPagination(t *testing.T) {
	r, svc := newTestRouter(t)
	for i := range 3 {
		if _, err := svc.Store.CreateTask(t.Context(), store.TaskInput{Goal: fmt.Sprintf("会话 %d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	// 倒序分页：最新会话在第一页，保证当前会话首屏可见。
	first := getJSON(t, r, "/api/scans?limit=2", http.StatusOK)
	if !strings.Contains(first, `"total":3`) || strings.Count(first, `"id":`) != 2 ||
		!strings.Contains(first, "会话 2") || !strings.Contains(first, "会话 1") {
		t.Fatalf("第一页应为最新 2 条且总数为 3: %s", first)
	}
	second := getJSON(t, r, "/api/scans?limit=2&offset=2", http.StatusOK)
	if !strings.Contains(second, `"total":3`) || strings.Count(second, `"id":`) != 1 ||
		!strings.Contains(second, "会话 0") {
		t.Fatalf("第二页应只有最早的 1 条: %s", second)
	}
	if beyond := getJSON(t, r, "/api/scans?offset=9", http.StatusOK); !strings.Contains(beyond, `"scans":[]`) {
		t.Fatalf("越界页应返回空列表: %s", beyond)
	}
	if getJSON(t, r, "/api/scans?limit=0", http.StatusBadRequest) == "" ||
		getJSON(t, r, "/api/scans?limit=101", http.StatusBadRequest) == "" ||
		getJSON(t, r, "/api/scans?limit=abc", http.StatusBadRequest) == "" ||
		getJSON(t, r, "/api/scans?offset=-1", http.StatusBadRequest) == "" {
		t.Fatal("非法分页参数应返回 400")
	}
}

func TestScanDetails(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "核对导入"})
	if err != nil {
		t.Fatal(err)
	}
	// 就绪但尚未运行的会话：无运行记录。
	body := getJSON(t, r, "/api/scans/"+imported.Task.ID, http.StatusOK)
	if !strings.Contains(body, `"import_status":"ready"`) ||
		!strings.Contains(body, `"file_count":1`) ||
		!strings.Contains(body, `"snapshot_digest":"`+*imported.Task.SourceDigest+`"`) ||
		!strings.Contains(body, `"runs":[]`) {
		t.Fatalf("就绪会话详情不符: %s", body)
	}
	if strings.Contains(body, "source_path") || strings.Contains(body, `"import_error"`) {
		t.Fatalf("详情不应暴露服务端路径或空的失败字段: %s", body)
	}

	// 登记一次运行后，详情应带运行编号与终态时间。
	run, err := svc.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "test-model", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.FinishRunReport(t.Context(), run, "completed", []byte(`{}`), nil); err != nil {
		t.Fatal(err)
	}
	body = getJSON(t, r, "/api/scans/"+imported.Task.ID, http.StatusOK)
	if !strings.Contains(body, `"status":"completed"`) || !strings.Contains(body, `"finished_at":"`) {
		t.Fatalf("运行记录应出现在详情中: %s", body)
	}
}

func TestScanDetailsErrors(t *testing.T) {
	r, _ := newTestRouter(t)
	for _, bad := range []string{"not-a-uuid", "00000000-0000-0000-0000-0000000000000"} {
		if body := getJSON(t, r, "/api/scans/"+bad, http.StatusBadRequest); !strings.Contains(body, `"code":"invalid_scan_id"`) {
			t.Fatalf("非法编号应返回 invalid_scan_id: %s", body)
		}
	}
	if body := getJSON(t, r, "/api/scans/00000000-0000-0000-0000-000000000000", http.StatusNotFound); !strings.Contains(body, `"code":"scan_not_found"`) {
		t.Fatalf("不存在的编号应返回 scan_not_found: %s", body)
	}
}

// TestStartScanRunIntegration 验证会话内补充重点发起新运行：正常 202 且
// 重点随运行持久化，已有进行中的运行返回 409，非法重点与会话返回 4xx。
func TestStartScanRunIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "follow.zip", readFile(t, archive), "补充重点测试", true)
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")

	post := func(key, payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost,
			"/api/scans/"+scanID+"/runs", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		return w
	}

	noKey := httptest.NewRecorder()
	r.ServeHTTP(noKey, httptest.NewRequest(http.MethodPost,
		"/api/scans/"+scanID+"/runs", strings.NewReader(`{"focus":"无键"}`)))
	if noKey.Code != http.StatusBadRequest || !strings.Contains(noKey.Body.String(), "invalid_idempotency_key") {
		t.Fatalf("缺提交键应返回 400: %d %s", noKey.Code, noKey.Body.String())
	}

	ok := post("start-scan-key-1", `{"focus":"重点核对令牌校验"}`)
	if ok.Code != http.StatusAccepted {
		t.Fatalf("发起补充运行失败: %d %s", ok.Code, ok.Body.String())
	}
	runID := jsonField(t, ok.Body.String(), "run_id")
	var focus string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT focus FROM review_runs WHERE id=$1::uuid`, runID).Scan(&focus); err != nil {
		t.Fatal(err)
	}
	if focus != "重点核对令牌校验" {
		t.Fatalf("补充重点未持久化: %q", focus)
	}
	// 等补充运行到达终态后再手工造 running：部分唯一索引不允许并存。
	for {
		var status string
		if err := svc.Store.Pool().QueryRow(t.Context(),
			`SELECT status FROM review_runs WHERE id=$1::uuid`, runID).Scan(&status); err != nil {
			t.Fatal(err)
		}
		if status != "running" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, err := svc.Store.Pool().Exec(t.Context(),
		`INSERT INTO review_runs (task_id, snapshot_digest, model, status, focus)
		 VALUES ($1::uuid, 'd', 'm', 'running', '占位')`, scanID); err != nil {
		t.Fatal(err)
	}
	conflict := post("start-scan-key-2", `{"focus":"再次"}`)
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "run_in_progress") {
		t.Fatalf("运行中应返回 409: %d %s", conflict.Code, conflict.Body.String())
	}

	bad := post("start-scan-key-3", `{"focus":"`+strings.Repeat("长", maxPromptRunes+1)+`"}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("超长重点应返回 400: %d %s", bad.Code, bad.Body.String())
	}

	missingReq := httptest.NewRequest(http.MethodPost,
		"/api/scans/00000000-0000-0000-0000-000000000000/runs", strings.NewReader(`{"focus":"x"}`))
	missingReq.Header.Set("Idempotency-Key", "start-scan-key-4")
	missing := httptest.NewRecorder()
	r.ServeHTTP(missing, missingReq)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("未知会话应返回 404: %d %s", missing.Code, missing.Body.String())
	}
}

// TestFollowUpIdempotencyIntegration 验证补充运行的幂等与父运行关联：
// 同键重试（含运行中的快速双击）复用原运行；换新键即新的明确提交——
// 同文字重发会执行，新运行指向最近一次运行。时序全部来自真实执行，
// 不手工改写运行状态。
func TestFollowUpIdempotencyIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "idem.zip", readFile(t, archive), "幂等测试", true)
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")
	post := func(key, payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost,
			"/api/scans/"+scanID+"/runs", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		return w
	}
	waitTerminal := func(runID string) {
		deadline := time.Now().Add(30 * time.Second)
		for {
			var status string
			if err := svc.Store.Pool().QueryRow(t.Context(),
				`SELECT status FROM review_runs WHERE id=$1::uuid`, runID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "running" {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("运行 %s 等待终态超时（Worker 未推进状态）", runID)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	first := post("idem-key-1", `{"focus":"重点甲"}`)
	if first.Code != http.StatusAccepted {
		t.Fatalf("首次补充失败: %d %s", first.Code, first.Body.String())
	}
	firstRun := jsonField(t, first.Body.String(), "run_id")
	// 立即同键重试：此刻运行为真实 running（无模型执行也要数百毫秒），
	// 覆盖快速双击场景；键命中即复用，与运行所处状态无关。
	repeat := post("idem-key-1", `{"focus":"重点甲"}`)
	if repeat.Code != http.StatusAccepted || jsonField(t, repeat.Body.String(), "run_id") != firstRun {
		t.Fatalf("运行中同键重试应复用原运行: %d %s", repeat.Code, repeat.Body.String())
	}
	if !strings.Contains(repeat.Body.String(), `"reused":true`) {
		t.Fatalf("重复提交应标记 reused: %s", repeat.Body.String())
	}
	// 同键但内容已换（如换技能）：键绑定不一致，拒绝而不是复用。
	mismatch := post("idem-key-1", `{"focus":"重点丙"}`)
	if mismatch.Code != http.StatusConflict || !strings.Contains(mismatch.Body.String(), "idempotency_conflict") {
		t.Fatalf("键绑定不同内容应 409: %d %s", mismatch.Code, mismatch.Body.String())
	}
	var count int
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT count(*) FROM review_runs WHERE task_id=$1::uuid AND focus='重点甲'`, scanID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("同键重试只应有一条运行: %d", count)
	}
	// 运行到达真实终态后（不手工改写状态——Worker 退出后改回 running
	// 会让终态永远等不到），同文字换新键：新的明确提交，必须创建新运行执行。
	waitTerminal(firstRun)
	retry := post("idem-key-2", `{"focus":"重点甲"}`)
	if retry.Code != http.StatusAccepted {
		t.Fatalf("终态后同文字重发应创建新运行: %d %s", retry.Code, retry.Body.String())
	}
	retryRun := jsonField(t, retry.Body.String(), "run_id")
	if retryRun == firstRun {
		t.Fatalf("新键不应复用原运行: %s", retryRun)
	}
	waitTerminal(retryRun)
	second := post("idem-key-3", `{"focus":"重点乙"}`)
	if second.Code != http.StatusAccepted {
		t.Fatalf("新重点应创建新运行: %d %s", second.Code, second.Body.String())
	}
	secondRun := jsonField(t, second.Body.String(), "run_id")
	var parent string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT coalesce(parent_run_id::text, '') FROM review_runs WHERE id=$1::uuid`, secondRun).Scan(&parent); err != nil {
		t.Fatal(err)
	}
	if parent != retryRun {
		t.Fatalf("新运行应关联最近一次运行为父运行: %s vs %s", parent, retryRun)
	}
}

// TestFollowUpCarryContextIntegration 续审可选带入上一轮结果：开启后新运行的
// 执行目标含最近一次已完成运行的候选，不开启则不含；同一提交键换开关属于
// 不同的提交内容。
func TestFollowUpCarryContextIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "carry.zip", readFile(t, archive), "带入上一轮结果", true)
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")

	// 上一轮运行直接落一份已完成报告，不调用模型。
	details, err := svc.TaskDetails(t.Context(), scanID)
	if err != nil {
		t.Fatal(err)
	}
	priorRun, err := svc.Store.StartReviewWithBudget(t.Context(), store.ReviewRunInput{TaskID: scanID, SnapshotDigest: *details.Task.SourceDigest, Model: "carry-prior"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.FinishRunReport(t.Context(), priorRun, "completed", []byte(`{"format_version":"2","stop_reason":"model_concluded",`+
		`"candidates":[{"title":"命令注入","location":{"path":"main.go","start":1,"end":1}}],"excluded":[],"open_items":[]}`), nil); err != nil {
		t.Fatal(err)
	}

	post := func(key, payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost,
			"/api/scans/"+scanID+"/runs", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		r.ServeHTTP(w, req)
		return w
	}
	// 续审在后台执行；等它到达终态再发起下一条，避免与测试库清理并发。
	finishFollowUp := func(key, payload string) string {
		w := post(key, payload)
		if w.Code != http.StatusAccepted {
			t.Fatalf("补充运行失败: %d %s", w.Code, w.Body.String())
		}
		runID := jsonField(t, w.Body.String(), "run_id")
		deadline := time.Now().Add(30 * time.Second)
		for {
			var status string
			if err := svc.Store.Pool().QueryRow(t.Context(),
				`SELECT status FROM review_runs WHERE id=$1::uuid`, runID).Scan(&status); err != nil {
				t.Fatal(err)
			}
			if status != "running" {
				return runID
			}
			if time.Now().After(deadline) {
				t.Fatalf("运行 %s 等待终态超时", runID)
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	composedGoal := func(runID string) (goal, prior string) {
		if err := svc.Store.Pool().QueryRow(t.Context(),
			`SELECT composed_goal, prior_findings FROM review_runs WHERE id=$1::uuid`, runID).Scan(&goal, &prior); err != nil {
			t.Fatal(err)
		}
		return goal, prior
	}

	goal, prior := composedGoal(finishFollowUp("carry-key-1", `{"focus":"复核甲"}`))
	if strings.Contains(goal, "[上一轮审查线索]") || prior != "" {
		t.Fatalf("未开启带入时执行目标与线索列均不应含上一轮线索: goal=%q prior=%q", goal, prior)
	}
	goal, prior = composedGoal(finishFollowUp("carry-key-2", `{"focus":"复核乙","carry_context":true}`))
	if !strings.Contains(goal, "本次重点：复核乙") || strings.Contains(goal, "[上一轮审查线索]") {
		t.Fatalf("开启带入后执行目标应含重点且不混入线索: %q", goal)
	}
	if !strings.Contains(prior, "[上一轮审查线索]") || !strings.Contains(prior, "「命令注入」 main.go:1-1") {
		t.Fatalf("开启带入后线索应保存在独立列: %q", prior)
	}
	if mismatch := post("carry-key-2", `{"focus":"复核乙"}`); mismatch.Code != http.StatusConflict ||
		!strings.Contains(mismatch.Body.String(), "idempotency_conflict") {
		t.Fatalf("同键换开关应 409: %d %s", mismatch.Code, mismatch.Body.String())
	}
}

// TestConcurrentStartReviewSingleRunning 并发创建运行：数据库部分唯一
// 索引保证只有一个 INSERT 成功，另一个返回 ErrRunAlreadyRunning。
func TestConcurrentStartReviewSingleRunning(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "并发索引测试"})
	if err != nil {
		t.Fatal(err)
	}
	digest := *imported.Task.SourceDigest
	results := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := svc.Store.StartReview(t.Context(), imported.Task.ID, digest, "m", "f", "", store.RunIdempotency{})
			results <- err
		}()
	}
	first, second := <-results, <-results
	exactlyOne := (first == nil) != (second == nil)
	other := store.ErrRunAlreadyRunning
	if !exactlyOne || (!errors.Is(first, other) && !errors.Is(second, other)) {
		t.Fatalf("并发 StartReview 应恰有一个成功: %v / %v", first, second)
	}
}

// TestAnnotateRunItemIntegration 验证人工标注：合法组合落库并可覆盖、
// 运行导出并入标注、非法组合与越界下标 400、归属不符 404。
func TestAnnotateRunItemIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "anno.zip", readFile(t, archive), "标注测试", true)
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")
	report := []byte(`{"format_version":"1","stop_reason":"model_concluded",
		"candidates":[{"title":"候选一","location":{"path":"main.go","start":1,"end":1}}],
		"excluded":[{"title":"排除一","reason":"有保护"}],
		"open_items":[],"coverage":{}}`)
	runID, err := svc.Store.StartReview(t.Context(), scanID, digestOf(t, svc, scanID), "anno", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Store.FinishRunReport(t.Context(), runID, "completed", report, nil); err != nil {
		t.Fatal(err)
	}
	post := func(payload string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost,
			"/api/scans/"+scanID+"/runs/"+runID+"/annotations", strings.NewReader(payload)))
		return w
	}
	if w := post(`{"kind":"candidate","item_index":0,"verdict":"confirmed","note":"成立"}`); w.Code != http.StatusOK {
		t.Fatalf("标注失败: %d %s", w.Code, w.Body.String())
	}
	if w := post(`{"kind":"candidate","item_index":0,"verdict":"false_positive","note":"复核后误报"}`); w.Code != http.StatusOK {
		t.Fatalf("覆盖标注失败: %d %s", w.Code, w.Body.String())
	}
	var verdict, note string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT verdict, note FROM candidate_annotations WHERE run_id=$1::uuid`, runID).Scan(&verdict, &note); err != nil {
		t.Fatal(err)
	}
	if verdict != "false_positive" || note != "复核后误报" {
		t.Fatalf("覆盖未生效: %s / %s", verdict, note)
	}
	out, err := svc.Store.ReviewExportJSON(t.Context(), runID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"false_positive"`) || !strings.Contains(out, `"复核后误报"`) {
		t.Fatalf("导出应含标注: %s", out)
	}
	if w := post(`{"kind":"candidate","item_index":0,"verdict":"correct"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("非法组合应 400: %d", w.Code)
	}
	if w := post(`{"kind":"candidate","item_index":5,"verdict":"confirmed"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("越界下标应 400: %d", w.Code)
	}
	missing := httptest.NewRecorder()
	r.ServeHTTP(missing, httptest.NewRequest(http.MethodPost,
		"/api/scans/00000000-0000-0000-0000-000000000000/runs/"+runID+"/annotations",
		strings.NewReader(`{"kind":"candidate","item_index":0,"verdict":"confirmed"}`)))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("归属不符应 404: %d", missing.Code)
	}
}

func digestOf(t *testing.T, svc *app.Service, scanID string) string {
	t.Helper()
	details, err := svc.TaskDetails(t.Context(), scanID)
	if err != nil {
		t.Fatal(err)
	}
	return *details.Task.SourceDigest
}

// TestWorkspaceAPIsIntegration 验证工作台三组接口：技能 CRUD 与默认种子、
// 快照清单与只读文件浏览（浏览后无新增覆盖/证据记录）。
func TestWorkspaceAPIsIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	// 技能：种子四项 + CRUD。
	body := getJSON(t, r, "/api/skills", http.StatusOK)
	if !strings.Contains(body, `"全面审计"`) {
		t.Fatalf("默认技能未种子: %s", body)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/skills",
		strings.NewReader(`{"title":"测试技能","instructions":"按测试技能审查","icon_key":"custom","description":"临时"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("新增技能失败: %d %s", w.Code, w.Body.String())
	}
	skillID := jsonField(t, w.Body.String(), "id")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/skills/"+skillID,
		strings.NewReader(`{"title":"测试技能2","instructions":"改后","icon_key":"audit","description":""}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("更新技能失败: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/skills/"+skillID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("删除技能失败: %d %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/skills/"+skillID, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("重复删除应 404: %d", w.Code)
	}

	// 快照浏览：清单 + 文件内容，浏览不写覆盖与证据。
	archive := writeSourceZip(t, "main.go", "package main\n\nfunc main() {}\n")
	code, uploadBody := postUpload(t, r, "ws.zip", readFile(t, archive), "工作台浏览", true)
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, uploadBody)
	}
	scanID := jsonField(t, uploadBody, "scan_id")
	filesBody := getJSON(t, r, "/api/scans/"+scanID+"/files", http.StatusOK)
	if !strings.Contains(filesBody, `"main.go"`) {
		t.Fatalf("快照清单缺少文件: %s", filesBody)
	}
	fileBody := getJSON(t, r, "/api/scans/"+scanID+"/file?path=main.go", http.StatusOK)
	if !strings.Contains(fileBody, "func main()") {
		t.Fatalf("文件内容不符: %s", fileBody)
	}
	missing := httptest.NewRecorder()
	r.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/scans/"+scanID+"/file?path=../secret.txt", nil))
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("非规范路径应 400: %d", missing.Code)
	}
	var evidences int
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT count(*) FROM evidence_reads WHERE snapshot_digest =
		 (SELECT source_digest FROM tasks WHERE id=$1::uuid)`, scanID).Scan(&evidences); err != nil {
		t.Fatal(err)
	}
	if evidences != 0 {
		t.Fatalf("浏览不应登记证据: %d", evidences)
	}
	toolsBody := getJSON(t, r, "/api/tools", http.StatusOK)
	for _, name := range []string{"tree", "search", "read", "symbols", "semgrep", "attack_surface"} {
		if !strings.Contains(toolsBody, `"name":"`+name+`"`) {
			t.Fatalf("工具注册表缺少 %s: %s", name, toolsBody)
		}
	}
}

// TestSkillInjectionIntegration 验证技能注入执行路径：上传与补充运行
// 选用技能后，Agent 执行目标（检查点 goal）含技能指令，任务 goal 保持
// 用户原文；不存在或超量的技能选择被 400 拒绝。
func TestSkillInjectionIntegration(t *testing.T) {
	// executeRun 以仓库根解析相对的 Python 解释器路径。
	t.Chdir("../..")
	r, svc := newTestRouter(t)
	skillBody := getJSON(t, r, "/api/skills", http.StatusOK)
	if !strings.Contains(skillBody, `"instructions"`) {
		t.Fatalf("技能字段应为 instructions: %s", skillBody)
	}
	// 建一个专用技能，取其编号。
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/skills",
		strings.NewReader(`{"title":"注入探针","instructions":"按注入探针方法论逐项排查","icon_key":"inject"}`)))
	if w.Code != http.StatusCreated {
		t.Fatalf("新增技能失败: %d %s", w.Code, w.Body.String())
	}
	skillID := jsonField(t, w.Body.String(), "id")

	archive := writeSourceZip(t, "main.go", "package main\n")
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	fileField, _ := mw.CreateFormFile("archive", "skill.zip")
	fileField.Write(readFile(t, archive))
	_ = mw.WriteField("prompt", "技能注入测试")
	_ = mw.WriteField("skills", skillID)
	_ = mw.Close()
	up := httptest.NewRecorder()
	r.ServeHTTP(up, httptest.NewRequest(http.MethodPost, "/api/scans",
		strings.NewReader(buf.String())).WithContext(t.Context()))
	upReq := httptest.NewRequest(http.MethodPost, "/api/scans", strings.NewReader(buf.String()))
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Idempotency-Key", "skill-import-retry")
	up = httptest.NewRecorder()
	r.ServeHTTP(up, upReq)
	if up.Code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", up.Code, up.Body.String())
	}
	scanID := jsonField(t, up.Body.String(), "scan_id")

	// 任务 goal 保持原文；Agent 执行目标（检查点）含技能标记。
	var goal string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT goal FROM tasks WHERE id=$1::uuid`, scanID).Scan(&goal); err != nil {
		t.Fatal(err)
	}
	if goal != "技能注入测试" {
		t.Fatalf("任务 goal 应保持原文: %q", goal)
	}
	// 测试路由不开启自动执行：经补充运行路径驱动一次真实执行（无模型
	// 终态），检查点记录组合后的执行目标。
	follow := httptest.NewRecorder()
	followReq := httptest.NewRequest(http.MethodPost, "/api/scans/"+scanID+"/runs",
		strings.NewReader(`{"focus":"补充重点","skill_ids":["`+skillID+`"]}`))
	followReq.Header.Set("Content-Type", "application/json")
	followReq.Header.Set("Idempotency-Key", "skill-injection-key-1")
	r.ServeHTTP(follow, followReq)
	if follow.Code != http.StatusAccepted {
		t.Fatalf("补充运行失败: %d %s", follow.Code, follow.Body.String())
	}
	var composed string
	deadline := time.Now().Add(20 * time.Second)
	for {
		qerr := svc.Store.Pool().QueryRow(t.Context(),
			`SELECT state->>'goal' FROM checkpoints WHERE scan_id=$1::uuid LIMIT 1`, scanID).Scan(&composed)
		if qerr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("检查点未生成: %v", qerr)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(composed, "[技能 · 注入探针]") || !strings.Contains(composed, "按注入探针方法论逐项排查") {
		t.Fatalf("执行目标应含技能指令: %q", composed)
	}
	var runFocus string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT focus FROM review_runs WHERE task_id=$1::uuid AND focus='补充重点'`, scanID).Scan(&runFocus); err != nil {
		t.Fatal(err)
	}

	// 不存在与超量拒绝。
	bad := httptest.NewRecorder()
	r.ServeHTTP(bad, httptest.NewRequest(http.MethodPost, "/api/scans",
		strings.NewReader(`{"focus":"x","skill_ids":["00000000-0000-0000-0000-000000000000"]}`)))
	badReq := httptest.NewRequest(http.MethodPost, "/api/scans/"+scanID+"/runs",
		strings.NewReader(`{"focus":"x","skill_ids":["00000000-0000-0000-0000-000000000000"]}`))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("Idempotency-Key", "skill-injection-key-2")
	bad = httptest.NewRecorder()
	r.ServeHTTP(bad, badReq)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "invalid_skills") {
		t.Fatalf("不存在技能应 400: %d %s", bad.Code, bad.Body.String())
	}
	if err := svc.Store.DeleteSkill(t.Context(), skillID); err != nil {
		t.Fatal(err)
	}
	retryUpload := httptest.NewRequest(http.MethodPost, "/api/scans", bytes.NewReader(buf.Bytes()))
	retryUpload.Header = upReq.Header.Clone()
	w = httptest.NewRecorder()
	r.ServeHTTP(w, retryUpload)
	if w.Code != http.StatusAccepted || jsonField(t, w.Body.String(), "scan_id") != scanID {
		t.Fatalf("重复上传：%d %s", w.Code, w.Body.String())
	}
	runID := jsonField(t, follow.Body.String(), "run_id")
	for _, tc := range []struct {
		focus  string
		status int
	}{{"补充重点", http.StatusAccepted}, {"不同重点", http.StatusConflict}} {
		req := httptest.NewRequest(http.MethodPost, "/api/scans/"+scanID+"/runs", strings.NewReader(`{"focus":"`+tc.focus+`","skill_ids":["`+skillID+`"]}`))
		req.Header = followReq.Header.Clone()
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status || (tc.status == http.StatusAccepted && (jsonField(t, w.Body.String(), "run_id") != runID || !strings.Contains(w.Body.String(), `"reused":true`))) {
			t.Fatalf("重复续审：%d %s", w.Code, w.Body.String())
		}
	}
}

func TestDeleteScanAndAgentSession(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "待删除审查"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReview(t.Context(), imported.Task.ID, *imported.Task.SourceDigest, "m", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	gate := modelgate.New(svc.Store.Pool())
	decision, err := gate.Authorize(t.Context(), imported.Task.ID, runID, "scan-delete-1", "investigate", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(t.Context(), decision.CallID, new(3), new(1)); err != nil {
		t.Fatal(err)
	}

	// 运行中不允许删除（409）。
	busy := httptest.NewRecorder()
	r.ServeHTTP(busy, httptest.NewRequest(http.MethodDelete, "/api/scans/"+imported.Task.ID, nil))
	if busy.Code != http.StatusConflict || !strings.Contains(busy.Body.String(), "scan_running") {
		t.Fatalf("运行中删除应返回 409: %d %s", busy.Code, busy.Body.String())
	}

	if _, err := svc.Store.FinishRunReport(t.Context(), runID, "completed", []byte(`{}`), nil); err != nil {
		t.Fatal(err)
	}
	delScan := httptest.NewRecorder()
	r.ServeHTTP(delScan, httptest.NewRequest(http.MethodDelete, "/api/scans/"+imported.Task.ID, nil))
	if delScan.Code != http.StatusOK {
		t.Fatalf("删除审查会话失败: %d %s", delScan.Code, delScan.Body.String())
	}
	getJSON(t, r, "/api/scans/"+imported.Task.ID, http.StatusNotFound)
	if _, err := os.Stat(filepath.Join(svc.DataDir, "tasks", imported.Task.ID)); !os.IsNotExist(err) {
		t.Fatalf("快照目录应已删除: %v", err)
	}
	var retained string
	if err := svc.Store.Pool().QueryRow(t.Context(),
		`SELECT status FROM model_calls WHERE call_id=$1::uuid AND run_id=$2::uuid`, decision.CallID, runID,
	).Scan(&retained); err != nil || retained != "completed" {
		t.Fatalf("审查调用应保留，得到 %q: %v", retained, err)
	}

	// 通用会话删除。
	session, err := svc.Store.CreateAgentSession(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	callID, err := svc.Store.StartAgentCall(t.Context(), session.ID, "hello", "req-del-1")
	if err != nil {
		t.Fatal(err)
	}
	busyAgent := httptest.NewRecorder()
	r.ServeHTTP(busyAgent, httptest.NewRequest(http.MethodDelete, "/api/agent/sessions/"+session.ID, nil))
	if busyAgent.Code != http.StatusConflict {
		t.Fatalf("请求进行中应返回 409，得到 %d: %s", busyAgent.Code, busyAgent.Body.String())
	}
	if _, err := svc.Store.FinishAgentCall(t.Context(), callID, "denied", "未发送", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	delAgent := httptest.NewRecorder()
	r.ServeHTTP(delAgent, httptest.NewRequest(http.MethodDelete, "/api/agent/sessions/"+session.ID, nil))
	if delAgent.Code != http.StatusOK {
		t.Fatalf("删除通用会话失败: %d %s", delAgent.Code, delAgent.Body.String())
	}
	getJSON(t, r, "/api/agent/sessions/"+session.ID, http.StatusNotFound)
	calls, err := svc.Store.AgentModelCalls(t.Context(), session.ID, 10)
	if err != nil || len(calls) != 1 || calls[0].ID != callID {
		t.Fatalf("应保留原调用记录，得到 %+v: %v", calls, err)
	}
}

func TestSetAgentSessionProjectRouteParam(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := NewRouter(&app.Service{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(
		http.MethodPost,
		"/api/agent/sessions/11111111-1111-1111-1111-111111111111/project",
		strings.NewReader("not-json"),
	)
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"invalid_body"`) {
		t.Fatalf("路由参数 :id 解析失败，预期 invalid_body，实际: %s", rec.Body.String())
	}
}
