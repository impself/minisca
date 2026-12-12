// Package scanflow 按 V3 的固定阶段模板维护一次运行的工作项：
// plan → investigate → verify → finalize。依赖边只由本包按模板写入，每条边都从
// 较早阶段指向较晚阶段，环由构造排除，由建图测试保证。
//
// 建图函数接收调用方开启的事务：运行启动要把 plan 工作项与运行放在同一事务，
// CommitEffect 通过 next 回调把生效记录与后续建图放在同一事务。
// Worker 侧的领取、续租、生效与失败处理见 lease.go；派发与补偿见 dispatch.go。
package scanflow

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// TopicWorkReady 是工作项进入 ready 后写入 Outbox 的事件主题，同时也是对应的 Asynq
// 任务类型与队列名。
const TopicWorkReady = "work.ready"

// WorkNotifyChannel 是工作项进入 ready 或运行到达终态时通过 PostgreSQL NOTIFY 广播的频道名，
// 供纯 PG 本地 Worker 池与单次运行等待器毫秒级唤醒，无需高频轮询数据库。
const WorkNotifyChannel = "minisca_scanflow_work"

const (
	planKey     = "plan"
	finalizeKey = "finalize"
)

// Run 定位一次运行的一个任务代次：工作项按 (run_id, generation, work_key) 唯一。
type Run struct {
	ScanID     string
	RunID      string
	Generation int
}

// Item 是待创建调查项的标识与载荷。
type Item struct {
	Key     string
	Payload []byte
}

// EnqueuePlan 创建运行本代次的 plan 工作项，它与进入 ready 的派发事件同一事务提交。
func EnqueuePlan(ctx context.Context, tx pgx.Tx, run Run, payload []byte) error {
	id, err := insertItem(ctx, tx, run, "plan", planKey, "ready", 0, payload)
	if err != nil {
		return err
	}
	return enqueue(ctx, tx, run, id)
}

// ExpandPlan 在 plan 完成的事务内创建调查项和本代次唯一的汇总项：汇总项的前置数
// 等于调查数，每个调查项有一条指向它的依赖边。
func ExpandPlan(ctx context.Context, tx pgx.Tx, run Run, investigates []Item) error {
	return ExpandPlanWithVerifications(ctx, tx, run, investigates, nil)
}

