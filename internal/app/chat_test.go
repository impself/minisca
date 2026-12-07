package app

import (
	"context"
	"errors"
	"testing"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

func TestModelProfileCannotUseCredentialsForAnotherAddress(t *testing.T) {
	service := newTestService(t)
	ctx := t.Context()
	service.LLMConfig = config.LLMConfig{
		BaseURL: "http://127.0.0.1:1/v1", APIKey: "test-only", Timeout: 1,
	}
	service.LLM = llm.New(service.LLMConfig)
	session, err := service.Store.CreateAgentSession(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := service.Store.CreateModelProfile(ctx, store.ModelProfileInput{
		Name: "本地回归检查", BaseURL: "http://127.0.0.1:2/v1", Model: "local", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Store.SetAgentSessionModel(ctx, session.ID, &profile.ID); err != nil {
		t.Fatal(err)
	}
	reply, err := service.SendAgentMessageStream(ctx, session.ID, "核对发送资格", "other-address", nil)
	if err != nil || reply.Message.Status != "failed" {
		t.Fatalf("应保存未发送的回复：%+v err=%v", reply, err)
	}
	calls, err := service.Store.AgentModelCalls(ctx, session.ID, 10)
	if err != nil || len(calls) != 1 || calls[0].Status != "denied" {
		t.Fatalf("不同地址的请求应标记 denied：%+v err=%v", calls, err)
	}
}

// 停止生成只作用于本进程在途的调用：未登记时如实报告无在途调用，登记后
// 取消生效且注销后再次停止不会误报成功。
func TestAgentCallCancelOnlyWhenRunning(t *testing.T) {
	service := &Service{}
	if err := service.stopAgentCall("session-1"); !errors.Is(err, ErrAgentCallNotRunning) {
		t.Fatalf("无在途调用时应报告不可停止：%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	service.registerAgentCallCancel("session-1", cancel)
	if err := service.stopAgentCall("session-1"); err != nil {
		t.Fatalf("在途调用应可停止：%v", err)
	}
	if ctx.Err() == nil {
		t.Fatal("停止后调用上下文应已取消")
	}
	service.unregisterAgentCallCancel("session-1")
	if err := service.stopAgentCall("session-1"); !errors.Is(err, ErrAgentCallNotRunning) {
		t.Fatalf("调用结束后注销，再停止应报告无在途调用：%v", err)
	}
}

func TestIsAgentCallRunning(t *testing.T) {
	service := &Service{}
	if service.IsAgentCallRunning("s1") {
		t.Fatal("未登记时不应显示正在生成")
	}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	service.registerAgentCallCancel("s1", cancel)
	if !service.IsAgentCallRunning("s1") {
		t.Fatal("登记后应显示正在生成")
	}
	service.unregisterAgentCallCancel("s1")
	if service.IsAgentCallRunning("s1") {
		t.Fatal("注销后不应继续显示正在生成")
	}
}
