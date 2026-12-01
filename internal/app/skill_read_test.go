package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/impself/minisca/internal/store"
)

func TestSkillReadOnly(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	output := filepath.Join(t.TempDir(), "executed.txt")
	// 使用 JSON 字符串表示路径，与 Python 字符串的引号和反斜杠规则一致。
	quoted, err := json.Marshal(output)
	if err != nil {
		t.Fatal(err)
	}
	script := "from pathlib import Path\nPath(" + string(quoted) + ").touch()\n"
	const name = "scripts/check.py"
	skill, err := s.Store.CreateSkillPackage(ctx, store.Skill{Slug: "reader", Title: "Reader", SkillMD: "# Reader"}, []store.SkillFile{
		{Path: name, Content: script, SizeBytes: len(script)},
	})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.ImportTask(ctx, writeSourceZip(t), ScanInput{})
	if err != nil {
		t.Fatal(err)
	}
	input, err := s.prepareReviewInput(ctx, store.ReviewRunInput{TaskID: task.Task.ID, SnapshotDigest: *task.Task.SourceDigest, Model: "test"}, []string{skill})
	if err != nil {
		t.Fatal(err)
	}
	run, err := s.Store.StartReviewWithBudget(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	msg := map[string]json.RawMessage{
		"tool":   json.RawMessage(`"skill_read"`),
		"params": json.RawMessage(`{"skill_id":"` + skill + `","path":"scripts/check.py","start":2,"end":2}`),
	}
	result := s.handleToolRequest(ctx, nil, "", run, nil, msg)
	lines, ok := result["lines"].([]string)
	if !ok || result["read_only"] != true || !slices.Equal(lines, []string{"Path(" + string(quoted) + ").touch()"}) {
		t.Fatalf("skill_read: %+v", result)
	}
	if _, err := os.Stat(output); !os.IsNotExist(err) {
		t.Fatalf("脚本产生了文件或无法检查目录：%v", err)
	}
}

func TestSkillVersionsAcrossResume(t *testing.T) {
	s := newTestService(t)
	ctx := t.Context()
	first, err := s.Store.CreateSkill(ctx, store.Skill{Title: "First", SkillMD: "# First"})
	if err != nil {
		t.Fatal(err)
	}
	const path = "references/guide.md"
	second, err := s.Store.CreateSkillPackage(ctx, store.Skill{Title: "Second", SkillMD: "# Second"}, []store.SkillFile{{Path: path, Content: "original", SizeBytes: 8}})
	if err != nil {
		t.Fatal(err)
	}
	start := func() (string, string) {
		t.Helper()
		task, err := s.ImportTask(ctx, writeSourceZip(t), ScanInput{})
		if err != nil {
			t.Fatal(err)
		}
		input, err := s.prepareReviewInput(ctx, store.ReviewRunInput{TaskID: task.Task.ID, SnapshotDigest: *task.Task.SourceDigest, Model: "test"}, []string{second, first})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Index(input.ComposedGoal, "# Second") < 0 || strings.Index(input.ComposedGoal, "# First") <= strings.Index(input.ComposedGoal, "# Second") {
			t.Fatalf("技能顺序：%s", input.ComposedGoal)
		}
		id, err := s.Store.StartReviewWithBudget(ctx, input)
		if err != nil {
			t.Fatal(err)
		}
		return task.Task.ID, id
	}
	taskA, runA := start()
	if _, err := s.Store.PauseRunReport(ctx, runA, "user_paused", []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.UpsertSkillFile(ctx, second, store.SkillFile{Path: path, Content: "revised", SizeBytes: 7}); err != nil {
		t.Fatal(err)
	}
	_, runB := start()
	if err := s.Store.DeleteSkill(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Store.ResumePausedRun(ctx, taskA, runA, 0, 0, true); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{runA: "original", runB: "revised"} {
		got, err := s.Store.ReadRunSkillFile(ctx, id, second, path)
		if err != nil || got != want {
			t.Fatalf("读取版本：%q, %v", got, err)
		}
	}
}
