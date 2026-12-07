package app

import (
	"testing"

	"github.com/impself/minisca/internal/tools"
)

func TestGitRequestDigest(t *testing.T) {
	input := GitScanInput{GitURL: "https://example.com/repo.git", GitRef: "main", Goal: "审查", Key: "original"}
	want, err := gitRequestDigest(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*GitScanInput)
		same   bool
	}{
		{"submission key", func(i *GitScanInput) { i.Key = "another" }, true},
		{"whitespace", func(i *GitScanInput) { i.GitURL += " "; i.GitRef += " " }, true},
		{"empty selections", func(i *GitScanInput) { i.SkillIDs = []string{}; i.Scope.Analyze = []string{} }, true},
		{"URL", func(i *GitScanInput) { i.GitURL += ".other" }, false},
		{"ref", func(i *GitScanInput) { i.GitRef = "next" }, false},
		{"goal", func(i *GitScanInput) { i.Goal += "证据" }, false},
		{"project", func(i *GitScanInput) { i.ProjectID = "project" }, false},
		{"base task", func(i *GitScanInput) { i.BaseTaskID = "base" }, false},
		{"skills", func(i *GitScanInput) { i.SkillIDs = []string{"skill"} }, false},
		{"scope", func(i *GitScanInput) { i.Scope = tools.Scope{DenyRead: []string{"private.go"}} }, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			changed := input
			test.change(&changed)
			got, err := gitRequestDigest(changed)
			if err != nil {
				t.Fatal(err)
			}
			if (got == want) != test.same {
				t.Errorf("digest equality = %t, want %t", got == want, test.same)
			}
		})
	}
}
