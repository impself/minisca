package app

import (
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
	reply, err := service.SendAgentMessage(ctx, session.ID, "核对发送资格", "other-address")
	if err != nil || reply.Message.Status != "failed" {
		t.Fatalf("应保存未发送的回复：%+v err=%v", reply, err)
	}
	calls, err := service.Store.AgentModelCalls(ctx, session.ID, 10)
	if err != nil || len(calls) != 1 || calls[0].Status != "denied" {
		t.Fatalf("不同地址的请求应标记 denied：%+v err=%v", calls, err)
	}
}
