package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func RecordGitHubScopeExpansion(ctx context.Context, tx pgx.Tx, scanID, runID string, paths []string) error {
	return emitEvent(ctx, tx, scanID, "run.scope_expanded", map[string]any{"run_id": runID, "paths": paths})
}

// LatestGitHubReviewBase 返回目标分支提交未变化时最近一次完成的技术审查。
func (s *Store) LatestGitHubReviewBase(ctx context.Context, prefix, repoURL string) (Task, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+taskColumns+`
		FROM tasks WHERE idempotency_key LIKE $1 || '%' AND git_url = $2 AND git_commit IS NOT NULL
		AND import_status = 'ready' AND EXISTS (
			SELECT 1 FROM review_runs r WHERE r.task_id = tasks.id AND r.status = 'completed'
			AND r.business_context IS NULL AND r.report->>'stop_reason' = 'model_concluded'
		)
		ORDER BY created_at DESC, id DESC LIMIT 1`, prefix, repoURL)
	task, err := scanTask(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Task{}, ErrTaskNotFound
	}
	return task, err
}

func (s *Store) GitHubBaselineReport(ctx context.Context, taskID string) (string, []byte, []int, error) {
	var runID string
	var report []byte
	var confirmed []int
	err := s.pool.QueryRow(ctx, `
		SELECT r.id::text, r.report, ARRAY(
			SELECT a.item_index FROM candidate_annotations a
			WHERE a.run_id = r.id AND a.kind = 'candidate' AND a.verdict = 'confirmed'
			ORDER BY a.item_index
		)
		FROM review_runs r
		WHERE r.task_id = $1::uuid AND r.status = 'completed' AND r.business_context IS NULL
		  AND r.report->>'stop_reason' = 'model_concluded'
		ORDER BY r.started_at, r.id LIMIT 1`, taskID).Scan(&runID, &report, &confirmed)
	return runID, report, confirmed, err
}

// GitHubReviewRunProgress 只读取导入后自动创建的首次审查，人工续审单独记录。
func (s *Store) GitHubReviewRunProgress(ctx context.Context, taskID string) (string, *int, bool, error) {
	var status string
	var candidates *int
	var expanded bool
	err := s.pool.QueryRow(ctx, `SELECT
		COALESCE(r.status, CASE WHEN t.start_pending THEN 'pending' ELSE 'failed' END),
		CASE WHEN r.status = 'completed' AND jsonb_typeof(r.report->'candidates') = 'array'
			THEN jsonb_array_length(r.report->'candidates') END,
		EXISTS (SELECT 1 FROM work_items w WHERE w.run_id = r.id AND w.generation = r.generation AND w.payload ? 'scope_expansion')
		FROM tasks t LEFT JOIN LATERAL (
			SELECT id, generation, status, report FROM review_runs WHERE task_id = t.id ORDER BY started_at, id LIMIT 1
		) r ON true WHERE t.id = $1::uuid`, taskID).Scan(&status, &candidates, &expanded)
	return status, candidates, expanded, err
}
