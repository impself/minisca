package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
	"github.com/impself/minisca/internal/workspace"
)

var (
	// ErrBaseTaskNotReady 表示指定的增量基线会话不存在或快照尚未就绪。
	ErrBaseTaskNotReady = errors.New("base task not found or not ready")
	// ErrNoChangedFiles 表示新快照相对基线没有新增或修改文件，无需启动模型审查。
	ErrNoChangedFiles = errors.New("no added or modified files compared with base task")
)

func diffSnapshots(baseFiles, headFiles []workspace.FileEntry) (added, modified, deleted []string) {
	baseMap := make(map[string]string, len(baseFiles))
	for _, f := range baseFiles {
		baseMap[f.Path] = f.SHA256
	}
	headMap := make(map[string]struct{}, len(headFiles))
	added = []string{}
	modified = []string{}
	deleted = []string{}

	for _, f := range headFiles {
		headMap[f.Path] = struct{}{}
		prevHash, existed := baseMap[f.Path]
		if !existed {
			added = append(added, f.Path)
		} else if prevHash != f.SHA256 {
			modified = append(modified, f.Path)
		}
	}
	for _, f := range baseFiles {
		if _, exists := headMap[f.Path]; !exists {
			deleted = append(deleted, f.Path)
		}
	}
	sort.Strings(added)
	sort.Strings(modified)
	sort.Strings(deleted)
	return added, modified, deleted
}

func buildIncrementalDiff(
	ctx context.Context,
	baseTask store.Task,
	baseFiles []workspace.FileEntry,
	headSnap *workspace.Snapshot,
	headTaskDir string,
	headCommit string,
	denyRead []string,
) (*store.SnapshotDiffSummary, []string, error) {
	added, modified, deleted := diffSnapshots(baseFiles, headSnap.Files)
	changed := make([]string, 0, len(added)+len(modified))
	changed = append(changed, added...)
	changed = append(changed, modified...)
	sort.Strings(changed)
	if len(changed) == 0 {
		return nil, nil, ErrNoChangedFiles
	}

	diff := &store.SnapshotDiffSummary{
		BaseTaskID: baseTask.ID,
		HeadCommit: headCommit,
		Added:      added,
		Modified:   modified,
		Deleted:    deleted,
	}
	if baseTask.GitCommit != nil {
		diff.BaseCommit = *baseTask.GitCommit
	}

	diff.AffectedEntrypoints, diff.AffectedEntrypointsStatus = affectedEntrypoints(ctx, filepath.Join(headTaskDir, "source"), headSnap.Files, changed, denyRead)
	return diff, slices.Clone(changed), nil
}

// affectedEntrypoints 在可读的变更文件上识别入口，尊重 deny_read_paths。
// 截断优先于不完整；任一步失败时不给出入口和状态，页面据此显示完整性未知。
func affectedEntrypoints(ctx context.Context, sourceDir string, files []workspace.FileEntry, changed, denyRead []string) ([]store.AffectedEntrypoint, string) {
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return nil, ""
	}
	svc, err := tools.NewService(root, files, tools.Scope{Analyze: changed, DenyRead: denyRead}, "")
	if err != nil {
		_ = root.Close()
		return nil, ""
	}
	defer svc.Close()
	surface, err := svc.AttackSurface(ctx, tools.AttackSurfaceQuery{Limit: tools.MaxAttackSurfaceLimit, AnalyzeOnly: true})
	if err != nil {
		return nil, ""
	}
	status := "incomplete"
	switch {
	case surface.Truncated:
		status = "truncated"
	case surface.Complete:
		status = "complete"
	}
	var entrypoints []store.AffectedEntrypoint
	for _, ep := range surface.Entrypoints {
		entrypoints = append(entrypoints, store.AffectedEntrypoint{
			ID:            ep.ID,
			Kind:          ep.Kind,
			Method:        ep.Method,
			Route:         ep.Route,
			HandlerSymbol: ep.HandlerSymbol,
			Path:          ep.Path,
			Start:         ep.Start,
			End:           ep.End,
		})
	}
	return entrypoints, status
}

func formatIncrementalGoalHint(diff *store.SnapshotDiffSummary) string {
	if diff == nil {
		return ""
	}
	return fmt.Sprintf("\n增量复审范围：相对基线任务 %s，共新增 %d 个文件、修改 %d 个文件、删除 %d 个文件；分析对象已自动限定为变更文件，其余未变更文件作为辅助只读上下文供回读核对。",
		diff.BaseTaskID, len(diff.Added), len(diff.Modified), len(diff.Deleted))
}
