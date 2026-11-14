package httpapi

import (
	"bytes"
	"encoding/json/v2"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// postUpload 构造 multipart 请求并执行，返回状态码与响应体。
func postUpload(t *testing.T, r *gin.Engine, archiveName string, archive []byte, prompt string, hasPrompt bool) (int, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	if archiveName != "" {
		part, err := writer.CreateFormFile("archive", archiveName)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(archive); err != nil {
			t.Fatal(err)
		}
	}
	if hasPrompt {
		if err := writer.WriteField("prompt", prompt); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/scans", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestCreateScanSuccess(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "sample.zip", readFile(t, archive), "重点检查身份认证", true)
	if code != http.StatusAccepted {
		t.Fatalf("status = %d, body = %s", code, body)
	}
	if !strings.Contains(body, `"import_status":"ready"`) {
		t.Fatalf("导入应同步完成: %s", body)
	}
	scanID := jsonField(t, body, "scan_id")
	detail := getJSON(t, r, "/api/scans/"+scanID, http.StatusOK)
	if !strings.Contains(detail, `"goal":"重点检查身份认证"`) || !strings.Contains(detail, `"file_count":1`) {
		t.Fatalf("详情应保留 prompt 原文与快照: %s", detail)
	}
}

// totalOf 查询当前会话总数。
func totalOf(t *testing.T, r *gin.Engine) int {
	t.Helper()
	body := getJSON(t, r, "/api/scans", http.StatusOK)
	var list struct {
		Total int `json:"total"`
	}
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatal(err)
	}
	return list.Total
}

func TestCreateScanEmptyPrompt(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := readFile(t, writeSourceZip(t, "main.go", "package main\n"))
	code, body := postUpload(t, r, "sample.zip", archive, "", false)
	if code != http.StatusAccepted {
		t.Fatalf("空需求应可发送: %d %s", code, body)
	}
	detail := getJSON(t, r, "/api/scans/"+jsonField(t, body, "scan_id"), http.StatusOK)
	if !strings.Contains(detail, `"goal":""`) {
		t.Fatalf("未填写需求应保存空原文: %s", detail)
	}
}

func TestCreateScanOrigin(t *testing.T) {
	r, _ := newTestRouter(t)
	for _, tc := range []struct {
		name, origin, site string
		want               int
	}{
		{"cross origin", "https://other.example", "", http.StatusForbidden},
		{"cross site", "", "cross-site", http.StatusForbidden},
		{"same origin", "http://example.com", "", http.StatusBadRequest},
		{"same site", "", "same-origin", http.StatusBadRequest},
		{"CLI", "", "", http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "http://example.com/api/scans", nil)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.site)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.want, w.Body.String())
			}
		})
	}
	req := httptest.NewRequest(http.MethodGet, "/api/scans", nil)
	req.Header.Set("Origin", "https://other.example")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || totalOf(t, r) != 0 {
		t.Fatalf("读取请求应可执行且不创建任务: %d %s", w.Code, w.Body.String())
	}
}

