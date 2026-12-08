package scanflow

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// defaultLocalPollInterval 是接入 PG LISTEN/NOTIFY 后的空闲兜底轮询周期，
	// 仅用于覆盖租约超时过期与断线窗口期，正常派发由 NOTIFY 在 <20ms 内直接唤醒。
	defaultLocalPollInterval = 5 * time.Second
	notifierMinBackoff       = 200 * time.Millisecond
	notifierMaxBackoff       = 2 * time.Second
)

// ClaimNext 从 PostgreSQL 单事务原子领取下一个可执行的活跃工作项（无需 Redis）。
// 使用 FOR UPDATE OF w SKIP LOCKED 消除多 Worker 竞争；对租约过期且尝试耗尽的 running 工作项
// 触发 endRunForExhaustedWork 自动终结僵尸 Run，并跳过本轮已竞争处理或瞬变的工作项，避免阻塞后续 Run。
// runID 非空时仅领取该运行的工作项；无可执行项时返回 (Lease{}, false, nil)。
func (s *Service) ClaimNext(ctx context.Context, ownerID string, leaseTTL time.Duration, runID string) (Lease, bool, error) {
	var excludeIDs []string
	for {
		lease, outcome, workID, gen, err := s.claimNextOnce(ctx, ownerID, leaseTTL, runID, excludeIDs)
		if err != nil {
			return Lease{}, false, err
		}
		switch outcome {
		case claimOutcomeClaimed:
			return lease, true, nil
		case claimOutcomeNone:
			return Lease{}, false, nil
		case claimOutcomeRetry:
			if workID != "" {
				excludeIDs = append(excludeIDs, workID)
			}
			continue
		case claimOutcomeExhausted:
			// 严格遵守全局加锁顺序：claimNextOnce 已回滚释放 work_items 锁，
			// 这里在新事务内先 lockRun 再锁 work_items，杜绝与 Fail/CommitEffect 死锁。
			ended, err := s.tryEndExhaustedWork(ctx, workID, gen)
			if err != nil {
				return Lease{}, false, err
			}
			if !ended {
				excludeIDs = append(excludeIDs, workID)
			}
		}
	}
}

type claimOutcome uint8

const (
	claimOutcomeNone claimOutcome = iota
	claimOutcomeClaimed
	claimOutcomeExhausted
	claimOutcomeRetry
)

