package llm

import (
	"errors"
	"testing"
)

func TestValidateBaseURL(t *testing.T) {
	t.Setenv("MINISCA_ALLOW_PRIVATE_LLM", "")
	t.Setenv("MINISCA_ALLOWED_LLM_HOSTS", "")
	t.Setenv("MINISCA_MODEL_GATEWAY_URL", "")

	valid := []string{
		"https://api.openai.com/v1",
		"http://127.0.0.1:11434/v1",
	}
	for _, u := range valid {
		if err := ValidateBaseURL(u); err != nil {
			t.Fatalf("expected valid url %q, got %v", u, err)
		}
	}

	blocked := []string{
		"",
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_INFO",
		"https://user:pass@api.openai.com/v1",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0:8080/v1",
		"http://10.0.0.5:8080/v1",
		"http://192.168.1.10:8000/v1",
		"http://172.16.0.2:8000/v1",
	}
	for _, u := range blocked {
		if err := ValidateBaseURL(u); !errors.Is(err, ErrDisallowedURL) {
			t.Fatalf("expected ErrDisallowedURL for %q, got %v", u, err)
		}
	}

	t.Setenv("MINISCA_ALLOWED_LLM_HOSTS", "10.0.0.5")
	if err := ValidateBaseURL("http://10.0.0.5:8080/v1"); err != nil {
		t.Fatalf("allowlisted private host should pass: %v", err)
	}
	if err := ValidateBaseURL("http://169.254.169.254/latest/meta-data/"); !errors.Is(err, ErrDisallowedURL) {
		t.Fatalf("link-local metadata must always be blocked: %v", err)
	}
}
