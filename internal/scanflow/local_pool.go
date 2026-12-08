package scanflow

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ClaimNext 从 PostgreSQL 直接扫描并领取下一个可执行的活跃工作项（无需 Redis）。
// runID 非空时仅领取该运行的工作项；无可执行项时返回 (Lease{}, false, nil)。
func (s *Service) ClaimNext(ctx context.Context, ownerID string, leaseTTL time.Duration, runID string) (Lease, bool, error) {
	query := `SELECT w.id::text, w.generation
		FROM work_items w
		JOIN review_runs r ON r.id = w.run_id
		WHERE r.control_state = 'active' AND r.status = 'running'
		  AND w.generation = r.generation
		  AND w.attempt < w.max_attempts
		  AND (w.status = 'ready' OR (w.status = 'running' AND w.lease_until < now()))`
	var args []any
	if runID != "" {
		query += ` AND w.run_id = $1::uuid`
		args = append(args, runID)
	}
	query += ` ORDER BY w.created_at, w.work_key LIMIT 8`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return Lease{}, false, fmt.Errorf("scan claimable work items: %w", err)
	}
	type candidate struct {
		id  string
		gen int
	}
	var cands []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.id, &c.gen); err != nil {
			rows.Close()
			return Lease{}, false, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Lease{}, false, err
	}

	for _, c := range cands {
		lease, err := s.Claim(ctx, c.id, c.gen, ownerID, leaseTTL)
		if err == nil {
			return lease, true, nil
		}
		if errors.Is(err, ErrNotClaimable) || errors.Is(err, ErrAttemptsExhausted) {
			continue
		}
		return Lease{}, false, err
	}
	return Lease{}, false, nil
}

// RunLocalPool 在当前进程内启动纯 PostgreSQL ScanFlow Worker 池（无需 Redis），
// 持续领取并执行 work_items，直到 ctx 取消并等待全部在途工作项安全退出。
func RunLocalPool(ctx context.Context, pool *pgxpool.Pool, ownerPrefix string, concurrency int, pollInterval time.Duration, execute ExecuteWork) error {
	if execute == nil {
		return ErrNoExecutor
	}
	if concurrency < 1 {
		concurrency = 2
	}
	if pollInterval <= 0 {
		pollInterval = 400 * time.Millisecond
	}
	svc := New(pool)
	var wg sync.WaitGroup
	for i := range concurrency {
		owner := fmt.Sprintf("%s-%d", ownerPrefix, i+1)
		w := NewWorker(svc, owner, execute)
		wg.Add(1)
		go func() {
			defer wg.Done()
			runLocalWorkerLoop(ctx, svc, w, "", pollInterval)
		}()
	}
	wg.Wait()
	return nil
}

// RunSingleRunLocal 使用纯 PostgreSQL 内嵌并发池同步驱动指定 runID 的全部 ScanFlow 阶段，
// 直到该运行到达终态（completed/failed/cancelled）或 ctx 取消，供 CLI review run 共用同一引擎。
func RunSingleRunLocal(ctx context.Context, pool *pgxpool.Pool, ownerPrefix, runID string, concurrency int, execute ExecuteWork) (string, error) {
	if execute == nil {
		return "", ErrNoExecutor
	}
	if concurrency < 1 {
		concurrency = 2
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	svc := New(pool)
	var wg sync.WaitGroup
	for i := range concurrency {
		owner := fmt.Sprintf("%s-%d", ownerPrefix, i+1)
		w := NewWorker(svc, owner, execute)
		wg.Add(1)
		go func() {
			defer wg.Done()
			runLocalWorkerLoop(runCtx, svc, w, runID, 250*time.Millisecond)
		}()
	}

	var finalStatus string
	var pollErr error
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		var status string
		err := pool.QueryRow(ctx, `SELECT status FROM review_runs WHERE id = $1::uuid`, runID).Scan(&status)
		if err != nil {
			pollErr = err
			break
		}
		if status != "running" {
			finalStatus = status
			break
		}
		select {
		case <-ctx.Done():
			pollErr = ctx.Err()
		case <-ticker.C:
			continue
		}
		break
	}
	cancel()
	wg.Wait()
	return finalStatus, pollErr
}

func runLocalWorkerLoop(ctx context.Context, svc *Service, w *Worker, runID string, pollInterval time.Duration) {
	for {
		if ctx.Err() != nil {
			return
		}
		lease, ok, err := svc.ClaimNext(ctx, w.ownerID, workLeaseTTL, runID)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("scanflow local pool (%s): claim error: %v", w.ownerID, err)
			sleepOrCancel(ctx, pollInterval)
			continue
		}
		if !ok {
			sleepOrCancel(ctx, pollInterval)
			continue
		}
		if err := w.ExecuteLease(ctx, lease); err != nil && ctx.Err() == nil {
			if !errors.Is(err, ErrNotClaimable) && !errors.Is(err, ErrStaleLeaseToken) && !errors.Is(err, ErrRunNotRunning) {
				log.Printf("scanflow local pool (%s): execute %s error: %v", w.ownerID, lease.WorkKey, err)
			}
		}
	}
}

func sleepOrCancel(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
