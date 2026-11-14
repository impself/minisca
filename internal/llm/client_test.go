package llm_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
)

func TestChatInvalidEndpoint(t *testing.T) {
	client := llm.New(config.LLMConfig{BaseURL: ":invalid", Timeout: 1})
	if _, err := client.Chat(t.Context(), "检查无效地址"); err == nil || !strings.Contains(err.Error(), "build request") {
		t.Fatalf("无效地址应在发送前拒绝：%v", err)
	}
}

func TestChatCanceledContext(t *testing.T) {
	client := llm.New(config.LLMConfig{BaseURL: "http://127.0.0.1:1", Timeout: 1})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := client.Chat(ctx, "检查已取消请求"); !errors.Is(err, context.Canceled) {
		t.Fatalf("应保留取消原因：%v", err)
	}
}

func TestReviewExpiredContext(t *testing.T) {
	client := llm.New(config.LLMConfig{BaseURL: "http://127.0.0.1:1", Timeout: 1})
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := client.Review(ctx, "只读审查", "检查已过期请求"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应保留超时原因：%v", err)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	err := &llm.APIError{StatusCode: 401, Message: "unauthorized"}
	if got := err.Error(); got != "LLM 请求失败 (HTTP 401): unauthorized" {
		t.Fatalf("错误信息不符：%s", got)
	}
}
