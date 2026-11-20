package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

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
	if status != "completed" && status != "failed" {
		return RunReportResult{}, fmt.Errorf("invalid terminal status %q", status)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return RunReportResult{}, err
	}
	defer tx.Rollback(ctx)

	tag, err := tx.Exec(ctx,
		`UPDATE review_runs SET status=$2, report=$3::jsonb, failure=$4, finished_at=now()
		 WHERE id=$1::uuid AND status='running'`,
		runID, status, string(report), failure)
	if err != nil {
		return RunReportResult{}, err
	}
	// 重复完成：读取并返回既有记录（不追加与原终态矛盾的第二个
	// 事件），事务以 Rollback 收尾即可。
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
	if err := emitEvent(ctx, tx, runScanID, "run.finished",
		map[string]any{"run_id": runID, "status": status}); err != nil {
		return RunReportResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RunReportResult{}, err
	}
	return RunReportResult{Status: status, Report: report}, nil
}

// RecoverInterruptedRuns 把仍处于 running 状态的运行标记为实例中断失败，
// 并写入唯一 run.failed 事件。由新执行实例在取得实例锁后调用（不做
// 自动恢复，只保存中断材料）。
func (s *Store) RecoverInterruptedRuns(ctx context.Context) ([]string, error) {
	if err := s.recoverPendingScans(ctx); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id::text FROM review_runs WHERE status='running'`)
	if err != nil {
		return nil, fmt.Errorf("find interrupted runs: %w", err)
	}
	var runIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		runIDs = append(runIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var recovered []string
	for _, runID := range runIDs {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return recovered, err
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

func (s *Store) recoverPendingScans(ctx context.Context) error {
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
