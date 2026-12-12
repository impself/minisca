package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/store"
	"github.com/impself/minisca/internal/tools"
)

type gitHubScopeExpansion struct {
	Paths  []string    `json:"paths"`
	Reason string      `json:"reason"`
	Refs   []reportRef `json:"refs"`
}

func (s *Service) validateGitHubExpansion(ctx context.Context, lease scanflow.Lease, scope tools.Scope, focus []string, sub scanFlowSpawnedSubtask) ([]string, error) {
	if strings.TrimSpace(sub.OpenQuestion) == "" || len(sub.TargetPaths) == 0 {
		return nil, nil
	}
	readPaths := make(map[string]bool, len(sub.BasisRefs))
	for _, ref := range sub.BasisRefs {
		if _, err := uuid.Parse(ref.EvidenceID); err != nil || ref.Start < 1 || ref.End < ref.Start {
			return nil, nil
		}
		allowed, _ := scope.ReadAccess(ref.Path)
		if !allowed {
			return nil, nil
		}
		evidence, err := s.Store.GetEvidence(ctx, lease.Run.ScanID, lease.Run.RunID, ref.EvidenceID)
		if errors.Is(err, store.ErrEvidenceNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if evidence.Path != ref.Path || evidence.StartLine > ref.Start || evidence.EndLine < ref.End {
			return nil, nil
		}
		byParent, err := s.Store.EvidenceReadByWork(ctx, lease.Run.RunID, ref.EvidenceID, "worker", lease.WorkKey)
		if err != nil || !byParent {
			return nil, err
		}
		readPaths[ref.Path] = true
	}
	if !slices.ContainsFunc(focus, func(path string) bool { return readPaths[path] }) {
		return nil, nil
	}
	var paths []string
	for _, path := range sub.TargetPaths {
		if !readPaths[path] {
			return nil, nil
		}
		if _, role := scope.ReadAccess(path); role == tools.RoleAuxiliary {
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func (s *Service) planGitHubChanges(ctx context.Context, details TaskDetails, lease scanflow.Lease, scope tools.Scope) ([]map[string]any, error) {
	var changedLines map[string][]store.ChangedLineRange
	if details.Task.DiffSummary != nil {
		changedLines = details.Task.DiffSummary.ChangedLines
	}
	source, err := s.openSourceTools(details, scope, "")
	if err != nil {
		return nil, err
	}
	defer source.Close()

	var handoffs []map[string]any
	for paths := range slices.Chunk(scope.Analyze, 4) {
		var question strings.Builder
		question.WriteString("从以下 Git 改动开始，核对新版源码新增的安全风险。回读有调用或数据关系的文件，核对入口、权限和保护条件；需要把关联文件作为调查对象时，调用 spawn_subtask 说明关联的改动和缺少的证据，并提供已读源码引用。")
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			ranges := changedLines[path]
			if len(ranges) == 0 {
				fmt.Fprintf(&question, "\n- %s：缺少完整行区间，检查整个文件。", path)
				continue
			}
			fmt.Fprintf(&question, "\n- %s：", path)
			for _, span := range ranges {
				fmt.Fprintf(&question, " %d-%d", span.Start, span.End)
			}
			defs, err := source.Symbols(tools.SymbolsQuery{Path: path, Mode: "definitions", Limit: tools.MaxSymbolsLimit})
			if err != nil {
				return nil, fmt.Errorf("读取变更文件的符号 %q：%w", path, err)
			}
			if defs.Truncated || defs.UnsupportedFiles > 0 {
				continue
			}
			for _, item := range defs.Items {
				if slices.ContainsFunc(ranges, func(span store.ChangedLineRange) bool {
					return item.Start <= span.End && item.End >= span.Start
				}) {
					fmt.Fprintf(&question, "；关联定义 %s (%d-%d)", item.Symbol, item.Start, item.End)
				}
			}
		}
		handoffs = append(handoffs, map[string]any{
			"run_id": lease.Run.RunID, "snapshot_id": lease.SnapshotDigest,
			"open_question": question.String(),
			"change_scoped": true,
			"scope":         map[string]any{"focus_files": paths},
		})
	}
	return handoffs, nil
}
