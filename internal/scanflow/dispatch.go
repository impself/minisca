package scanflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Message 是队列消息的全部内容。消息只带编号，不带工作内容：执行方收到后从 PostgreSQL
// 核对领取资格，Redis 只承担传输。
type Message struct {
	Seq        int64  `json:"seq"`
	WorkID     string `json:"work_id"`
	Generation int    `json:"generation"`
}

// dispatchBatchSize 是派发方一次读取的未派发事件上限。
const dispatchBatchSize = 100

// Dispatcher 把 Outbox 中尚未派发的事件交给 Asynq，并记录派发结果。事件的 topic 同时
// 作为 Asynq 的任务类型与队列名。
//
// 投递是至少一次的：消息交给 Asynq 之后、记录派发结果之前如果进程退出，该事件会被再次
// 投递。执行方按领取资格与 effect_id 去重，重复消息不会造成重复执行。
type Dispatcher struct {
	pool   *pgxpool.Pool
	client *asynq.Client
}

func NewDispatcher(pool *pgxpool.Pool, redis asynq.RedisConnOpt) *Dispatcher {
	return &Dispatcher{pool: pool, client: asynq.NewClient(redis)}
}

func (d *Dispatcher) Close() error {
	return d.client.Close()
}

// Ping 检查与 Redis 的连通性，供 serve --scanflow 启动前快速失败。
func (d *Dispatcher) Ping() error {
	return d.client.Ping()
}

// DispatchOnce 在事务内使用 FOR UPDATE SKIP LOCKED 领取最多 dispatchBatchSize 条未派发事件，
// 防止多 Worker 实例并发重复入队同一事件；若中途入队失败，先提交已成功入队的序号，避免重复投递。
func (d *Dispatcher) DispatchOnce(ctx context.Context) (int, error) {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin dispatch outbox tx: %w", err)
	}
	defer tx.Rollback(ctx)

	rows, err := tx.Query(ctx,
		`SELECT seq, work_id::text, generation, topic FROM outbox_events
		 WHERE dispatched_at IS NULL ORDER BY seq LIMIT $1
		 FOR UPDATE SKIP LOCKED`, dispatchBatchSize)
	if err != nil {
		return 0, fmt.Errorf("read undispatched outbox events: %w", err)
	}
	type event struct {
		seq        int64
		workID     string
		generation int
		topic      string
	}
	var events []event
	for rows.Next() {
		var ev event
		if err := rows.Scan(&ev.seq, &ev.workID, &ev.generation, &ev.topic); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan outbox event: %w", err)
		}
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("read undispatched outbox events: %w", err)
	}
	rows.Close()
	if len(events) == 0 {
		return 0, nil
	}

	var dispatchedSeqs []int64
	var enqueueErr error
	for _, ev := range events {
		payload, err := json.Marshal(Message{Seq: ev.seq, WorkID: ev.workID, Generation: ev.generation})
		if err != nil {
			enqueueErr = err
			break
		}
		if _, err := d.client.EnqueueContext(ctx, asynq.NewTask(ev.topic, payload),
			asynq.Queue(ev.topic), asynq.MaxRetry(messageMaxRetry), asynq.Timeout(messageTimeout)); err != nil {
			enqueueErr = fmt.Errorf("enqueue outbox event %d: %w", ev.seq, err)
			break
		}
		dispatchedSeqs = append(dispatchedSeqs, ev.seq)
	}
	if len(dispatchedSeqs) > 0 {
		if _, err := tx.Exec(ctx,
			`UPDATE outbox_events SET dispatched_at = now() WHERE seq = ANY($1::bigint[]) AND dispatched_at IS NULL`,
			dispatchedSeqs); err != nil {
			return len(dispatchedSeqs), fmt.Errorf("mark outbox events dispatched: %w", err)
		}
		if err := tx.Commit(ctx); err != nil {
			return len(dispatchedSeqs), fmt.Errorf("commit dispatch outbox tx: %w", err)
		}
	}
	return len(dispatchedSeqs), enqueueErr
}

// Run 立即派发（批量满额时连续排空），之后按固定间隔重复，直到 ctx 结束。
func (d *Dispatcher) Run(ctx context.Context, interval time.Duration) error {
	return every(ctx, interval, "dispatch outbox", func(ctx context.Context) error {
		for {
			n, err := d.DispatchOnce(ctx)
			if err != nil || n < dispatchBatchSize {
				return err
			}
		}
	})
}

// Reconciler 周期补偿两类遗留：Outbox 中尚未派发的事件，以及租约已过期却仍在执行的工作项。
type Reconciler struct {
	pool       *pgxpool.Pool
	dispatcher *Dispatcher
}

func NewReconciler(dispatcher *Dispatcher) *Reconciler {
	return &Reconciler{pool: dispatcher.pool, dispatcher: dispatcher}
}

// ReconcileOnce 执行一次补偿，返回它为租约过期的工作项新写入的派发事件数。
//
// 租约已过期却仍在执行的工作项，说明执行方失联或者在它完成之前就被取代。这里为它写入一条
// 新的派发事件，由执行方再次领取：还有尝试次数就重新执行，已用尽就在领取时结束运行。
// 同一次领取只补一条，由 (work_id, lease_fencing_token) 唯一索引保证。
// 原始事件的派发时间不能区分它与补偿事件。运行已暂停或结束、或工作项属于旧代次时不补。
//
// 写入之后按序派发一批，其中也包括派发方之前未能投递的事件。
func (r *Reconciler) ReconcileOnce(ctx context.Context) (int, error) {
	tag, err := r.pool.Exec(ctx,
		`INSERT INTO outbox_events (work_id, run_id, generation, topic, lease_fencing_token)
		 SELECT w.id, w.run_id, w.generation, $1, w.fencing_token
		 FROM work_items w
		 JOIN review_runs r ON w.run_id = r.id
		 WHERE w.status = 'running' AND w.lease_until < now()
		   AND r.control_state = 'active' AND r.status = 'running' AND w.generation = r.generation
		   AND NOT EXISTS (
			 SELECT 1 FROM outbox_events o
			 WHERE o.work_id = w.id AND o.lease_fencing_token = w.fencing_token
		   )
		 ORDER BY w.id
		 ON CONFLICT (work_id, lease_fencing_token) WHERE lease_fencing_token IS NOT NULL DO NOTHING`,
		TopicWorkReady)
	if err != nil {
		return 0, fmt.Errorf("redispatch expired leases: %w", err)
	}
	if _, err := r.dispatcher.DispatchOnce(ctx); err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// Run 立即补偿一次，之后按固定间隔重复，直到 ctx 结束。失败不中断循环。
func (r *Reconciler) Run(ctx context.Context, interval time.Duration) error {
	return every(ctx, interval, "reconcile", func(ctx context.Context) error {
		_, err := r.ReconcileOnce(ctx)
		return err
	})
}

// every 立即执行一次 fn，之后按固定间隔重复，直到 ctx 结束。fn 的失败不中断循环，只记录
// 日志：失败的事件保持未派发，下一轮或另一个组件会重试。
func every(ctx context.Context, interval time.Duration, what string, fn func(context.Context) error) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := fn(ctx); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			log.Printf("scanflow: %s: %v", what, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
