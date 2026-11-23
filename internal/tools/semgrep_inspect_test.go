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
	if inv.RuleFilesCount != 4 || inv.RuleCount != 11 {
		t.Fatalf("expected 4 rule files and 11 rules, got files=%d rules=%d err=%q",
			inv.RuleFilesCount, inv.RuleCount, inv.Error)
	}
	if inv.RulesDir != DefaultSemgrepRulesDir || inv.RulesDigest == "" {
		t.Fatalf("unexpected rules_dir=%q digest=%q", inv.RulesDir, inv.RulesDigest)
	}
	wantLangs := []string{"go", "java", "javascript", "python", "typescript"}
	if !reflect.DeepEqual(inv.Languages, wantLangs) {
		t.Fatalf("languages = %v, want %v", inv.Languages, wantLangs)
	}
	var foundGoRule bool
	for _, r := range inv.Rules {
		if r.ID == "minisca.go.cwe598-token-in-query" && r.File == "go-security.yaml" && r.CWE == "CWE-598" {
			foundGoRule = true
		}
	}
	if !foundGoRule {
		t.Fatalf("expected minisca.go.cwe598-token-in-query with file=go-security.yaml and CWE-598 in %+v", inv.Rules)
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
