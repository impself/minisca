package scanflow

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNoExecutor = errors.New("ScanFlow 尚未接入阶段执行器，Worker 未启动")

// RunWorker 管理一个 Worker 的派发、补偿和消费。补偿循环已负责派发，
// 同一进程内无需再单独循环读取同一批事件。
func RunWorker(ctx context.Context, pool *pgxpool.Pool, redis asynq.RedisConnOpt, ownerID string, execute ExecuteWork) (err error) {
	if execute == nil {
		return ErrNoExecutor
	}
	d := NewDispatcher(pool, redis)
	defer func() { err = errors.Join(err, d.Close()) }()
	if err := d.client.Ping(); err != nil {
		return fmt.Errorf("connect worker Redis: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reconciler := NewReconciler(d)
	reconciled := make(chan error, 1)
	go func() { reconciled <- reconciler.Run(ctx, 5*time.Second) }()
	err = NewWorker(New(pool), ownerID, execute).Run(ctx, redis)
	cancel()
	if reconcileErr := <-reconciled; !errors.Is(reconcileErr, ctx.Err()) {
		err = errors.Join(err, reconcileErr)
	}
	return err
}
