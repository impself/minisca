package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Run 是 review_runs 的查询视图：会话详情展示运行编号、状态与起止时间。
type Run struct {
	ID         string
	Status     string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// TaskRuns 按启动时间倒序返回任务的全部运行。
func (s *Store) TaskRuns(ctx context.Context, task string) ([]Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, status, started_at, finished_at
		 FROM review_runs WHERE task_id=$1::uuid
		 ORDER BY started_at DESC, id DESC`, task)
	if err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	defer rows.Close()

	var runs []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Status, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	return runs, nil
}

func (s *Store) StartReview(ctx context.Context, task, digest, model string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `INSERT INTO review_runs(task_id,snapshot_digest,model,status)
		SELECT id,source_digest,$3,'running' FROM tasks
		WHERE id=$1 AND source_digest=$2 AND import_status='ready' RETURNING id`, task, digest, model).Scan(&id)
	return id, err
}

func (s *Store) FinishReview(ctx context.Context, id, status string, report []byte, failure *string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE review_runs SET status=$2,report=$3::jsonb,failure=$4,finished_at=now()
		WHERE id=$1 AND status='running'`, id, status, string(report), failure)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("review is no longer running: %s", id)
	}
	return nil
}

// ReviewExportJSON 导出一次运行的完整记录：run 行与该任务的全部模型
// 调用账本，供 CLI 复导出与跨记录核对。运行不存在时返回 ErrTaskNotFound
// （与 GetTask 同一口径，避免驱动错误类型泄漏到上层）。
func (s *Store) ReviewExportJSON(ctx context.Context, id string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx, `
		SELECT jsonb_pretty(jsonb_build_object(
			'run', to_jsonb(r),
			'model_calls', COALESCE(
				(SELECT jsonb_agg(m ORDER BY m.created_at, m.call_id)
				 FROM model_calls m WHERE m.scan_id = r.task_id),
				'[]'::jsonb)
		)) FROM review_runs r WHERE id=$1`, id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: run %s", ErrTaskNotFound, id)
	}
	return out, err
}
