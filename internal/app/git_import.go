package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"os"
	"strings"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

// GitScanInput 描述一次受控 Git 仓库导入请求。
type GitScanInput struct {
	GitURL           string
	GitRef           string
	Goal             string
	Key              string
	ProjectID        string
	BaseTaskID       string
	SkillIDs         []string
	Scope            tools.Scope
	githubRepository string
	githubToken      string
	githubDiff       *store.SnapshotDiffSummary
}

// ImportGitTask 用同一提交键重放时直接返回已保存的会话，不访问远端；
// 否则克隆远端、导出不含 .git/ 的源码快照并导入为新任务。
func (s *Service) ImportGitTask(ctx context.Context, input GitScanInput) (ImportResult, error) {
	var digest string
	if input.Key != "" {
		var err error
		digest, err = gitRequestDigest(input)
		if err != nil {
			return ImportResult{}, err
		}
		if result, err := s.reuseImport(ctx, input.Key, digest); !errors.Is(err, store.ErrTaskNotFound) {
			return result, err
		}
	}
	if input.ProjectID != "" {
		if _, err := s.Store.GetProject(ctx, input.ProjectID); err != nil {
			return ImportResult{}, err
		}
	}
	tmpFile, err := os.CreateTemp("", "minisca-git-archive-*.zip")
	if err != nil {
		return ImportResult{}, err
	}
	tmpZip := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpZip)

	var exported workspace.GitExportResult
	if input.githubRepository != "" {
		exported, err = workspace.ExportGitHubArchive(ctx, input.githubRepository, input.GitRef, input.githubToken, tmpZip, workspace.DefaultLimits())
	} else {
		exported, err = workspace.ExportGitArchive(ctx, input.GitURL, input.GitRef, tmpZip, workspace.DefaultLimits())
	}
	if err != nil {
		return ImportResult{}, err
	}
	return s.importTask(ctx, tmpZip, ScanInput{
		Goal:         input.Goal,
		Key:          input.Key,
		SourceKind:   "git",
		GitURL:       exported.NormalizedURL,
		GitRef:       exported.Ref,
		GitCommit:    exported.Commit,
		ProjectID:    input.ProjectID,
		BaseTaskID:   input.BaseTaskID,
		SkillIDs:     input.SkillIDs,
		Scope:        input.Scope,
		githubReview: input.githubRepository != "",
		githubDiff:   input.githubDiff,
	}, digest)
}

func gitRequestDigest(input GitScanInput) (string, error) {
	input.Key = ""
	input.GitURL = strings.TrimSpace(input.GitURL)
	input.GitRef = strings.TrimSpace(input.GitRef)
	raw, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}
