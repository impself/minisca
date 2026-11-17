package store

import (
	"context"
	"fmt"
)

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

// ValidAnnotation 判定 kind/verdict 组合是否合法。
func ValidAnnotation(kind, verdict string) bool {
	return annotationVerdicts[kind][verdict]
}

// RunAnnotations 返回一次运行的全部人工标注（导出与页面刷新用）。
func (s *Store) RunAnnotations(ctx context.Context, runID string) ([]Annotation, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT kind, item_index, verdict, note FROM candidate_annotations
		 WHERE run_id = $1::uuid ORDER BY kind, item_index`, runID)
	if err != nil {
		return nil, fmt.Errorf("list annotations of run %s: %w", runID, err)
	}
	defer rows.Close()
	var out []Annotation
	for rows.Next() {
		var a Annotation
		if err := rows.Scan(&a.Kind, &a.Index, &a.Verdict, &a.Note); err != nil {
			return nil, fmt.Errorf("scan annotation: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
