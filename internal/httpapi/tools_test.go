package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToolsEndpointIncludesSemgrepInventory(t *testing.T) {
	r := NewRouter(nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/tools", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/tools = %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		Tools []struct {
			Name    string         `json:"name"`
			Status  string         `json:"status"`
			Summary string         `json:"summary"`
			Limits  map[string]any `json:"limits"`
			Details struct {
				RulesDir    string `json:"rules_dir"`
				RulesDigest string `json:"rules_digest"`
				Error       string `json:"error"`
				Rules       []struct {
					ID        string   `json:"id"`
					File      string   `json:"file"`
					Languages []string `json:"languages"`
					Severity  string   `json:"severity"`
					CWE       string   `json:"cwe"`
					Message   string   `json:"message"`
				} `json:"rules"`
			} `json:"details"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, tool := range resp.Tools {
		if tool.Name != "semgrep" {
			continue
		}
		found = true
		if got, ok := tool.Limits["rule_count"].(float64); !ok || int(got) != 85 {
			t.Fatalf("expected limits.rule_count=85, got %v", tool.Limits["rule_count"])
		}
		if got, ok := tool.Limits["rule_files_count"].(float64); !ok || int(got) != 10 {
			t.Fatalf("expected limits.rule_files_count=10, got %v", tool.Limits["rule_files_count"])
		}
		if tool.Details.RulesDir != "rules/semgrep" || len(tool.Details.Rules) != 85 {
			t.Fatalf("unexpected semgrep details: dir=%q len(rules)=%d", tool.Details.RulesDir, len(tool.Details.Rules))
		}
		if strings.Contains(strings.ToLower(w.Body.String()), `d:\`) || strings.Contains(w.Body.String(), "/Users/") {
			t.Fatalf("response must not expose host filesystem paths: %s", w.Body.String())
		}
	}
	if !found {
		t.Fatalf("semgrep tool missing from /api/tools: %s", w.Body.String())
	}
}
