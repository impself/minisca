package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/modelgate"
	"github.com/impself/minisca/internal/store"
)

func TestFindingsValidationUnit(t *testing.T) {
	r := NewRouter(nil)
	cases := []struct {
		path string
		code string
	}{
		{"/api/findings?scope=invalid", "invalid_scope"},
		{"/api/findings?project_id=bad-uuid", "invalid_project_id"},
		{"/api/findings?verdict=maybe", "invalid_verdict"},
		{"/api/findings?review_status=good", "invalid_review_status"},
		{"/api/findings?q=" + strings.Repeat("a", 101), "invalid_query"},
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("GET %s want 400 %s, got %d: %s", tc.path, tc.code, w.Code, w.Body.String())
		}
	}
}

func TestFindingsUsageAndScansSummaryHTTP(t *testing.T) {
	r, svc := newTestRouter(t)
	ctx := t.Context()

	archive := writeSourceZip(t, "main.go", "package main\nfunc main() {}\n")
	imported, err := svc.ImportTask(ctx, archive, app.ScanInput{Goal: "台账接口测试"})
	if err != nil {
		t.Fatal(err)
	}
	runID, err := svc.Store.StartReview(ctx, imported.Task.ID, *imported.Task.SourceDigest, "glm-test", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	gate := modelgate.New(svc.Store.Pool())
	dec, err := gate.Authorize(ctx, imported.Task.ID, runID, "http-findings-1", "investigate", 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := gate.Complete(ctx, dec.CallID, new(25), new(15), nil); err != nil {
		t.Fatal(err)
	}
	rep := []byte(`{"format_version":"1","stop_reason":"model_concluded","candidates":[{"title":"命令注入","location":{"path":"main.go","start":2,"end":2},"description":"d","poc":"p","verification":"v","impact":"i","refs":[],"verification_review":{"status":"confirmed_both","reason":"ok"}}]}`)
	if _, err := svc.Store.FinishRunReport(ctx, runID, "completed", rep, nil); err != nil {
		t.Fatal(err)
	}

	// /api/scans 返回 pending_verdicts=1。
	scansBody := getJSON(t, r, "/api/scans", http.StatusOK)
	var scansResp struct {
		Scans []struct {
			ID              string `json:"id"`
			PendingVerdicts int    `json:"pending_verdicts"`
			Running         bool   `json:"running"`
		} `json:"scans"`
	}
	if err := json.Unmarshal([]byte(scansBody), &scansResp); err != nil {
		t.Fatal(err)
	}
	if len(scansResp.Scans) != 1 || scansResp.Scans[0].PendingVerdicts != 1 || scansResp.Scans[0].Running {
		t.Fatalf("unexpected /api/scans payload: %s", scansBody)
	}

	// /api/findings 返回 1 条 pending + confirmed_both。
	findingsBody := getJSON(t, r, "/api/findings", http.StatusOK)
	var findingsResp store.FindingsResult
	if err := json.Unmarshal([]byte(findingsBody), &findingsResp); err != nil {
		t.Fatal(err)
	}
	if findingsResp.Summary.Total != 1 || findingsResp.Summary.Pending != 1 || len(findingsResp.Findings) != 1 {
		t.Fatalf("unexpected /api/findings payload: %s", findingsBody)
	}

	// /api/usage 汇总 1 次调用 40 tokens。
	usageBody := getJSON(t, r, "/api/usage", http.StatusOK)
	var usageResp store.UsageOverview
	if err := json.Unmarshal([]byte(usageBody), &usageResp); err != nil {
		t.Fatal(err)
	}
	if usageResp.Summary.TotalCalls != 1 || usageResp.Summary.TotalTokens != 40 || len(usageResp.ByModel) != 1 {
		t.Fatalf("unexpected /api/usage payload: %s", usageBody)
	}
}
