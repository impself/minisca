package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrRunNotPaused 表示目标运行不存在或当前不处于 paused 状态。
var ErrRunNotPaused = errors.New("run is not paused")

// manualCancelFailure 是用户手动中止审查时写入 review_runs.failure 的文案，
// 单进程运行与 ScanFlow 两条中止路径共用。
const manualCancelFailure = "用户手动中止审查"

// RunReportResult 是 FinishRunReport 终态事务的输出。
type RunReportResult struct {
	Status   string
	Report   []byte
	Previous bool // true 表示重复完成，返回既有记录
}

// FinishRunReport 在同一事务保存运行终态（报告与结束状态）与唯一的
// run.finished 事件。重复完成返回既有记录（幂等），内容冲突由
// status='running' 守卫拒绝改写。
func (s *Store) FinishRunReport(ctx context.Context, runID, status string, report []byte, failure *string) (RunReportResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RunReportResult{}, err
	}
	defer tx.Rollback(ctx)

	res, err := FinishRunReportTx(ctx, tx, runID, status, report, failure)
	if err != nil || res.Previous {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RunReportResult{}, err
	}
	return res, nil
}

func (s *Store) CancelRunReport(ctx context.Context, scanID, runID string) (RunReportResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RunReportResult{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, scanID); err != nil {
		return RunReportResult{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE review_runs SET control_state = 'cancelled'
		WHERE id = $1::uuid AND task_id = $2::uuid AND status = 'running'
		  AND NOT EXISTS (SELECT 1 FROM work_items WHERE run_id = review_runs.id)`, runID, scanID)
	if err != nil {
		return RunReportResult{}, err
	}
	if tag.RowsAffected() == 0 {
		return RunReportResult{}, ErrRunControlConflict
	}
	reason := manualCancelFailure
	res, err := finishRunReportTx(ctx, tx, runID, "failed", "cancelled", []byte(`{}`), &reason)
	if err != nil {
		return RunReportResult{}, err
	}
	return res, tx.Commit(ctx)
}

// FinishRunReportTx 在调用方的事务内保存运行终态与唯一的 run.finished 事件，
// 用于需要与其他写入一起提交或一起撤销的路径。运行已不在 running 时不追加事件，
// 返回既有记录且 Previous 为 true，由调用方决定如何处理。
func FinishRunReportTx(ctx context.Context, tx pgx.Tx, runID, status string, report []byte, failure *string) (RunReportResult, error) {
	return finishRunReportTx(ctx, tx, runID, status, "", report, failure)
}

func finishRunReportTx(ctx context.Context, tx pgx.Tx, runID, status, controlState string, report []byte, failure *string) (RunReportResult, error) {
	if status != "completed" && status != "failed" {
		return RunReportResult{}, fmt.Errorf("invalid terminal status %q", status)
	}

	tag, err := tx.Exec(ctx,
		`UPDATE review_runs SET status=$2, report=$3::jsonb, failure=$4, finished_at=now()
		 WHERE id=$1::uuid AND status='running'`,
		runID, status, sanitizePGJSON(report), failure)
	if err != nil {
		return RunReportResult{}, err
	}
	// 重复完成：读取并返回既有记录（不追加与原终态矛盾的第二个事件）。
	if tag.RowsAffected() == 0 {
		var prev RunReportResult
		if err := tx.QueryRow(ctx,
			`SELECT status, report FROM review_runs WHERE id=$1::uuid`, runID,
		).Scan(&prev.Status, &prev.Report); err != nil {
			return RunReportResult{}, err
		}
		prev.Previous = true
		return prev, nil
	}

	var runScanID string
	if err := tx.QueryRow(ctx,
		`SELECT task_id::text FROM review_runs WHERE id=$1::uuid`, runID).Scan(&runScanID); err != nil {
		return RunReportResult{}, err
	}
	payload := map[string]any{"run_id": runID, "status": status}
	if controlState != "" {
		payload["control_state"] = controlState
	}
	if err := emitEvent(ctx, tx, runScanID, "run.finished", payload); err != nil {
		return RunReportResult{}, err
	}
	// 通知 ScanFlow 本地池与单次运行等待器立即感知终态，避免等待兜底轮询。
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, scanFlowWorkChannel, runID); err != nil {
		return RunReportResult{}, err
	}
	return RunReportResult{Status: status, Report: report}, nil
}

// PauseRunReport 在同一事务保存因超预算触发暂停的阶段报告、暂停原因与 run.paused 事件。
// 不设置 finished_at，供用户决策后从检查点恢复或就此结束。
func (s *Store) PauseRunReport(ctx context.Context, runID, pauseReason string, report []byte) (RunReportResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RunReportResult{}, err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`UPDATE review_runs
		 SET status='paused', control_state='paused', report=$2::jsonb, pause_reason=$3, failure=NULL
		 WHERE id=$1::uuid AND status='running'`,
		runID, sanitizePGJSON(report), pauseReason)
	if err != nil {
		return RunReportResult{}, err
	}
	if tag.RowsAffected() == 0 {
		var prev RunReportResult
		if err := tx.QueryRow(ctx,
			`SELECT status, COALESCE(report, '{}'::jsonb) FROM review_runs WHERE id=$1::uuid`, runID,
		).Scan(&prev.Status, &prev.Report); err != nil {
			return RunReportResult{}, err
		}
		prev.Previous = true
		return prev, nil
	}

	var runScanID string
	if err := tx.QueryRow(ctx,
		`SELECT task_id::text FROM review_runs WHERE id=$1::uuid`, runID).Scan(&runScanID); err != nil {
		return RunReportResult{}, err
	}
	if err := emitEvent(ctx, tx, runScanID, "run.paused",
		map[string]any{"run_id": runID, "status": "paused", "reason": pauseReason}); err != nil {
		return RunReportResult{}, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, scanFlowWorkChannel, runID); err != nil {
		return RunReportResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RunReportResult{}, err
	}
	return RunReportResult{Status: "paused", Report: report}, nil
}

// ResumePausedRun 将处于 paused 状态的运行原子恢复为 running，写入 run.resumed 事件。
func (s *Store) ResumePausedRun(ctx context.Context, scanID, runID string) (Run, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Run{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, scanID); err != nil {
		return Run{}, err
	}
	var updated Run
	err = tx.QueryRow(ctx,
		`UPDATE review_runs
		 SET status = 'running', control_state = 'active', generation = generation + 1,
		     pause_reason = '',
		     failure = NULL,
		     max_calls = 0,
		     max_tokens = 0
		 WHERE id = $1::uuid AND task_id = $2::uuid AND status = 'paused'
		   AND NOT EXISTS (SELECT 1 FROM work_items w WHERE w.run_id = review_runs.id)
		 RETURNING id::text, status, focus, max_calls, max_tokens, pause_reason,
		           composed_goal, prior_findings, business_context, snapshot_digest, model, COALESCE(report, '{}'::jsonb),
		           started_at, finished_at, generation, control_state`,
		runID, scanID,
	).Scan(scanRunDest(&updated, nil, nil)...)
	if err != nil {
		if isUniqueViolation(err) {
			return Run{}, ErrRunAlreadyRunning
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return Run{}, ErrRunNotPaused
		}
		return Run{}, fmt.Errorf("resume paused run %s: %w", runID, err)
	}

	if err := emitEvent(ctx, tx, scanID, "run.resumed", map[string]any{
		"run_id": runID,
		"status": "running",
	}); err != nil {
		return Run{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Run{}, err
	}
	return updated, nil
}

// FinalizePausedRun 在用户选择不继续追加预算时，将 paused 运行落为 completed 终态并写入 run.finished。
func (s *Store) FinalizePausedRun(ctx context.Context, scanID, runID string) (RunReportResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RunReportResult{}, err
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `SELECT 1 FROM tasks WHERE id = $1::uuid FOR NO KEY UPDATE`, scanID); err != nil {
		return RunReportResult{}, err
	}
	var report []byte
	err = tx.QueryRow(ctx,
		`UPDATE review_runs
		 SET status = 'completed', control_state = 'active', pause_reason = '', failure = NULL, finished_at = now()
		 WHERE id = $1::uuid AND task_id = $2::uuid AND status = 'paused'
		   AND NOT EXISTS (SELECT 1 FROM work_items w WHERE w.run_id = review_runs.id)
		 RETURNING COALESCE(report, '{}'::jsonb)`,
		runID, scanID,
	).Scan(&report)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunReportResult{}, ErrRunNotPaused
	}
	if err != nil {
		return RunReportResult{}, fmt.Errorf("finalize paused run %s: %w", runID, err)
	}
	if err := emitEvent(ctx, tx, scanID, "run.finished", map[string]any{
		"run_id":         runID,
		"status":         "completed",
		"finalized_from": "paused",
	}); err != nil {
		return RunReportResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RunReportResult{}, err
	}
	return RunReportResult{Status: "completed", Report: report}, nil
}

// InterruptedRunIDs 返回仍为 running 且没有当前代次工作项的运行。
func (s *Store) InterruptedRunIDs(ctx context.Context) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT r.id::text FROM review_runs r WHERE r.status='running'
		 AND NOT EXISTS (SELECT 1 FROM work_items w WHERE w.run_id = r.id AND w.generation = r.generation)`)
	if err != nil {
		return nil, fmt.Errorf("find interrupted runs: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("find interrupted runs: %w", err)
	}
	return ids, nil
}

// FailInterruptedRuns 把运行标记为实例中断失败：未结算的模型请求置为 unknown，
// 并各写入一条 run.failed 事件。已离开 running 的运行跳过，材料保留待人工处理。
// executorLock 是单进程执行者持有的咨询锁：每条运行在取得该锁的事务内登记，
// 取不到说明仍有执行者在运行，本次及之后的运行保持原状。
func (s *Store) FailInterruptedRuns(ctx context.Context, runIDs []string, executorLock int64) ([]string, error) {
	var recovered []string
	for _, runID := range runIDs {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return recovered, err
		}
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, executorLock).Scan(&locked); err != nil {
			_ = tx.Rollback(ctx)
			return recovered, err
		}
		if !locked {
			_ = tx.Rollback(ctx)
			break
		}
		failure := "执行实例中断（进程终止），材料保留待人工处理"
		tag, err := tx.Exec(ctx,
			`UPDATE review_runs SET status='failed', failure=$2, finished_at=now()
			 WHERE id=$1::uuid AND status='running'`,
			runID, failure)
		if err != nil {
			_ = tx.Rollback(ctx)
			return recovered, err
		}
		if tag.RowsAffected() == 0 {
			_ = tx.Rollback(ctx)
			continue
		}
		var scanID string
		if err := tx.QueryRow(ctx,
			`SELECT task_id::text FROM review_runs WHERE id=$1::uuid`, runID).Scan(&scanID); err != nil {
			_ = tx.Rollback(ctx)
			return recovered, err
		}
		if _, err := tx.Exec(ctx, `UPDATE model_calls SET status='unknown'
			WHERE run_id=$1::uuid AND status IN ('authorized','sent')`, runID); err != nil {
			_ = tx.Rollback(ctx)
			return recovered, err
		}
		if err := emitEvent(ctx, tx, scanID, "run.failed",
			map[string]any{"run_id": runID, "status": "failed", "reason": "instance_interrupted"}); err != nil {
			_ = tx.Rollback(ctx)
			return recovered, err
		}
		if err := tx.Commit(ctx); err != nil {
			return recovered, err
		}
		recovered = append(recovered, runID)
	}
	return recovered, nil
}

