package store

import (
	"context"
	"fmt"
)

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

func (s *Store) ReviewJSON(ctx context.Context, id string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx, `SELECT jsonb_pretty(to_jsonb(r)) FROM review_runs r WHERE id=$1`, id).Scan(&out)
	return out, err
}