func (s *Service) claimNextOnce(ctx context.Context, ownerID string, leaseTTL time.Duration, runID string, excludeIDs []string) (Lease, claimOutcome, string, int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Lease{}, claimOutcomeNone, "", 0, fmt.Errorf("begin claim next: %w", err)
	}
	defer tx.Rollback(ctx)

	query := `SELECT w.id::text, w.scan_id::text, w.run_id::text, w.generation, w.work_key, w.kind,
			r.snapshot_digest, w.payload, w.status, w.attempt, w.max_attempts
		FROM work_items w
		JOIN review_runs r ON r.id = w.run_id
		WHERE r.control_state = 'active' AND r.status = 'running'
		  AND w.generation = r.generation
		  AND (
			(w.status = 'ready' AND w.attempt < w.max_attempts)
			OR (w.status = 'running' AND w.lease_until < now())
		  )`
	var args []any
	if runID != "" {
		args = append(args, runID)
		query += fmt.Sprintf(` AND w.run_id = $%d::uuid`, len(args))
	}
	if len(excludeIDs) > 0 {
		args = append(args, excludeIDs)
		query += fmt.Sprintf(` AND NOT (w.id = ANY($%d::uuid[]))`, len(args))
	}
	query += ` ORDER BY w.created_at, w.work_key FOR UPDATE OF w SKIP LOCKED LIMIT 1`

	var (
		lease       Lease
		oldStatus   string
		attempt     int
		maxAttempts int
	)
	err = tx.QueryRow(ctx, query, args...).Scan(
		&lease.WorkID, &lease.Run.ScanID, &lease.Run.RunID, &lease.Run.Generation,
		&lease.WorkKey, &lease.Kind, &lease.SnapshotDigest, &lease.Payload,
		&oldStatus, &attempt, &maxAttempts,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Lease{}, claimOutcomeNone, "", 0, nil
	}
	if err != nil {
		return Lease{}, claimOutcomeNone, "", 0, fmt.Errorf("scan claimable work items: %w", err)
	}

	if attempt >= maxAttempts {
		return Lease{}, claimOutcomeExhausted, lease.WorkID, lease.Run.Generation, nil
	}

	err = tx.QueryRow(ctx,
		`UPDATE work_items w
		 SET status = 'running', owner_id = $2, fencing_token = w.fencing_token + 1,
		     attempt = w.attempt + 1, lease_until = now() + $3::bigint * interval '1 microsecond',
		     started_at = CASE WHEN w.fencing_token = 0 THEN clock_timestamp() ELSE w.started_at END,
		     updated_at = clock_timestamp()
		 FROM review_runs r
		 WHERE w.id = $1::uuid AND w.run_id = r.id
		   AND r.control_state = 'active' AND r.status = 'running'
		   AND w.generation = r.generation
		 RETURNING w.fencing_token, w.attempt`,
		lease.WorkID, ownerID, leaseTTL.Microseconds(),
	).Scan(&lease.FencingToken, &lease.Attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		// SELECT 与 UPDATE 间隙内所属 Run 被暂停/取消或升级代次，跳过本条继续领取其他活跃工作项。
		return Lease{}, claimOutcomeRetry, lease.WorkID, lease.Run.Generation, nil
	}
	if err != nil {
		return Lease{}, claimOutcomeNone, "", 0, fmt.Errorf("claim work %s: %w", lease.WorkID, err)
	}
	if oldStatus == "running" {
		if err := recordWorkCounter(ctx, tx, "lease_reclaims", lease.Kind); err != nil {
			return Lease{}, claimOutcomeNone, "", 0, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return Lease{}, claimOutcomeNone, "", 0, err
	}
	return lease, claimOutcomeClaimed, "", 0, nil
}

func (s *Service) tryEndExhaustedWork(ctx context.Context, workID string, expectedGen int) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin end exhausted work %s: %w", workID, err)
	}
	defer tx.Rollback(ctx)
	if err := s.endRunForExhaustedWork(ctx, tx, workID, expectedGen); err != nil {
		if errors.Is(err, ErrNotClaimable) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// RunLocalPool 在当前进程内启动纯 PostgreSQL ScanFlow Worker 池（无需 Redis），
// 通过单连接 PG LISTEN/NOTIFY 毫秒级唤醒并持续领取执行 work_items，
// 直到 ctx 取消并等待全部在途工作项安全退出。
func RunLocalPool(ctx context.Context, pool *pgxpool.Pool, ownerPrefix string, concurrency int, pollInterval time.Duration, execute ExecuteWork) error {
	if execute == nil {
		return ErrNoExecutor
	}
	if concurrency < 1 {
		concurrency = 2
	}
	if pollInterval <= 0 {
		pollInterval = defaultLocalPollInterval
	}
	svc := New(pool)
	notifier := newWorkNotifier(ctx, pool, "")
	defer notifier.Close()

	var wg sync.WaitGroup
	for i := range concurrency {
		owner := fmt.Sprintf("%s-%d", ownerPrefix, i+1)
		w := NewWorker(svc, owner, execute)
		wg.Go(func() {
			wakeCh, unsub := notifier.subscribe()
			defer unsub()
			runLocalWorkerLoop(ctx, svc, w, "", pollInterval, wakeCh)
		})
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
	notifier := newWorkNotifier(runCtx, pool, runID)
	defer notifier.Close()

	var wg sync.WaitGroup
	for i := range concurrency {
		owner := fmt.Sprintf("%s-%d", ownerPrefix, i+1)
		w := NewWorker(svc, owner, execute)
		wg.Go(func() {
			wakeCh, unsub := notifier.subscribe()
			defer unsub()
			runLocalWorkerLoop(runCtx, svc, w, runID, defaultLocalPollInterval, wakeCh)
		})
	}

	statusWakeCh, unsubStatus := notifier.subscribe()
	defer unsubStatus()

	var finalStatus string
	var pollErr error
	ticker := time.NewTicker(defaultLocalPollInterval)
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
		case <-statusWakeCh:
			continue
		case <-ticker.C:
			continue
		}
		break
	}
	cancel()
	notifier.Close()
	wg.Wait()
	return finalStatus, pollErr
}

