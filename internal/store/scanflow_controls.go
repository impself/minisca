package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	ErrRunControlConflict = errors.New("run state or generation does not allow this operation")
	ErrNotScanFlow        = errors.New("run is not managed by ScanFlow")
)

type ScanFlowControl struct {
	RunID        string `json:"run_id"`
	Generation   int    `json:"generation"`
	Status       string `json:"status"`
	ControlState string `json:"control_state"`
}

// ControlScanFlow 按当前代次执行控制操作。恢复复制已提交的工作图，
// 保留完成结果和剩余依赖计数，只重新派发新代次中尚需执行的工作项。
func (s *Store) ControlScanFlow(ctx context.Context, scanID, runID, action string, expected int) (ScanFlowControl, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ScanFlowControl{}, err
	}
	defer tx.Rollback(ctx)

	// 同一会话的控制事件串行分配序号；此锁允许 Worker 写入引用 tasks 的终态事件。
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, scanID); err != nil {
		return ScanFlowControl{}, err
	}
	state := ScanFlowControl{RunID: runID}
	var managed bool
	err = tx.QueryRow(ctx, `SELECT r.generation, r.status, r.control_state,
		EXISTS (SELECT 1 FROM work_items w WHERE w.run_id = r.id AND w.generation = r.generation)
		FROM review_runs r WHERE r.id = $1::uuid AND r.task_id = $2::uuid FOR UPDATE`,
		runID, scanID).Scan(&state.Generation, &state.Status, &state.ControlState, &managed)
	if errors.Is(err, pgx.ErrNoRows) {
		return ScanFlowControl{}, ErrRunNotFound
	}
	if err != nil {
		return ScanFlowControl{}, err
	}
	if !managed {
		return ScanFlowControl{}, ErrNotScanFlow
	}
	if action == "resume" && state.Generation-1 == expected && state.Status == "running" && state.ControlState == "active" {
		return state, nil
	}
	if state.Generation != expected {
		return ScanFlowControl{}, ErrRunControlConflict
	}

	var event, reason string
	switch action {
	case "pause":
		if state.Status == "paused" && state.ControlState == "paused" {
			return state, nil
		}
		if state.Status != "running" || state.ControlState != "active" {
			return ScanFlowControl{}, ErrRunControlConflict
		}
		state.Status, state.ControlState, event, reason = "paused", "paused", "run.paused", "user_paused"
	case "resume":
		if state.Status != "paused" || state.ControlState != "paused" {
			return ScanFlowControl{}, ErrRunControlConflict
		}
		if err := resumeScanFlowGeneration(ctx, tx, runID, expected); err != nil {
			return ScanFlowControl{}, err
		}
		state.Generation++
		state.Status, state.ControlState, event = "running", "active", "run.resumed"
	case "cancel":
		if state.Status == "failed" && state.ControlState == "cancelled" {
			return state, nil
		}
		if state.Status != "running" && state.Status != "paused" {
			return ScanFlowControl{}, ErrRunControlConflict
		}
		if err := cancelUnfinishedGeneration(ctx, tx, runID, expected); err != nil {
			return ScanFlowControl{}, err
		}
		state.Status, state.ControlState, event = "failed", "cancelled", "run.finished"
	default:
		return ScanFlowControl{}, fmt.Errorf("invalid ScanFlow control action %q", action)
	}

	_, err = tx.Exec(ctx, `UPDATE review_runs
		SET generation = $2, status = $3, control_state = $4, pause_reason = $5,
		    failure = CASE WHEN $4 = 'cancelled' THEN $6 ELSE NULL END,
		    finished_at = CASE WHEN $4 = 'cancelled' THEN now() END
		WHERE id = $1::uuid`, runID, state.Generation, state.Status, state.ControlState, reason, manualCancelFailure)
	if err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.ConstraintName == "review_runs_one_running_idx" {
			return ScanFlowControl{}, ErrRunAlreadyRunning
		}
		return ScanFlowControl{}, err
	}
	if err := emitEvent(ctx, tx, scanID, event, map[string]any{
		"run_id": runID, "status": state.Status, "control_state": state.ControlState, "generation": state.Generation, "reason": reason,
	}); err != nil {
		return ScanFlowControl{}, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, scanFlowWorkChannel, runID); err != nil {
		return ScanFlowControl{}, err
	}
	return state, tx.Commit(ctx)
}

func resumeScanFlowGeneration(ctx context.Context, tx pgx.Tx, runID string, generation int) error {
	// 人工暂停打断的尝试不消耗一次重试；旧领取仍留在历史代次中供查询。
	if _, err := tx.Exec(ctx, `INSERT INTO work_items
		(scan_id, run_id, kind, work_key, generation, status, pending_deps, payload, result, attempt, max_attempts,
		 started_at, finished_at, owner_id)
		SELECT scan_id, run_id, kind, work_key, $3,
		       CASE WHEN status = 'succeeded' THEN 'succeeded'
		            WHEN pending_deps > 0 THEN 'waiting_deps' ELSE 'ready' END,
		       pending_deps, payload, result,
		       CASE WHEN status = 'running' THEN GREATEST(attempt - 1, 0) ELSE attempt END, max_attempts,
		       CASE WHEN status = 'succeeded' THEN started_at END,
		       CASE WHEN status = 'succeeded' THEN finished_at END,
		       CASE WHEN status = 'succeeded' THEN owner_id END
		FROM work_items WHERE run_id = $1::uuid AND generation = $2`, runID, generation, generation+1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO work_deps (run_id, generation, upstream_id, downstream_id)
		SELECT d.run_id, $3, nu.id, nd.id FROM work_deps d
		JOIN work_items ou ON ou.id = d.upstream_id
		JOIN work_items od ON od.id = d.downstream_id
		JOIN work_items nu ON nu.run_id = d.run_id AND nu.generation = $3 AND nu.work_key = ou.work_key
		JOIN work_items nd ON nd.run_id = d.run_id AND nd.generation = $3 AND nd.work_key = od.work_key
		WHERE d.run_id = $1::uuid AND d.generation = $2`, runID, generation, generation+1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO outbox_events (work_id, run_id, generation, topic)
		SELECT id, run_id, generation, 'work.ready' FROM work_items
		WHERE run_id = $1::uuid AND generation = $2 AND status = 'ready'
		ORDER BY work_key`, runID, generation+1); err != nil {
		return err
	}
	return cancelUnfinishedGeneration(ctx, tx, runID, generation)
}

func cancelUnfinishedGeneration(ctx context.Context, tx pgx.Tx, runID string, generation int) error {
	_, err := tx.Exec(ctx, `UPDATE work_items SET status = 'cancelled', updated_at = now(), finished_at = clock_timestamp()
		WHERE run_id = $1::uuid AND generation = $2
		  AND status IN ('waiting_deps', 'ready', 'running', 'retry_wait')`, runID, generation)
	return err
}
