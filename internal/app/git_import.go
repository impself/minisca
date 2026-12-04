package app

import (
	"context"
	"os"

	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

// GitScanInput 描述一次受控 Git 仓库导入请求。
type GitScanInput struct {
	GitURL     string
	GitRef     string
	Goal       string
	Key        string
	BaseTaskID string
	SkillIDs   []string
	Scope      tools.Scope
}

// ImportGitTask 通过受控裸克隆与 git archive 导出纯净 ZIP（不含 .git/），
// 再交给既有 ImportTask 执行路径校验、落盘、幂等判定与可选自动审查。
func (s *Service) ImportGitTask(ctx context.Context, input GitScanInput) (ImportResult, error) {
	tmpFile, err := os.CreateTemp("", "minisca-git-archive-*.zip")
	if err != nil {
		return ImportResult{}, err
	}
	tmpZip := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpZip)

	exported, err := workspace.ExportGitArchive(ctx, input.GitURL, input.GitRef, tmpZip, workspace.DefaultLimits())
	if err != nil {
		return ImportResult{}, err
	}
	return s.ImportTask(ctx, tmpZip, ScanInput{
		Goal:       input.Goal,
		Key:        input.Key,
		SourceKind: "git",
		GitURL:     exported.NormalizedURL,
		GitRef:     exported.Ref,
		GitCommit:  exported.Commit,
		BaseTaskID: input.BaseTaskID,
		SkillIDs:   input.SkillIDs,
		Scope:      input.Scope,
	})
}
