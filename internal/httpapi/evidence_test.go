package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/impself/minisca/internal/store"
)

// TestEvidenceEndpointIntegration 验证证据回查链路：合法引用返回
// 登记区间的原文与行号；跨快照、不存在、非法编号、内容漂移分别拒绝。
func TestEvidenceEndpointIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	code, body := postUpload(t, r, "sample.zip", readFile(t, archive), "证据回查", true, "")
	if code != http.StatusAccepted {
		t.Fatalf("上传失败: %d %s", code, body)
	}
	scanID := jsonField(t, body, "scan_id")
	task, err := svc.Store.GetTask(t.Context(), scanID)
	if err != nil {
		t.Fatal(err)
	}
	content := "package main\n"
	runID, err := svc.Store.StartReview(t.Context(), scanID, *task.SourceDigest, "local", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(content))
	evID, err := svc.Store.RecordEvidence(t.Context(), runID, store.Evidence{
		SnapshotDigest: *task.SourceDigest,
		Path:           "main.go",
		StartLine:      1,
		EndLine:        1,
		ContentSHA256:  hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}

	get := func(scan, evidence string) (int, string) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
			"/api/scans/"+scan+"/runs/"+runID+"/evidence/"+evidence, nil))
		return w.Code, w.Body.String()
	}

	t.Run("合法引用返回原文", func(t *testing.T) {
		code, body := get(scanID, evID)
		if code != http.StatusOK {
			t.Fatalf("status=%d body=%s", code, body)
		}
		var doc struct {
			EvidenceID string   `json:"evidence_id"`
			Path       string   `json:"path"`
			Start      int      `json:"start"`
			End        int      `json:"end"`
			TotalLines int      `json:"total_lines"`
			Lines      []string `json:"lines"`
		}
		if err := json.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.EvidenceID != evID || doc.Path != "main.go" || doc.Start != 1 || doc.End != 1 || doc.TotalLines != 1 {
			t.Fatalf("字段不符: %+v", doc)
		}
		if len(doc.Lines) != 1 || doc.Lines[0] != "1: package main" {
			t.Fatalf("原文不符: %q", doc.Lines)
		}
	})

	t.Run("跨快照拒绝", func(t *testing.T) {
		// 证据按快照内容摘要归属：内容相同的会话共享同一快照身份（合法），
		// 这里用不同内容构造真正的跨快照场景。
		other := writeSourceZip(t, "main.go", "package main\n// different\n")
		code, body := postUpload(t, r, "other.zip", readFile(t, other), "另一个快照", true, "")
		if code != http.StatusAccepted {
			t.Fatalf("第二次上传失败: %d %s", code, body)
		}
		otherID := jsonField(t, body, "scan_id")
		if code, _ := get(otherID, evID); code != http.StatusNotFound {
			t.Fatalf("跨快照应 404: %d", code)
		}
	})

	t.Run("不存在与非法编号", func(t *testing.T) {
		if code, _ := get(scanID, "00000000-0000-0000-0000-000000000000"); code != http.StatusNotFound {
			t.Fatalf("不存在应 404: %d", code)
		}
		if code, _ := get(scanID, "not-a-uuid"); code != http.StatusBadRequest {
			t.Fatalf("非法编号应 400: %d", code)
		}
	})

	t.Run("内容漂移拒绝", func(t *testing.T) {
		source := filepath.Join(svc.DataDir, "tasks", scanID, "source", "main.go")
		if err := os.WriteFile(source, []byte("package main\n// changed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if code, _ := get(scanID, evID); code != http.StatusConflict {
			t.Fatalf("漂移应 409: %d", code)
		}
	})

	t.Run("同一快照的其他运行无法读取", func(t *testing.T) {
		if _, err := svc.Store.FinishRunReport(t.Context(), runID, "completed", []byte(`{}`), nil); err != nil {
			t.Fatal(err)
		}
		next, err := svc.Store.StartReview(t.Context(), scanID, *task.SourceDigest, "local", "", runID, store.RunIdempotency{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/scans/"+scanID+"/runs/"+next+"/evidence/"+evID, nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("得到 %d: %s", w.Code, w.Body.String())
		}
		for _, tc := range []struct {
			id    string
			count int
		}{{runID, 1}, {next, 0}} {
			doc := getJSON(t, r, "/api/scans/"+scanID+"/runs/"+tc.id+"/report.json", http.StatusOK)
			var exported struct {
				Evidence map[string]struct {
					Path       string
					Start, End int
				}
			}
			if err := json.Unmarshal([]byte(doc), &exported); err != nil {
				t.Fatal(err)
			}
			if exported.Evidence == nil || len(exported.Evidence) != tc.count {
				t.Fatalf("导出凭证：%+v", exported)
			}
			if tc.count == 1 {
				ref := exported.Evidence[evID]
				if ref.Path != "main.go" || ref.Start != 1 || ref.End != 1 {
					t.Fatalf("导出位置：%+v", ref)
				}
			}
		}
	})
}
