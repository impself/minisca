package httpapi

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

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
