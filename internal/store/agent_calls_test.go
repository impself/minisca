package store

import (
	"context"
	"errors"
	"testing"
)

// TestStartAgentCallSingleFlight 每个会话同一时刻只受理一条回复：第二条
// 不同请求在事务内拒绝，用户消息随之回滚；结算后可再次受理，同键重试
// 不受影响（走既有幂等回读路径）。
func TestStartAgentCallSingleFlight(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	s := &Store{pool: pool}
	ctx := context.Background()

	session, err := s.CreateAgentSession(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	call1, err := s.StartAgentCall(ctx, session.ID, "第一条消息", "req-1")
	if err != nil || call1 == "" {
		t.Fatalf("首条请求应受理: call=%q err=%v", call1, err)
	}
	if _, err := s.StartAgentCall(ctx, session.ID, "第二条消息", "req-2"); !errors.Is(err, ErrAgentSessionGenerating) {
		t.Fatalf("在途时第二条请求应被拒绝: %v", err)
	}
	// 被拒绝的用户消息不落库。
	var userCount int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM agent_messages WHERE session_id=$1::uuid AND role='user'`, session.ID,
	).Scan(&userCount); err != nil {
		t.Fatal(err)
	}
	if userCount != 1 {
		t.Fatalf("被拒绝的请求不应留下用户消息: %d", userCount)
	}
	// 同键重试在在途时仍走幂等回读路径（返回空编号由上层报告 pending）。
	replay, err := s.StartAgentCall(ctx, session.ID, "第一条消息", "req-1")
	if err != nil || replay != "" {
		t.Fatalf("同键重试应复用原受理: replay=%q err=%v", replay, err)
	}
	// 结算后可受理下一条。
	if _, err := s.FinishAgentCall(ctx, call1, "completed", "回复", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	call2, err := s.StartAgentCall(ctx, session.ID, "第二条消息", "req-2")
	if err != nil || call2 == "" {
		t.Fatalf("结算后应可受理下一条: call=%q err=%v", call2, err)
	}
}
