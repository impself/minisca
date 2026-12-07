package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// FindingDraftSource 是技能草稿生成所需的持久化候选摘要与人工判定（单次只读查询）。
type FindingDraftSource struct {
	CandidateRaw []byte
	Verdict      string
}

// FindingForSkillDraft 查询指定运行的第 index 条候选及其人工判定；
// 运行不匹配或报告缺少该下标时返回 ErrEvidenceNotFound。
func (s *Store) FindingForSkillDraft(ctx context.Context, scanID, runID string, index int) (FindingDraftSource, error) {
	var raw []byte
	var verdict string
	err := s.pool.QueryRow(ctx, `
		SELECT r.report->'candidates'->$3::int,
		       COALESCE(a.verdict, '')
		FROM review_runs r
		LEFT JOIN candidate_annotations a
		  ON a.run_id = r.id AND a.kind = 'candidate' AND a.item_index = $3::int
		WHERE r.id = $1::uuid AND r.task_id = $2::uuid`,
		runID, scanID, index).Scan(&raw, &verdict)
	if errors.Is(err, pgx.ErrNoRows) || len(raw) == 0 {
		return FindingDraftSource{}, fmt.Errorf("%w: finding %d of run %s", ErrEvidenceNotFound, index, runID)
	}
	if err != nil {
		return FindingDraftSource{}, fmt.Errorf("load finding %d of run %s: %w", index, runID, err)
	}
	return FindingDraftSource{CandidateRaw: raw, Verdict: verdict}, nil
}

// Annotation 是一条人工判定：候选（确认／误报）或排除项（排除正确／
// 有误）。同键重复提交覆盖原判定。
type Annotation struct {
	Kind    string `json:"kind"`
	Index   int    `json:"item_index"`
	Verdict string `json:"verdict"`
	Note    string `json:"note"`
}

var annotationVerdicts = map[string]map[string]bool{
	"candidate": {"confirmed": true, "false_positive": true},
	"excluded":  {"correct": true, "incorrect": true},
}

// UpsertAnnotation 保存或覆盖一条人工标注；kind 与 verdict 的合法组合
// 在入口层校验。INSERT 经 run 归属校验：URL 会话与运行不匹配时不落库。
func (s *Store) UpsertAnnotation(ctx context.Context, scanID, runID string, a Annotation) error {
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO candidate_annotations (run_id, kind, item_index, verdict, note)
		 SELECT $1::uuid, $2, $3, $4, $5 FROM review_runs
		 WHERE id = $1::uuid AND task_id = $6::uuid
		 ON CONFLICT (run_id, kind, item_index)
		 DO UPDATE SET verdict = EXCLUDED.verdict, note = EXCLUDED.note, annotated_at = now()`,
		runID, a.Kind, a.Index, a.Verdict, a.Note, scanID)
	if err != nil {
		return fmt.Errorf("upsert annotation of run %s: %w", runID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: run %s in scan %s", ErrEvidenceNotFound, runID, scanID)
	}
	return nil
}

// ReportItemCount 返回运行报告中一类条目（candidate 或 excluded）的个数，
// 供标注入口校验条目下标。运行不存在或不属于该会话时返回 ErrEvidenceNotFound。
func (s *Store) ReportItemCount(ctx context.Context, scanID, runID, kind string) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx,
		`SELECT jsonb_array_length(coalesce(report->CASE $2 WHEN 'candidate' THEN 'candidates' ELSE 'excluded' END, '[]'::jsonb))
		 FROM review_runs WHERE id=$1::uuid AND task_id=$3::uuid`, runID, kind, scanID).Scan(&count)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("%w: run %s in scan %s", ErrEvidenceNotFound, runID, scanID)
	}
	if err != nil {
		return 0, fmt.Errorf("count %s items of run %s: %w", kind, runID, err)
	}
	return count, nil
}

// ValidAnnotation 判定 kind/verdict 组合是否合法。
func ValidAnnotation(kind, verdict string) bool {
	return annotationVerdicts[kind][verdict]
}
