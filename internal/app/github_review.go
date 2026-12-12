package app

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

const GitHubReviewKeyPrefix = "github-pr/"

var (
	ErrGitHubAutoRun   = errors.New("GitHub 审查需要启用自动执行")
	ErrGitHubPRSkipped = errors.New("合并请求未开启或仍是草稿")
	ErrGitHubRequest   = errors.New("GitHub 请求失败")
	githubCommit       = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

type gitHubPullRequest struct {
	State string `json:"state"`
	Draft bool   `json:"draft"`
	Head  struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		SHA  string `json:"sha"`
		Repo struct {
			ID       int64  `json:"id"`
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"base"`
}

type GitHubReviewStatus struct {
	TaskID      string `json:"task_id"`
	Commit      string `json:"commit"`
	Status      string `json:"status"`
	Scope       string `json:"scope"`
	ScopeReason string `json:"scope_reason,omitempty"`
	Candidates  *int   `json:"candidates,omitzero"`
}

type gitHubComparison struct {
	Status          string `json:"status"`
	MergeBaseCommit struct {
		SHA string `json:"sha"`
	} `json:"merge_base_commit"`
	Files []gitHubChangedFile `json:"files"`
}

type gitHubChangedFile struct {
	Name      string `json:"filename"`
	Status    string `json:"status"`
	Patch     string `json:"patch"`
	Additions int64  `json:"additions"`
	Deletions int64  `json:"deletions"`
}

func (c gitHubComparison) reviewPaths() []string {
	// GitHub 的比较结果最多包含 300 个文件；等于上限时无法确认列表完整。
	if len(c.Files) == 0 || len(c.Files) >= 300 {
		return nil
	}
	paths := make([]string, 0, len(c.Files))
	for _, file := range c.Files {
		if file.Status != "added" && file.Status != "modified" {
			return nil
		}
		paths = append(paths, file.Name)
	}
	return paths
}

func (c gitHubComparison) reviewDiff(head string) *store.SnapshotDiffSummary {
	diff := &store.SnapshotDiffSummary{
		BaseCommit: c.MergeBaseCommit.SHA,
		HeadCommit: head,
		Added:      []string{}, Modified: []string{}, Deleted: []string{},
		ChangedLines: make(map[string][]store.ChangedLineRange),
	}
	for _, file := range c.Files {
		switch file.Status {
		case "added":
			diff.Added = append(diff.Added, file.Name)
		case "modified":
			diff.Modified = append(diff.Modified, file.Name)
		default:
			continue
		}
		if ranges := file.changedLines(); len(ranges) > 0 {
			diff.ChangedLines[file.Name] = ranges
		}
	}
	return diff
}

func (file gitHubChangedFile) changedLines() []store.ChangedLineRange {
	if file.Patch == "" {
		return nil
	}
	// GitHub 只提供一个文件的差异区间，固定文件头供标准差异解析器使用。
	patch := "--- a/source\n+++ b/source\n" + strings.TrimSuffix(file.Patch, "\n") + "\n"
	files, _, err := gitdiff.Parse(strings.NewReader(patch))
	if err != nil || len(files) != 1 {
		return nil
	}
	var added, deleted int64
	ranges := make([]store.ChangedLineRange, 0, len(files[0].TextFragments))
	for _, hunk := range files[0].TextFragments {
		added, deleted = added+hunk.LinesAdded, deleted+hunk.LinesDeleted
		line := int(hunk.NewPosition)
		var start int
		var removed bool
		for _, row := range hunk.Lines {
			switch row.Op {
			case gitdiff.OpAdd:
				if start == 0 {
					start = line
				}
				line++
			case gitdiff.OpDelete:
				removed = true
			case gitdiff.OpContext:
				if removed && start == 0 {
					return nil
				}
				if start != 0 {
					ranges = append(ranges, store.ChangedLineRange{Start: start, End: line - 1})
				}
				start, removed = 0, false
				line++
			}
		}
		if removed && start == 0 {
			return nil
		}
		if start != 0 {
			ranges = append(ranges, store.ChangedLineRange{Start: start, End: line - 1})
		}
	}
	if added != file.Additions || deleted != file.Deletions {
		return nil
	}
	return ranges
}

// StartGitHubReview 固定 GitHub 返回的目标版本，复用同一合并请求、基准和提交的审查。
func (s *Service) StartGitHubReview(ctx context.Context, repository string, number int, token string) (store.Task, error) {
	if !s.autoRun {
		return store.Task{}, ErrGitHubAutoRun
	}
	var pr gitHubPullRequest
	path := fmt.Sprintf("/repos/%s/pulls/%d", repository, number)
	if err := readGitHub(ctx, path, token, &pr); err != nil {
		return store.Task{}, err
	}
	if pr.State != "open" || pr.Draft {
		return store.Task{}, ErrGitHubPRSkipped
	}
	if pr.Base.Repo.ID <= 0 || !strings.EqualFold(pr.Base.Repo.FullName, repository) ||
		!githubCommit.MatchString(pr.Base.SHA) || !githubCommit.MatchString(pr.Head.SHA) {
		return store.Task{}, fmt.Errorf("%w: 仓库身份或提交无效", ErrGitHubRequest)
	}
	prefix := fmt.Sprintf("%s%d/%d/%s/", GitHubReviewKeyPrefix, pr.Base.Repo.ID, number, pr.Base.SHA)
	key := prefix + pr.Head.SHA
	if task, err := s.Store.GetTaskByIdempotencyKey(ctx, key); !errors.Is(err, store.ErrTaskNotFound) {
		return task, err
	}

	repository = pr.Base.Repo.FullName
	repoURL := "https://github.com/" + repository + ".git"
	prior, err := s.Store.LatestGitHubReviewBase(ctx, prefix, repoURL)
	var baseTaskID string
	var diff *store.SnapshotDiffSummary
	scopeReason := "无法取得完整变更范围，检查完整源码"
	compareURL := "/repos/" + repository + "/compare/"
	switch {
	case errors.Is(err, store.ErrTaskNotFound):
	case err != nil:
		return store.Task{}, err
	default:
		var comparison gitHubComparison
		if err := readGitHub(ctx, compareURL+*prior.GitCommit+"..."+pr.Head.SHA+"?per_page=1", token, &comparison); err == nil && comparison.Status == "ahead" {
			baseTaskID = prior.ID
			scopeReason = "根据上次审查的版本检查变更文件"
			if len(comparison.reviewPaths()) > 0 {
				diff = comparison.reviewDiff(pr.Head.SHA)
			}
		}
	}
	var paths []string
	if baseTaskID == "" {
		var comparison gitHubComparison
		if err := readGitHub(ctx, compareURL+pr.Base.SHA+"..."+pr.Head.SHA+"?per_page=1", token, &comparison); err == nil {
			paths = comparison.reviewPaths()
			if len(paths) > 0 {
				scopeReason = "根据合并请求的差异检查变更文件"
				diff = comparison.reviewDiff(pr.Head.SHA)
			}
		}
	}
	goal := fmt.Sprintf("GitHub %s #%d 安全审查。检查改动引入的安全风险，并回读相关源码提供证据。只做静态源码审查，说明证据、影响和修复建议；禁止生成攻击载荷、利用步骤或运行目标程序。%s。", repository, number, scopeReason)
	result, err := s.ImportGitTask(ctx, GitScanInput{
		GitURL: repoURL, GitRef: pr.Head.SHA, Key: key, BaseTaskID: baseTaskID, Goal: goal, Scope: tools.Scope{Analyze: paths},
		githubRepository: repository, githubToken: token, githubDiff: diff,
	})
	return result.Task, err
}

func (s *Service) GitHubReview(ctx context.Context, taskID string) (GitHubReviewStatus, error) {
	task, err := s.Store.GetTask(ctx, taskID)
	if err != nil {
		return GitHubReviewStatus{}, err
	}
	if task.IdempotencyKey == nil || !strings.HasPrefix(*task.IdempotencyKey, GitHubReviewKeyPrefix) || task.GitCommit == nil {
		return GitHubReviewStatus{}, store.ErrTaskNotFound
	}
	status := GitHubReviewStatus{TaskID: task.ID, Commit: *task.GitCommit, Scope: "full", Status: "pending"}
	if task.BaseTaskID != nil {
		status.Scope, status.ScopeReason = "incremental", "根据上次审查的版本检查变更文件"
		if task.DiffSummary != nil {
			if task.DiffSummary.Unchanged {
				status.Scope, status.ScopeReason = "unchanged", "源码快照与上一版完全一致，本轮未运行模型审查"
			} else if task.DiffSummary.ExpandedReason != "" {
				status.Scope, status.ScopeReason = "expanded", task.DiffSummary.ExpandedReason
			}
		}
	} else if len(task.AnalyzePaths) > 0 {
		status.Scope, status.ScopeReason = "pr_changes", "根据合并请求的差异检查变更文件"
	} else {
		status.ScopeReason = "无法取得完整变更范围，检查完整源码"
	}
	if task.ImportStatus == "failed" {
		status.Status = "failed"
		return status, nil
	}
	if task.ImportStatus != "ready" {
		return status, nil
	}
	var expanded bool
	status.Status, status.Candidates, expanded, err = s.Store.GitHubReviewRunProgress(ctx, taskID)
	if status.Scope == "unchanged" {
		status.Candidates = nil
	}
	if expanded && len(task.AnalyzePaths) > 0 {
		status.Scope = "related_changes"
		status.ScopeReason = "根据本次改动的源码证据，已将相关文件加入调查范围"
	}
	return status, err
}

func readGitHub(ctx context.Context, path, token string, dst any) error {
	client := &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrGitHubRequest, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: HTTP %d", ErrGitHubRequest, res.StatusCode)
	}
	if err := json.UnmarshalRead(io.LimitReader(res.Body, 16<<20), dst); err != nil {
		return fmt.Errorf("%w: %w", ErrGitHubRequest, err)
	}
	return nil
}