func runLocalWorkerLoop(ctx context.Context, svc *Service, w *Worker, runID string, pollInterval time.Duration, wakeCh <-chan struct{}) {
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
			waitOrWake(ctx, wakeCh, pollInterval)
			continue
		}
		if !ok {
			waitOrWake(ctx, wakeCh, pollInterval)
			continue
		}
		if err := w.ExecuteLease(ctx, lease); err != nil && ctx.Err() == nil {
			if !errors.Is(err, ErrNotClaimable) && !errors.Is(err, ErrStaleLeaseToken) && !errors.Is(err, ErrRunNotRunning) {
				log.Printf("scanflow local pool (%s): execute %s error: %v", w.ownerID, lease.WorkKey, err)
			}
		}
	}
}

func waitOrWake(ctx context.Context, wakeCh <-chan struct{}, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-wakeCh:
	case <-t.C:
	}
}

// workNotifier 维护单条 PostgreSQL LISTEN 连接监听 WorkNotifyChannel，
// 断线自动指数退避重连，并将就绪/终态信号非阻塞扇出给全部本地订阅者。
type workNotifier struct {
	pool        *pgxpool.Pool
	filterRunID string

	mu     sync.Mutex
	subs   map[chan struct{}]struct{}
	closed bool

	cancel context.CancelFunc
	done   chan struct{}
}

func newWorkNotifier(parent context.Context, pool *pgxpool.Pool, filterRunID string) *workNotifier {
	ctx, cancel := context.WithCancel(parent)
	n := &workNotifier{
		pool:        pool,
		filterRunID: filterRunID,
		subs:        make(map[chan struct{}]struct{}),
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	go n.listenLoop(ctx)
	return n
}

func (n *workNotifier) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	n.mu.Lock()
	if !n.closed {
		n.subs[ch] = struct{}{}
	}
	n.mu.Unlock()
	return ch, func() {
		n.mu.Lock()
		delete(n.subs, ch)
		n.mu.Unlock()
	}
}

func (n *workNotifier) broadcast() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for ch := range n.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (n *workNotifier) Close() {
	n.mu.Lock()
	if n.closed {
		n.mu.Unlock()
		return
	}
	n.closed = true
	n.mu.Unlock()
	n.cancel()
	<-n.done
}

func (n *workNotifier) listenLoop(ctx context.Context) {
	defer close(n.done)
	backoff := notifierMinBackoff
	for {
		if ctx.Err() != nil {
			return
		}
		connected, err := n.listenOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = notifierMinBackoff
		}
		if err != nil {
			t := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				t.Stop()
				return
			case <-t.C:
			}
			backoff = min(backoff*2, notifierMaxBackoff)
		}
	}
}

func (n *workNotifier) listenOnce(ctx context.Context) (bool, error) {
	conn, err := n.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+WorkNotifyChannel); err != nil {
		return false, err
	}
	defer func() {
		if conn.Conn().IsClosed() {
			return
		}
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanCtx, "UNLISTEN "+WorkNotifyChannel); err != nil {
			_ = conn.Conn().Close(cleanCtx)
		}
	}()
	// LISTEN 建立成功立即触发一次唤醒，覆盖建连窗口期内可能遗漏的通知。
	n.broadcast()
	for {
		msg, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return true, err
		}
		if msg == nil {
			continue
		}
		if n.filterRunID == "" || msg.Payload == "" || msg.Payload == n.filterRunID {
			n.broadcast()
		}
	}
}
