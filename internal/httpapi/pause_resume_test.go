package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

func TestResumeStopRequestValidationUnit(t *testing.T) {
	r := NewRouter(nil)
	validID := "11111111-1111-4111-8111-111111111111"
	cases := []struct {
		path string
		body string
		code string
	}{
		{"/api/scans/bad/runs/" + validID + "/resume", `{}`, "invalid_scan_id"},
		{"/api/scans/" + validID + "/runs/bad/resume", `{}`, "invalid_run_id"},
		{"/api/scans/" + validID + "/runs/bad/stop", `{}`, "invalid_run_id"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("POST %s body=%s want 400 %s, got %d: %s", tc.path, tc.body, tc.code, w.Code, w.Body.String())
		}
	}
}

func TestPauseStopHTTPIntegration(t *testing.T) {
	r, svc := newTestRouter(t)
	ctx := t.Context()

	archive := writeSourceZip(t, "main.go", "package main\nfunc main() {}\n")
	imported, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "暂停结束联调"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReviewWithBudget(ctx, store.ReviewRunInput{TaskID: imported.Task.ID, SnapshotDigest: *imported.Task.SourceDigest,
		Model: "glm-test", ComposedGoal: "goal"})
	if err != nil {
		t.Fatal(err)
	}
	partial := []byte(`{"format_version":"1","stop_reason":"user_paused","candidates":[],"excluded":[],"open_items":[]}`)
	if _, err := svc.Store.PauseRunReport(ctx, runID, "user_paused", partial); err != nil {
		t.Fatal(err)
	}

	// /api/scans 返回 paused=true。
	scansBody := getJSON(t, r, "/api/scans", http.StatusOK)
	var scansResp struct {
		Scans []struct {
			ID     string `json:"id"`
			Paused bool   `json:"paused"`
		} `json:"scans"`
	}
	if err := json.Unmarshal([]byte(scansBody), &scansResp); err != nil {
		t.Fatal(err)
	}
	if len(scansResp.Scans) != 1 || !scansResp.Scans[0].Paused {
		t.Fatalf("expected paused=true in /api/scans: %s", scansBody)
	}

	// /api/scans/:id 返回 pause_reason 且不包含预算上限字段。
	detailBody := getJSON(t, r, "/api/scans/"+imported.Task.ID, http.StatusOK)
	if !strings.Contains(detailBody, `"pause_reason":"user_paused"`) || strings.Contains(detailBody, `"max_calls"`) {
		t.Fatalf("unexpected scan details: %s", detailBody)
	}

	// 暂停期间不能绕过发起续审。
	followupReq := httptest.NewRequest(http.MethodPost, "/api/scans/"+imported.Task.ID+"/runs", strings.NewReader(`{"focus":"新重点"}`))
	followupReq.Header.Set("Content-Type", "application/json")
	followupReq.Header.Set("Idempotency-Key", "k-while-paused")
	followupW := httptest.NewRecorder()
	r.ServeHTTP(followupW, followupReq)
	if followupW.Code != http.StatusConflict {
		t.Fatalf("expected 409 starting follow-up while paused, got %d: %s", followupW.Code, followupW.Body.String())
	}

	// 用户选择就此结束。
	stopReq := httptest.NewRequest(http.MethodPost, "/api/scans/"+imported.Task.ID+"/runs/"+runID+"/stop", strings.NewReader(`{}`))
	stopReq.Header.Set("Content-Type", "application/json")
	stopW := httptest.NewRecorder()
	r.ServeHTTP(stopW, stopReq)
	if stopW.Code != http.StatusOK || !strings.Contains(stopW.Body.String(), `"status":"completed"`) {
		t.Fatalf("POST stop want 200 completed, got %d: %s", stopW.Code, stopW.Body.String())
	}
}
