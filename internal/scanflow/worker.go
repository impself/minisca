package scanflow

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"
	"uuid"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"
)

const (
	messageMaxRetry = 25
	messageTimeout  = 30 * time.Minute
	executionLimit  = 20 * time.Minute
	workLeaseTTL    = 30 * time.Second
	heartbeatPeriod = 5 * time.Second
	workWriteLimit  = 5 * time.Second
)

var errExecutionTimeout = errors.New("work execution timed out")

// Execution 区分业务执行失败和执行入口返回的基础设施错误。
type Execution struct {
	Result  []byte
	Next    func(context.Context, pgx.Tx) error
	Failure error
}

type ExecuteWork func(context.Context, Lease) (Execution, error)

type Worker struct {
	service *Service
	ownerID string
	execute ExecuteWork
}

func NewWorker(service *Service, ownerID string, execute ExecuteWork) *Worker {
	return &Worker{service: service, ownerID: ownerID, execute: execute}
}

// Run 启动一个消费者实例。每个实例同时持有一个工作项；不同实例可以并行执行。
func (w *Worker) Run(ctx context.Context, redis asynq.RedisConnOpt) error {
	server := asynq.NewServer(redis, asynq.Config{
		Concurrency:     1,
		Queues:          map[string]int{TopicWorkReady: 1},
		BaseContext:     func() context.Context { return context.WithoutCancel(ctx) },
		ShutdownTimeout: 10 * time.Second,
	})
	var active sync.WaitGroup
	if err := server.Start(asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
		active.Add(1)
		defer active.Done()
		return w.ProcessTask(ctx, task)
	})); err != nil {
		return err
	}
	<-ctx.Done()
	server.Stop()
	server.Shutdown()
	active.Wait()
	return nil
}

func (w *Worker) ProcessTask(ctx context.Context, task *asynq.Task) error {
	msg, err := decodeWorkMessage(task)
	if err != nil {
		return fmt.Errorf("%w: %w", asynq.SkipRetry, err)
	}
	lease, err := w.service.Claim(ctx, msg.WorkID, msg.Generation, w.ownerID, workLeaseTTL)
	if err != nil {
		return messageError(err)
	}
	return messageError(w.ExecuteLease(ctx, lease))
}

// ExecuteLease 在已持有租约的工作项上运行阶段执行器，负责心跳续租、失败登记与恰好一次生效提交。
func (w *Worker) ExecuteLease(ctx context.Context, lease Lease) error {
	log.Printf("scanflow: owner=%s work_id=%s work_key=%s kind=%s generation=%d attempt=%d fencing_token=%d",
		w.ownerID, lease.WorkID, lease.WorkKey, lease.Kind, lease.Run.Generation, lease.Attempt, lease.FencingToken)

	execution, err := w.executeWithLease(ctx, lease)
	if err != nil {
		return err
	}
	writeCtx, cancel := context.WithTimeout(ctx, workWriteLimit)
	defer cancel()
	if execution.Failure != nil {
		return w.service.Fail(writeCtx, lease, execution.Failure.Error(), []byte(`{}`))
	}
	_, _, err = w.service.CommitEffect(writeCtx, lease, "work:"+lease.WorkID, execution.Result, execution.Next)
	return err
}

func (w *Worker) executeWithLease(ctx context.Context, lease Lease) (Execution, error) {
	deadlineCtx, cancelDeadline := context.WithTimeoutCause(ctx, executionLimit, errExecutionTimeout)
	defer cancelDeadline()
	execCtx, cancel := context.WithCancelCause(deadlineCtx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(heartbeatPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-execCtx.Done():
				return
			case <-ticker.C:
				renewCtx, finish := context.WithTimeout(execCtx, workWriteLimit)
				err := w.service.Renew(renewCtx, lease, workLeaseTTL)
				finish()
				if err != nil {
					cancel(err)
					return
				}
			}
		}
	}()

	execution, err := w.execute(execCtx, lease)
	cancel(nil)
	<-done
	if ctx.Err() != nil {
		return Execution{}, ctx.Err()
	}
	switch cause := context.Cause(execCtx); {
	case errors.Is(cause, errExecutionTimeout):
		return Execution{Failure: cause}, nil
	case !errors.Is(cause, context.Canceled):
		return Execution{}, cause
	default:
		return execution, err
	}
}

func decodeWorkMessage(task *asynq.Task) (Message, error) {
	var msg Message
	if task.Type() != TopicWorkReady {
		return msg, errors.New("unexpected work message type")
	}
	if err := json.Unmarshal(task.Payload(), &msg, json.RejectUnknownMembers(true)); err != nil {
		return msg, fmt.Errorf("decode work message: %w", err)
	}
	id, err := uuid.Parse(msg.WorkID)
	if err != nil || msg.Seq <= 0 || msg.Generation <= 0 {
		return msg, errors.New("work message requires a valid work ID, sequence, and generation")
	}
	msg.WorkID = id.String()
	return msg, nil
}

func messageError(err error) error {
	switch {
	case errors.Is(err, ErrNotClaimable), errors.Is(err, ErrAttemptsExhausted),
		errors.Is(err, ErrStaleLeaseToken), errors.Is(err, ErrRunNotRunning):
		return nil
	case errors.Is(err, ErrEffectConflict):
		return fmt.Errorf("%w: %w", asynq.SkipRetry, err)
	default:
		return err
	}
}
