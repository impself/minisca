package scanflow_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/impself/minisca/internal/scanflow"
	"github.com/impself/minisca/internal/workerhost"
)

func TestWorkersConsumeAndRenew(t *testing.T) {
	f := newFlow(t)
	opt := redisOpt(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	cfg := workerhost.Config{
		PythonPath: python, WorkDir: t.TempDir(),
		StartTimeout: 10 * time.Second, RequestTimeout: 10 * time.Second,
	}
	release := make(chan struct{})
	started := make(chan scanflow.Lease, 2)
	stopped := make(chan string, 2)
	execute := func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
		host, err := workerhost.Start(ctx, cfg, lease.WorkID, lease.Run.ScanID, lease.SnapshotDigest,
			"handshake", "", lease.Run.RunID, nil)
		if err != nil {
			return scanflow.Execution{}, err
		}
		defer host.Close()
		started <- lease
		select {
		case <-release:
			return scanflow.Execution{Result: []byte(`{"handshake":true}`)}, nil
		case <-ctx.Done():
			select {
			case <-host.Done():
				stopped <- lease.WorkID
			case <-time.After(5 * time.Second):
				return scanflow.Execution{}, errors.New("Python did not exit after lease cancellation")
			}
			return scanflow.Execution{}, ctx.Err()
		}
	}
	finished := make(chan error, 2)
	runA, runB := f.startRun(t), f.startRun(t)
	for i := range 2 {
		go func() { finished <- scanflow.RunWorker(ctx, f.pool, opt, fmt.Sprintf("worker-%d", i+1), execute) }()
	}
	a, b := await(t, started, "第一个 Python 握手"), await(t, started, "第二个 Python 握手")
	if (a.Run != runA || b.Run != runB) && (a.Run != runB || b.Run != runA) {
		t.Fatalf("两个 Worker 领取的运行不符：%+v、%+v", a, b)
	}
	if a.Attempt != 1 || b.Attempt != 1 || a.FencingToken != 1 || b.FencingToken != 1 {
		t.Fatalf("两个 Worker 应领取不同运行的首个工作项：%+v、%+v", a, b)
	}

	type claimState struct {
		owner string
		until time.Time
	}
	readClaim := func(workID string) claimState {
		t.Helper()
		var state claimState
		if err := f.pool.QueryRow(ctx, `SELECT owner_id, lease_until FROM work_items WHERE id = $1::uuid`, workID).
			Scan(&state.owner, &state.until); err != nil {
			t.Fatal(err)
		}
		return state
	}
	claimA, claimB := readClaim(a.WorkID), readClaim(b.WorkID)
	if claimA.owner == claimB.owner {
		t.Fatalf("两个并行工作项应分别由不同 Worker 领取，实际 %q", claimA.owner)
	}
	waitUntil(t, "两个工作项续租", func() bool {
		return readClaim(a.WorkID).until.After(claimA.until) && readClaim(b.WorkID).until.After(claimB.until)
	})

	if _, err := f.pool.Exec(ctx, `UPDATE work_items SET status = 'cancelled' WHERE id = $1::uuid`, b.WorkID); err != nil {
		t.Fatal(err)
	}
	if id := await(t, stopped, "失去领取资格的 Python 退出"); id != b.WorkID {
		t.Fatalf("只有工作项 %s 应停止 Python，实际 %s", b.WorkID, id)
	}
	close(release)
	waitUntil(t, "保存有效结果", func() bool { return f.itemStatus(t, a.WorkID) == "succeeded" })
	if f.effectCount(t, a.WorkID) != 1 || f.effectCount(t, b.WorkID) != 0 {
		t.Fatal("只有仍有领取资格的工作项应保存生效记录")
	}

	c := asynq.NewClient(opt)
	defer c.Close()
	original := f.outbox(t, a.Run)[0]
	payload, err := json.Marshal(scanflow.Message{Seq: original.seq, WorkID: a.WorkID, Generation: a.Run.Generation})
	if err != nil {
		t.Fatal(err)
	}
	duplicate, err := c.EnqueueContext(ctx, asynq.NewTask(scanflow.TopicWorkReady, payload),
		asynq.Queue(scanflow.TopicWorkReady), asynq.Retention(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	invalid, err := c.EnqueueContext(ctx, asynq.NewTask(scanflow.TopicWorkReady, []byte(`{"seq":1}`)), asynq.Queue(scanflow.TopicWorkReady))
	if err != nil {
		t.Fatal(err)
	}
	inspector := asynq.NewInspector(opt)
	defer inspector.Close()
	waitUntil(t, "重复消息结束、无效消息归档", func() bool {
		dup, err1 := inspector.GetTaskInfo(scanflow.TopicWorkReady, duplicate.ID)
		bad, err2 := inspector.GetTaskInfo(scanflow.TopicWorkReady, invalid.ID)
		return err1 == nil && err2 == nil && dup.State == asynq.TaskStateCompleted && bad.State == asynq.TaskStateArchived
	})
	if f.effectCount(t, a.WorkID) != 1 {
		t.Fatal("重复消息不应新增生效记录")
	}
	cancel()
	for range 2 {
		if err := await(t, finished, "Worker 停止"); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkerDrainsInFlightWorkOnShutdown(t *testing.T) {
	t.Run("当前工作完成", func(t *testing.T) { assertWorkerShutdown(t, true) })
	t.Run("达到停机期限", func(t *testing.T) { assertWorkerShutdown(t, false) })
}

func assertWorkerShutdown(t *testing.T, finishWork bool) {
	t.Helper()
	f := newFlow(t)
	opt := redisOpt(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	python, err := filepath.Abs("../../agent/.venv/Scripts/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	cfg := workerhost.Config{
		PythonPath: python, WorkDir: t.TempDir(),
		StartTimeout: 10 * time.Second, RequestTimeout: 10 * time.Second,
	}
	run := f.startRun(t)
	workID := f.outbox(t, run)[0].workID
	release := make(chan struct{})
	executing := make(chan context.Context, 1)
	pythonExit := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- scanflow.RunWorker(ctx, f.pool, opt, "graceful-stop", func(ctx context.Context, lease scanflow.Lease) (scanflow.Execution, error) {
			host, err := workerhost.Start(ctx, cfg, lease.WorkID, lease.Run.ScanID, lease.SnapshotDigest,
				"handshake", "", lease.Run.RunID, nil)
			if err != nil {
				return scanflow.Execution{}, err
			}
			defer host.Close()
			executing <- ctx
			select {
			case <-release:
				return scanflow.Execution{Result: []byte(`{"handshake":true}`)}, nil
			case <-ctx.Done():
				select {
				case <-host.Done():
					pythonExit <- struct{}{}
				case <-time.After(5 * time.Second):
					return scanflow.Execution{}, errors.New("Python did not exit during shutdown")
				}
				return scanflow.Execution{}, ctx.Err()
			}
		})
	}()
	workCtx := await(t, executing, "Worker 开始执行")
	stop()
	if err := workCtx.Err(); err != nil {
		t.Errorf("停机信号不应立即取消当前工作项：%v", err)
	}
	if finishWork {
		close(release)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("等待 Worker 停机超时")
	}
	if finishWork {
		if f.itemStatus(t, workID) != "succeeded" || f.effectCount(t, workID) != 1 {
			t.Fatal("停机前应保存正在执行的工作项结果")
		}
		return
	}
	select {
	case <-pythonExit:
	default:
		t.Fatal("Worker 退出前应等待 Python 的退出信号")
	}
	if f.itemStatus(t, workID) != "running" || f.effectCount(t, workID) != 0 {
		t.Fatal("达到停机期限时应保留租约，且没有新的生效记录")
	}
	if messages := queuedMessages(t, opt); len(messages) != 1 || messages[0].WorkID != workID {
		t.Fatalf("停止执行的工作项应重新入队：%+v", messages)
	}
}