func TestCreateScanRejectsMultipleFiles(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := readFile(t, writeSourceZip(t, "main.go", "package main\n"))
	for _, secondField := range []string{"archive", "extra"} {
		t.Run(secondField, func(t *testing.T) {
			body := &bytes.Buffer{}
			writer := multipart.NewWriter(body)
			for _, field := range []string{"archive", secondField} {
				part, err := writer.CreateFormFile(field, "sample.zip")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := part.Write(archive); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(http.MethodPost, "/api/scans", body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"code":"invalid_archive_count"`) {
				t.Fatalf("多文件应拒绝: %d %s", w.Code, w.Body.String())
			}
			if totalOf(t, r) != 0 {
				t.Fatal("多文件请求不应创建任务")
			}
		})
	}
}

func TestCreateScanStorageFailure(t *testing.T) {
	r, svc := newTestRouter(t)
	svc.DataDir = filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(svc.DataDir, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	archive := readFile(t, writeSourceZip(t, "main.go", "package main\n"))
	code, body := postUpload(t, r, "sample.zip", archive, "", false)
	if code != http.StatusInternalServerError || !strings.Contains(body, `"code":"internal_error"`) {
		t.Fatalf("存储错误应返回 500: %d %s", code, body)
	}
	if totalOf(t, r) != 1 {
		t.Fatal("存储失败应保留失败会话")
	}
}

func TestCreateScanInvalidInputs(t *testing.T) {
	r, _ := newTestRouter(t)
	valid := readFile(t, writeSourceZip(t, "main.go", "package main\n"))
	cases := []struct {
		name        string
		archiveName string
		archive     []byte
		prompt      string
		hasPrompt   bool
		wantCode    int
		wantErrCode string
	}{
		{"空文件", "empty.zip", []byte{}, "", false, http.StatusBadRequest, "empty_archive"},
		{"无效 ZIP", "bad.zip", []byte("这不是一个压缩包"), "", false, http.StatusBadRequest, "invalid_archive"},
		{"缺少 archive 字段", "", nil, "", false, http.StatusBadRequest, "missing_archive"},
		{"超长需求", "ok.zip", valid, strings.Repeat("长", maxPromptRunes+1), true, http.StatusBadRequest, "invalid_prompt"},
		{"非 UTF-8 需求", "ok.zip", valid, string([]byte{0xd6, 0xd8}), true, http.StatusBadRequest, "invalid_prompt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, body := postUpload(t, r, tc.archiveName, tc.archive, tc.prompt, tc.hasPrompt)
			if code != tc.wantCode || !strings.Contains(body, `"code":"`+tc.wantErrCode+`"`) {
				t.Fatalf("status = %d, want %d(%s), body = %s", code, tc.wantCode, tc.wantErrCode, body)
			}
		})
	}
}

func TestCreateScanInvalidZipKeepsFailedRecord(t *testing.T) {
	r, _ := newTestRouter(t)
	before := totalOf(t, r)
	code, body := postUpload(t, r, "bad.zip", []byte("invalid"), "", false)
	if code != http.StatusBadRequest {
		t.Fatalf("无效 ZIP 应返回 400: %d %s", code, body)
	}
	if total := totalOf(t, r); total != before+1 {
		t.Fatalf("失败导入应保留可查询的 failed 会话行: before=%d after=%d", before, total)
	}
	// 最新会话为 failed，详情不显示任何审查完成语义。
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/scans?limit=1", nil)
	r.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), `"import_status":"failed"`) {
		t.Fatalf("列表应显示导入失败状态: %s", w.Body.String())
	}
}

func TestCreateScanContentLengthTooLarge(t *testing.T) {
	r, _ := newTestRouter(t)
	req := httptest.NewRequest(http.MethodPost, "/api/scans", strings.NewReader("x"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	req.ContentLength = maxUploadBytes + 1
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(w.Body.String(), `"code":"archive_too_large"`) {
		t.Fatalf("Content-Length 超限应返回 413: %d %s", w.Code, w.Body.String())
	}
}

// postUploadWithKey 携带 Idempotency-Key 的上传请求。
func postUploadWithKey(t *testing.T, r *gin.Engine, key, archivePath string, prompt string, hasPrompt bool) (int, string) {
	t.Helper()
	body := &bytes.Buffer{}
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("archive", filepath.Base(archivePath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(readFile(t, archivePath)); err != nil {
		t.Fatal(err)
	}
	if hasPrompt {
		if err := writer.WriteField("prompt", prompt); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/scans", body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Idempotency-Key", key)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w.Code, w.Body.String()
}

func TestIdempotentCreateSameContent(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, first := postUploadWithKey(t, r, "key-1", archive, "同一需求", true)
	if code != http.StatusAccepted {
		t.Fatalf("首次提交: %d %s", code, first)
	}
	code, second := postUploadWithKey(t, r, "key-1", archive, "同一需求", true)
	if code != http.StatusAccepted {
		t.Fatalf("重复提交应返回原任务: %d %s", code, second)
	}
	if jsonField(t, first, "scan_id") != jsonField(t, second, "scan_id") {
		t.Fatalf("相同键相同内容应返回相同 scan_id: %s vs %s", first, second)
	}
	if total := totalOf(t, r); total != 1 {
		t.Fatalf("重复提交不应新增任务: total=%d", total)
	}
}

func TestIdempotencyConflict(t *testing.T) {
	r, _ := newTestRouter(t)
	firstZip := writeSourceZip(t, "main.go", "package main\n")
	otherZip := writeSourceZip(t, "other.go", "package other\n")
	if code, _ := postUploadWithKey(t, r, "key-2", firstZip, "", false); code != http.StatusAccepted {
		t.Fatal("首次提交失败")
	}
	code, body := postUploadWithKey(t, r, "key-2", otherZip, "", false)
	if code != http.StatusConflict || !strings.Contains(body, `"code":"idempotency_conflict"`) {
		t.Fatalf("相同键不同压缩包应返回 409: %d %s", code, body)
	}
	code, body = postUploadWithKey(t, r, "key-2", firstZip, "换一个需求", true)
	if code != http.StatusConflict {
		t.Fatalf("相同键不同需求也应返回 409: %d %s", code, body)
	}
	if total := totalOf(t, r); total != 1 {
		t.Fatalf("冲突不应新增任务: total=%d", total)
	}
}

func TestConcurrentIdempotentCreate(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	const n = 4
	results := make(chan string, n)
	for range n {
		go func() {
			code, body := postUploadWithKey(t, r, "key-race", archive, "", false)
			if code != http.StatusAccepted {
				results <- "ERR:" + body
				return
			}
			results <- jsonField(t, body, "scan_id")
		}()
	}
	first := <-results
	for range n - 1 {
		if got := <-results; got != first {
			t.Fatalf("并发重复提交应取得同一 scan_id: %s vs %s", first, got)
		}
	}
	if total := totalOf(t, r); total != 1 {
		t.Fatalf("并发提交只应创建一个任务: total=%d", total)
	}
}

func TestCreateWithoutKeyAlwaysNew(t *testing.T) {
	r, _ := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, _ := postUpload(t, r, "sample.zip", readFile(t, archive), "", false)
	if code != http.StatusAccepted {
		t.Fatal("首次无键提交失败")
	}
	postUpload(t, r, "sample.zip", readFile(t, archive), "", false)
	if total := totalOf(t, r); total != 2 {
		t.Fatalf("无提交键的两次请求应创建两个任务: total=%d", total)
	}
}

// readFile 读取临时 zip 文件内容供 multipart 构造使用。
func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// jsonField 提取响应中的顶层字符串字段。
func jsonField(t *testing.T, body, field string) string {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	value, ok := fields[field].(string)
	if !ok {
		t.Fatalf("响应缺少字符串字段 %s: %s", field, body)
	}
	return value
}
