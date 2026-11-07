package llm_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
)

// TestChatContextTimeout 验证调用方的 context deadline 会沿
// Chat -> http.NewRequestWithContext -> net/http 传到真实 HTTP 请求，
// 超时后返回可判定的错误，而不是服务端返回的 APIError。
//
// 设计取舍：
//   - 黑盒测试（package llm_test）：只依赖 New/Chat 的公开行为，不绑定内部字段。
//   - Timeout: 0 关闭 http.Client.Timeout，只留 context 一条超时路径，
//     避免两个超时机制互相掩盖。http.Client.Timeout 与真实模型超时留到
//     P0 的端到端步骤验证。
//   - handler 监听 r.Context().Done()：客户端断开后立即退出，
//     否则 srv.Close() 会等 handler 睡满 handlerDelay。
func TestChatContextTimeout(t *testing.T) {
	const (
		ctxTimeout   = 100 * time.Millisecond
		handlerDelay = 2 * time.Second
		elapsedLimit = 500 * time.Millisecond
	)

	requestReceived := make(chan struct{}, 1)
	serverCtxDone := make(chan struct{}, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 先把请求体读完，服务端才能进入后台读、感知客户端断开；
		// 否则请求 context 要等 handler 返回才结束。
		_, _ = io.Copy(io.Discard, r.Body)
		requestReceived <- struct{}{}
		select {
		case <-time.After(handlerDelay):
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"too late"}}]}`))
		case <-r.Context().Done():
			// 客户端超时后连接关闭，服务端请求 context 同步结束。
			serverCtxDone <- struct{}{}
		}
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{
		BaseURL: srv.URL,
		APIKey:  "test-key",
		Model:   "test-model",
		Timeout: 0,
	})

	ctx, cancel := context.WithTimeout(context.Background(), ctxTimeout)
	defer cancel()

	start := time.Now()
	_, err := client.Chat(ctx, "ping")
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("want timeout error, got nil")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want errors.Is(err, context.DeadlineExceeded) = true, got err = %v", err)
	}
	var apiErr *llm.APIError
	if errors.As(err, &apiErr) {
		t.Fatalf("timeout must not be classified as *llm.APIError, got %#v", apiErr)
	}
	if elapsed >= elapsedLimit {
		t.Fatalf("Chat returned too slowly: %v (want < %v; handler would wait %v)",
			elapsed, elapsedLimit, handlerDelay)
	}

	// 证明请求确实发到了服务端，context 传播路径被真正执行。
	select {
	case <-requestReceived:
	case <-time.After(elapsedLimit):
		t.Fatal("server did not receive the request; context propagation was not exercised")
	}
	// 证明取消/超时也传到了服务端，而不是只是客户端提前放弃。
	select {
	case <-serverCtxDone:
	case <-time.After(elapsedLimit):
		t.Fatal("server-side request context was not canceled after client timeout")
	}

	t.Logf("Chat returned after %v with err: %v", elapsed.Round(time.Millisecond), err)
}

// TestChatUsage 验证 usage 的已知/未知语义（MVP 文档 §7.3：null 与实际零分别保存）：
//   - 响应带 usage 对象且有数值 → Reply.Usage 非 nil，数值原样传递
//   - 响应没有 usage 对象       → Reply.Usage == nil（未知），不得伪造为 0
//   - usage 对象存在但显式为 0   → 非 nil 且数值为 0（服务端明确报告的零）
func TestChatUsage(t *testing.T) {
	tests := []struct {
		name string
		body string
		want *llm.Usage
	}{
		{
			name: "usage present with values",
			body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":18,"completion_tokens":48}}`,
			want: &llm.Usage{PromptTokens: 18, CompletionTokens: 48},
		},
		{
			name: "usage object missing",
			body: `{"choices":[{"message":{"content":"ok"}}]}`,
			want: nil,
		},
		{
			name: "usage explicitly zero",
			body: `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":0,"completion_tokens":0}}`,
			want: &llm.Usage{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, tt.body)
			}))
			defer srv.Close()

			client := llm.New(config.LLMConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", Timeout: 5})
			reply, err := client.Chat(context.Background(), "ping")
			if err != nil {
				t.Fatalf("Chat() error: %v", err)
			}
			if reply.Content != "ok" {
				t.Errorf("Content = %q, want %q", reply.Content, "ok")
			}
			if !usageEqual(reply.Usage, tt.want) {
				t.Errorf("Usage = %+v, want %+v", reply.Usage, tt.want)
			}
		})
	}
}

func usageEqual(got, want *llm.Usage) bool {
	if (got == nil) != (want == nil) {
		return false
	}
	if got == nil {
		return true
	}
	return *got == *want
}

// TestChatAPIError 验证 HTTP 4xx/5xx 被分类为 *llm.APIError（与网络/超时错误区分），
// 且错误消息优先取响应体 error.message；非 JSON 错误页（如 502 HTML）退化为截断的原文。
func TestChatAPIError(t *testing.T) {
	t.Run("json error message preferred", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, `{"error":{"message":"Invalid API key"}}`)
		}))
		defer srv.Close()

		client := llm.New(config.LLMConfig{BaseURL: srv.URL, APIKey: "bad", Model: "m", Timeout: 5})
		_, err := client.Chat(context.Background(), "ping")
		if err == nil {
			t.Fatal("want error, got nil")
		}
		var apiErr *llm.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("want *llm.APIError, got %T: %v", err, err)
		}
		if apiErr.StatusCode != http.StatusUnauthorized {
			t.Errorf("StatusCode = %d, want 401", apiErr.StatusCode)
		}
		if apiErr.Message != "Invalid API key" {
			t.Errorf("Message = %q, want %q", apiErr.Message, "Invalid API key")
		}
	})

	t.Run("non-json body falls back to truncated text", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusBadGateway)
			_, _ = fmt.Fprint(w, `<html><body>Bad Gateway</body></html>`)
		}))
		defer srv.Close()

		client := llm.New(config.LLMConfig{BaseURL: srv.URL, APIKey: "k", Model: "m", Timeout: 5})
		_, err := client.Chat(context.Background(), "ping")
		var apiErr *llm.APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("want *llm.APIError, got %T: %v", err, err)
		}
		if apiErr.StatusCode != http.StatusBadGateway {
			t.Errorf("StatusCode = %d, want 502", apiErr.StatusCode)
		}
		if !strings.HasPrefix(apiErr.Message, "<html>") {
			t.Errorf("Message = %q, want HTML fallback text", apiErr.Message)
		}
	})
}