// RecoverPendingScans 结束原实例遗留的启动中审查：导入未完成的登记失败，
// 源码已就绪但审查未启动的登记启动失败；已导入的快照仍可用于续审。
func (s *Store) RecoverPendingScans(ctx context.Context) error {
	rows, err := s.pool.Query(ctx, `SELECT id::text, import_status FROM tasks WHERE start_pending`)
	if err != nil {
		return err
	}
	type pendingScan struct {
		ID     string
		Status string
	}
	scans, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pendingScan])
	if err != nil {
		return err
	}
	for _, scan := range scans {
		if scan.Status == "importing" {
			err = s.MarkTaskFailed(ctx, scan.ID, "服务中断，源码导入未完成")
		} else {
			err = s.FailPendingScan(ctx, scan.ID, "服务中断，审查未启动")
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// FailPendingScan 结束启动中的审查，已导入的快照仍可用于续审。
func (s *Store) FailPendingScan(ctx context.Context, id, reason string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE tasks SET start_pending=false
		WHERE id=$1::uuid AND start_pending AND import_status='ready'`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	if err := emitEvent(ctx, tx, id, "scan.failed", map[string]string{"reason": reason}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// RunReportForScan 返回指定会话下某次运行的持久报告 JSON；关联不符按
// 未找到处理（报告接口不得只按 run_id 查询）。
func (s *Store) RunReportForScan(ctx context.Context, scanID, runID string) (string, error) {
	var out string
	err := s.pool.QueryRow(ctx,
		`SELECT jsonb_pretty(to_jsonb(r)) FROM review_runs r
		 WHERE r.id=$1::uuid AND r.task_id=$2::uuid`, runID, scanID).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("run report %s in scan %s: %w", runID, scanID, ErrEvidenceNotFound)
	}
	if err != nil {
		return "", fmt.Errorf("run report %s in scan %s: %w", runID, scanID, err)
	}
	return out, nil
}
