package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/impself/minisca/internal/app"
)

func TestGitHubWorkflowTemplateSyntax(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/minisca-github-review.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct {
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["review"].Steps
	if len(steps) != 1 || steps[0].With["script"] == "" {
		t.Fatal("缺少 GitHub 审查步骤")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("本机无 Node.js，未检查 GitHub Actions JavaScript 语法")
	}
	cmd := exec.CommandContext(t.Context(), node, "--check")
	cmd.Stdin = strings.NewReader("(async function execute() {\n" + steps[0].With["script"] + "\n})")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("GitHub Actions JavaScript 语法检查: %v\n%s", err, out)
	}
}

func TestGitHubReviewRouteBoundaries(t *testing.T) {
	const secret = "minisca-test-secret-that-is-long-enough"
	const route = "/api/integrations/github/reviews"
	t.Setenv("MINISCA_GITHUB_BRIDGE_SECRET", secret)
	t.Setenv("MINISCA_GITHUB_REPOSITORIES", "impself/k1LoW_gh-copilot-review")
	router := NewRouter(&app.Service{})
	for _, tt := range []struct {
		name, auth, body string
		want             int
	}{
		{"missing bridge key", "", `{}`, http.StatusUnauthorized},
		{"incorrect bridge key", "Bearer other", `{}`, http.StatusUnauthorized},
		{"invalid pull request", "Bearer " + secret, `{"repository":"impself/k1LoW_gh-copilot-review","number":0}`, http.StatusBadRequest},
		{"unapproved repository", "Bearer " + secret, `{"repository":"other/repo","number":1}`, http.StatusForbidden},
		{"repository path traversal", "Bearer " + secret, `{"repository":"impself/..","number":1}`, http.StatusForbidden},
		{"approved repository", "Bearer " + secret, `{"repository":"IMpSelf/k1LoW_gh-copilot-review","number":1}`, http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", tt.auth)
			req.Header.Set("X-MiniSCA-GitHub-Token", "integration-boundary-test")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if response.Code != tt.want {
				t.Fatalf("HTTP %d, want %d: %s", response.Code, tt.want, response.Body.String())
			}
		})
	}
}
