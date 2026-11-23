package llm_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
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
	if _, err := client.Review(ctx, "只读审查", "检查已过期请求", 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应保留超时原因：%v", err)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	err := &llm.APIError{StatusCode: 401, Message: "unauthorized"}
	if got := err.Error(); got != "LLM 请求失败 (HTTP 401): unauthorized" {
		t.Fatalf("错误信息不符：%s", got)
	}
}

func TestChatTurnsStreamReasoningAndContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`{"choices":[{"delta":{"reasoning_content":"先检查鉴权"}}]}`,
			`{"choices":[{"delta":{"reasoning_content":"中间件逻辑"}}]}`,
			`{"choices":[{"delta":{"content":"发现一处"}}]}`,
			`{"choices":[{"delta":{"content":"越权风险"}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":45}}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 5})
	var gotReasoning, gotContent strings.Builder
	reply, err := client.ChatTurnsStream(t.Context(), []llm.Turn{{Role: "user", Content: "hi"}}, func(d llm.StreamDelta) {
		gotReasoning.WriteString(d.Reasoning)
		gotContent.WriteString(d.Content)
	})
	if err != nil {
		t.Fatalf("ChatTurnsStream error: %v", err)
	}
	if reply.Reasoning != "先检查鉴权中间件逻辑" || gotReasoning.String() != reply.Reasoning {
		t.Fatalf("reasoning mismatch: reply=%q streamed=%q", reply.Reasoning, gotReasoning.String())
	}
	if reply.Content != "发现一处越权风险" || gotContent.String() != reply.Content {
		t.Fatalf("content mismatch: reply=%q streamed=%q", reply.Content, gotContent.String())
	}
	if reply.Usage == nil || reply.Usage.PromptTokens != 120 || reply.Usage.CompletionTokens != 45 {
		t.Fatalf("usage mismatch: %+v", reply.Usage)
	}
}
