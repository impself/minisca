package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Run 是 review_runs 的查询视图：会话详情展示运行编号、状态、补充重点
// 与起止时间。
type Run struct {
	ID         string
	Status     string
	Focus      string
	StartedAt  time.Time
	FinishedAt *time.Time
}

// TaskRuns 按启动时间倒序返回任务的全部运行。
func (s *Store) TaskRuns(ctx context.Context, task string) ([]Run, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, status, focus, started_at, finished_at
		 FROM review_runs WHERE task_id=$1::uuid
		 ORDER BY started_at DESC, id DESC`, task)
	if err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	defer rows.Close()

	var runs []Run
	for rows.Next() {
		var r Run
		if err := rows.Scan(&r.ID, &r.Status, &r.Focus, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, fmt.Errorf("scan run: %w", err)
		}
		runs = append(runs, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list runs of task %s: %w", task, err)
	}
	return runs, nil
}

// ErrRunAlreadyRunning 表示任务已有进行中的运行（部分唯一索引冲突）。
var ErrRunAlreadyRunning = errors.New("run already in progress for task")

// StartReview 创建一条 running 运行；任务已有进行中的运行时返回
// ErrRunAlreadyRunning。
func (s *Store) StartReview(ctx context.Context, task, digest, model, focus, parentRunID string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `WITH task AS (
			UPDATE tasks SET start_pending=false
			WHERE id=$1 AND source_digest=$2 AND import_status='ready' RETURNING id, source_digest
		)
		INSERT INTO review_runs(task_id,snapshot_digest,model,status,focus,parent_run_id)
		SELECT id,source_digest,$3,'running',$4,NULLIF($5,'')::uuid FROM task RETURNING id`,
		task, digest, model, focus, parentRunID).Scan(&id)
	if err != nil {
		// running 状态上的部分唯一索引是并发提交的最终防线（23505）。
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return "", ErrRunAlreadyRunning
		}
	}
	return id, err
}

// ReviewExportJSON 导出一次运行的完整记录：run 行、本运行归属的模型调用
// 账本（按 run_id 过滤；迁移前的历史调用无归属，不出现在任何运行导出中）
// 与人工标注，供 CLI 复导出与跨记录核对。运行不存在时返回 ErrTaskNotFound
// （与 GetTask 同一口径，避免驱动错误类型泄漏到上层）。
func (s *Store) ReviewExportJSON(ctx context.Context, id string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx, `
		SELECT jsonb_pretty(jsonb_build_object(
			'run', to_jsonb(r),
			'model_calls', COALESCE(
				(SELECT jsonb_agg(m ORDER BY m.created_at, m.call_id)
				 FROM model_calls m WHERE m.run_id = r.id),
				'[]'::jsonb),
			'annotations', COALESCE(
				(SELECT jsonb_agg(jsonb_build_object(
					'kind', a.kind, 'item_index', a.item_index,
					'verdict', a.verdict, 'note', a.note) ORDER BY a.kind, a.item_index)
				 FROM candidate_annotations a WHERE a.run_id = r.id),
				'[]'::jsonb)
		)) FROM review_runs r WHERE id=$1`, id).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("%w: run %s", ErrTaskNotFound, id)
	}
	return out, err
}
