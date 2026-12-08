package tools

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInspectSemgrepRepoRules(t *testing.T) {
	inv := InspectSemgrep(context.Background(), SemgrepOptions{})
	if inv.RuleFilesCount != 10 || inv.RuleCount != 85 {
		t.Fatalf("expected 10 rule files and 85 rules, got files=%d rules=%d err=%q",
			inv.RuleFilesCount, inv.RuleCount, inv.Error)
	}
	if inv.RulesDir != DefaultSemgrepRulesDir || inv.RulesDigest == "" || inv.RulesVersion != SemgrepRulesVersion {
		t.Fatalf("unexpected rules_dir=%q version=%q digest=%q", inv.RulesDir, inv.RulesVersion, inv.RulesDigest)
	}
	wantLangs := []string{"go", "java", "javascript", "python", "typescript"}
	if !reflect.DeepEqual(inv.Languages, wantLangs) {
		t.Fatalf("languages = %v, want %v", inv.Languages, wantLangs)
	}
	var foundGoRule, foundExtendedRule, foundJavaTaint, foundPyTaint bool
	for _, r := range inv.Rules {
		if r.ID == "minisca.go.cwe598-token-in-query" && r.File == "go-security.yaml" && r.CWE == "CWE-598" {
			foundGoRule = true
		}
		if r.ID == "minisca.go.cwe22-filepath-join-read" && r.File == "go/extended.yaml" && r.CWE == "CWE-22" {
			foundExtendedRule = true
		}
		if r.ID == "minisca.java.taint.cwe89-sqli" && r.File == "java/owasp_taint.yaml" && r.CWE == "CWE-89" {
			foundJavaTaint = true
		}
		if r.ID == "minisca.python.taint.cwe918-ssrf" && r.File == "python/owasp_taint.yaml" && r.CWE == "CWE-918" {
			foundPyTaint = true
		}
	}
	if !foundGoRule || !foundExtendedRule || !foundJavaTaint || !foundPyTaint {
		t.Fatalf("expected core, extended and v4 taint rules in inventory (core=%v extended=%v javaTaint=%v pyTaint=%v)",
			foundGoRule, foundExtendedRule, foundJavaTaint, foundPyTaint)
	}
	if _, err := resolveSemgrepBin(SemgrepOptions{}); err == nil {
		if !inv.Available || inv.Status != "available" || inv.EngineVersion == "" {
			t.Fatalf("expected available inventory when semgrep binary exists: %+v", inv)
		}
	}
}

func TestInspectSemgrepWalksSubdirsAndReportsMissingBinary(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	hidden := filepath.Join(dir, ".hidden")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(hidden, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "extra.yaml"), []byte(`rules:
  - id: custom.ts.xss
    languages: [typescript]
    severity: warning
    message: "xss hint"
    metadata:
      cwe: "CWE-79"
    pattern: el.innerHTML = $X
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hidden, "skip.yaml"), []byte(`rules:
  - id: hidden.skip
    languages: [go]
    severity: warning
    message: "skip"
    pattern: foo()
`), 0o644); err != nil {
		t.Fatal(err)
	}

	inv := InspectSemgrep(context.Background(), SemgrepOptions{
		RulesDir: dir,
		BinPath:  filepath.Join(dir, "missing-semgrep.exe"),
	})
	if inv.Available || inv.Status != "unavailable" || inv.Error == "" {
		t.Fatalf("expected unavailable status when binary missing: %+v", inv)
	}
	if inv.RuleFilesCount != 1 || inv.RuleCount != 1 {
		t.Fatalf("expected 1 nested rule skipping hidden dir, got files=%d rules=%d", inv.RuleFilesCount, inv.RuleCount)
	}
	if inv.Rules[0].File != "sub/extra.yaml" || inv.Rules[0].CWE != "CWE-79" || inv.Rules[0].Severity != "WARNING" {
		t.Fatalf("unexpected nested rule metadata: %+v", inv.Rules[0])
	}
}