func ExpandPlanWithVerifications(ctx context.Context, tx pgx.Tx, run Run, investigates, verifies []Item) error {
	pending := len(investigates) + len(verifies)
	status := "waiting_deps"
	if pending == 0 {
		status = "ready"
	}
	finalID, err := insertItem(ctx, tx, run, "finalize", finalizeKey, status, pending, []byte(`{}`))
	if err != nil {
		return err
	}
	if pending == 0 {
		return enqueue(ctx, tx, run, finalID)
	}
	for _, group := range []struct {
		kind  string
		items []Item
	}{{"investigate", investigates}, {"verify", verifies}} {
		for _, item := range group.items {
			id, err := insertItem(ctx, tx, run, group.kind, item.Key, "ready", 0, item.Payload)
			if err != nil {
				return err
			}
			if err := addDep(ctx, tx, run, id, finalID); err != nil {
				return err
			}
			if err := enqueue(ctx, tx, run, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// ExpandInvestigate 在调查完成的事务内按候选顺序创建它的复核项（载荷为 verifies），
// 并把汇总项的前置数更新为 pending_deps + len(verifies) - 1：新复核计入，这次调查
// 自己扣掉。复核项的 work_key 带所属调查的标识，多段调查的候选不会重名。未产生
// 候选的调查只扣掉自己，它是最后一个上游时汇总项在此进入 ready。
func ExpandInvestigate(ctx context.Context, tx pgx.Tx, run Run, investigateKey string, verifies [][]byte) error {
	items := make([]Item, 0, len(verifies))
	for i, payload := range verifies {
		items = append(items, Item{Key: fmt.Sprintf("%s/V-C%d", investigateKey, i+1), Payload: payload})
	}
	return ExpandInvestigateWithSubtasks(ctx, tx, run, investigateKey, items, nil)
}

// ExpandInvestigateWithSubtasks 在调查完成的同一事务内创建复核项（支持单条或同文件批量）
// 以及动态派生的子调查项（subtasks），并把汇总项前置数原子更新为
// pending_deps + len(verifies) + len(subtasks) - 1，保证汇总等待全部复核与子任务完成。
func ExpandInvestigateWithSubtasks(ctx context.Context, tx pgx.Tx, run Run, investigateKey string, verifies []Item, subtasks []Item) error {
	finalID, ready, err := bumpFinalize(ctx, tx, run, len(verifies)+len(subtasks)-1)
	if err != nil {
		return err
	}
	for _, v := range verifies {
		id, err := insertItem(ctx, tx, run, "verify", v.Key, "ready", 0, v.Payload)
		if err != nil {
			return err
		}
		if err := addDep(ctx, tx, run, id, finalID); err != nil {
			return err
		}
		if err := enqueue(ctx, tx, run, id); err != nil {
			return err
		}
	}
	for _, sub := range subtasks {
		id, err := insertItem(ctx, tx, run, "investigate", sub.Key, "ready", 0, sub.Payload)
		if err != nil {
			return err
		}
		if err := addDep(ctx, tx, run, id, finalID); err != nil {
			return err
		}
		if err := enqueue(ctx, tx, run, id); err != nil {
			return err
		}
	}
	if ready {
		return enqueue(ctx, tx, run, finalID)
	}
	return nil
}

// ReleaseFinalize 在复核完成的事务内为汇总项扣掉一个前置。它是最后一个上游时，
// 汇总项进入 ready 并写入唯一的一条派发事件；汇总项不再等待时返回错误，
// 迟到或重复的完成不会改动计数，也不会再产生派发事件。
func ReleaseFinalize(ctx context.Context, tx pgx.Tx, run Run) error {
	finalID, ready, err := bumpFinalize(ctx, tx, run, -1)
	if err != nil {
		return err
	}
	if ready {
		return enqueue(ctx, tx, run, finalID)
	}
	return nil
}

// bumpFinalize 把汇总项的前置数加上 delta。多个上游并发完成时，后到的事务会等
// 先到的提交后在新值上继续计算，所以 pending_deps 降到 0 且状态变为 ready 的
// 返回最多只有一次。
func bumpFinalize(ctx context.Context, tx pgx.Tx, run Run, delta int) (finalID string, ready bool, err error) {
	var status string
	err = tx.QueryRow(ctx,
		`UPDATE work_items
		 SET pending_deps = pending_deps + $3,
		     status = CASE WHEN pending_deps + $3 = 0 AND status = 'waiting_deps' THEN 'ready' ELSE status END,
		     updated_at = now()
		 WHERE run_id = $1::uuid AND generation = $2 AND work_key = $4 AND status = 'waiting_deps'
		 RETURNING id::text, status`,
		run.RunID, run.Generation, delta, finalizeKey).Scan(&finalID, &status)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, fmt.Errorf("finalize of run %s generation %d is not waiting for upstreams", run.RunID, run.Generation)
	}
	if err != nil {
		return "", false, fmt.Errorf("bump finalize of run %s: %w", run.RunID, err)
	}
	return finalID, status == "ready", nil
}

func insertItem(ctx context.Context, tx pgx.Tx, run Run, kind, key, status string, pendingDeps int, payload []byte) (string, error) {
	var id string
	err := tx.QueryRow(ctx,
		`INSERT INTO work_items (scan_id, run_id, kind, work_key, generation, status, pending_deps, payload)
		 VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6, $7, $8::jsonb)
		 RETURNING id::text`,
		run.ScanID, run.RunID, kind, key, run.Generation, status, pendingDeps, payload).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("insert %s work %s of run %s: %w", kind, key, run.RunID, err)
	}
	return id, nil
}

// addDep 登记依赖边：upstream 完成后 downstream 才能进行。
func addDep(ctx context.Context, tx pgx.Tx, run Run, upstreamID, downstreamID string) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO work_deps (run_id, generation, upstream_id, downstream_id)
		 VALUES ($1::uuid, $2, $3::uuid, $4::uuid)`,
		run.RunID, run.Generation, upstreamID, downstreamID); err != nil {
		return fmt.Errorf("add dependency %s -> %s of run %s: %w", upstreamID, downstreamID, run.RunID, err)
	}
	return nil
}

// enqueue 写入工作项进入 ready 的派发事件，并在同一事务内发 pg_notify 瞬时唤醒本地 Worker 池。
func enqueue(ctx context.Context, tx pgx.Tx, run Run, workID string) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (work_id, run_id, generation, topic)
		 VALUES ($1::uuid, $2::uuid, $3, $4)`,
		workID, run.RunID, run.Generation, TopicWorkReady); err != nil {
		return fmt.Errorf("enqueue work %s of run %s: %w", workID, run.RunID, err)
	}
	return notifyWork(ctx, tx, run.RunID)
}

func notifyWork(ctx context.Context, tx pgx.Tx, runID string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, WorkNotifyChannel, runID); err != nil {
		return fmt.Errorf("notify run %s: %w", runID, err)
	}
	return nil
}
