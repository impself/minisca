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
	if _, err := client.ChatTurns(ctx, []llm.Turn{
		{Role: "system", Content: "只读审查"}, {Role: "user", Content: "检查已过期请求"},
	}, 0); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("应保留超时原因：%v", err)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	err := &llm.APIError{StatusCode: 401, Message: "unauthorized"}
	if got := err.Error(); got != "LLM 请求失败 (HTTP 401): unauthorized" {
		t.Fatalf("错误信息不符：%s", got)
	}
}

// 连接探测依赖输出上限缩短等待：正数必须随请求发出，0 不得出现在请求体里。
func TestChatTurnsMaxOutputTokens(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		// 推理模型把额度耗在思考上时正文为空，仍是合法的成功响应。
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":""},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 5})
	turns := []llm.Turn{{Role: "user", Content: "Reply with OK."}}
	if _, err := client.ChatTurns(t.Context(), turns, 16); err != nil {
		t.Fatalf("受限输出请求应成功: %v", err)
	}
	if _, err := client.ChatTurns(t.Context(), turns, 0); err != nil {
		t.Fatalf("不限输出请求应成功: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("期望发出 2 次请求，实际 %d", len(bodies))
	}
	if !strings.Contains(bodies[0], `"max_tokens":16`) {
		t.Fatalf("探测请求应携带输出上限: %s", bodies[0])
	}
	if strings.Contains(bodies[1], "max_tokens") {
		t.Fatalf("输出上限为 0 时不应发送该字段: %s", bodies[1])
	}
}

// 手动停止生成依赖：流被取消时，错误里仍要带回已接收的部分文本。
func TestChatTurnsStreamCanceledKeepsPartial(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"先看鉴权\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第一段回复\"}}]}\n\n")
		flusher.Flush()
		// 不发结束标记：保持连接直到客户端取消。
		<-r.Context().Done()
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 10})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reply, err := client.ChatTurnsStream(ctx, []llm.Turn{{Role: "user", Content: "hi"}}, func(d llm.StreamDelta) {
		if d.Content != "" {
			cancel()
		}
	})
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("应返回取消原因: %v", err)
	}
	if reply.Content != "第一段回复" || reply.Reasoning != "先看鉴权" {
		t.Fatalf("被取消的流应带回已接收文本: %+v", reply)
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

func TestReviewOmitsMaxTokensAndPerRequestTimeout(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 1})
	reviewTurns := []llm.Turn{{Role: "system", Content: "sys"}, {Role: "user", Content: "src"}}
	if _, err := client.ChatTurns(t.Context(), reviewTurns, 0); err != nil {
		t.Fatalf("ChatTurns error: %v", err)
	}
	if _, err := client.ReviewStream(t.Context(), "sys", "src", nil); err != nil {
		t.Fatalf("ReviewStream error: %v", err)
	}
	if len(bodies) != 2 {
		t.Fatalf("期望 2 次请求，实际 %d", len(bodies))
	}
	for i, b := range bodies {
		if strings.Contains(b, "max_tokens") {
			t.Fatalf("第 %d 次审查请求不应携带 max_tokens: %s", i+1, b)
		}
	}
}

func TestReviewMessagesStreamWithToolCalls(t *testing.T) {
	var reqBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		reqBody = string(raw)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		chunks := []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.java\""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":",\"start\":1,\"end\":120}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":300,"completion_tokens":28}}`,
		}
		for _, c := range chunks {
			fmt.Fprintf(w, "data: %s\n\n", c)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 5})
	msgs := []llm.AgentMessage{
		{Role: "system", Content: "audit system"},
		{Role: "user", Content: "check a.java"},
	}
	toolDefs := []llm.ToolDef{{
		Type: "function",
		Function: llm.ToolFunction{
			Name:        "read",
			Description: "read file lines",
			Parameters:  []byte(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		},
	}}
	reply, err := client.ReviewMessagesStream(t.Context(), msgs, toolDefs, nil)
	if err != nil {
		t.Fatalf("ReviewMessagesStream error: %v", err)
	}
	if !strings.Contains(reqBody, `"tools"`) || !strings.Contains(reqBody, `"name":"read"`) {
		t.Fatalf("请求体未携带工具定义: %s", reqBody)
	}
	if len(reply.ToolCalls) != 1 {
		t.Fatalf("期望 1 条 tool_call，实际 %+v", reply.ToolCalls)
	}
	tc := reply.ToolCalls[0]
	if tc.ID != "call_1" || tc.Function.Name != "read" || tc.Function.Arguments != `{"path":"a.java","start":1,"end":120}` {
		t.Fatalf("tool_call 聚合不符: %+v", tc)
	}
	if reply.Usage == nil || reply.Usage.PromptTokens != 300 || reply.Usage.CompletionTokens != 28 {
		t.Fatalf("usage mismatch: %+v", reply.Usage)
	}
}

func TestUsageParsesCachedTokensAcrossProviders(t *testing.T) {
	cases := []struct {
		name       string
		stream     bool
		body       string
		wantPrompt int
		wantComp   int
		wantCached int
	}{
		{
			name:       "OpenAI/GLM prompt_tokens_details",
			body:       `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1200,"completion_tokens":40,"prompt_tokens_details":{"cached_tokens":960}}}`,
			wantPrompt: 1200, wantComp: 40, wantCached: 960,
		},
		{
			name:       "DeepSeek prompt_cache_hit_tokens",
			body:       `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1500,"completion_tokens":55,"prompt_cache_hit_tokens":1280,"prompt_cache_miss_tokens":220}}`,
			wantPrompt: 1500, wantComp: 55, wantCached: 1280,
		},
		{
			name:       "Stream SSE prompt_tokens_details",
			stream:     true,
			body:       "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":2000,\"completion_tokens\":30,\"prompt_tokens_details\":{\"cached_tokens\":1600}}}\n\ndata: [DONE]\n\n",
			wantPrompt: 2000, wantComp: 30, wantCached: 1600,
		},
		{
			name:       "No cache fields stays zero",
			body:       `{"choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":500,"completion_tokens":20}}`,
			wantPrompt: 500, wantComp: 20, wantCached: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				} else {
					w.Header().Set("Content-Type", "application/json")
				}
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()

			client := llm.New(config.LLMConfig{BaseURL: srv.URL, Model: "test-model", Timeout: 5})
			var (
				reply llm.Reply
				err   error
			)
			if tc.stream {
				reply, err = client.ReviewMessagesStream(t.Context(), []llm.AgentMessage{{Role: "user", Content: "hi"}}, nil, nil)
			} else {
				reply, err = client.Chat(t.Context(), "hi")
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if reply.Usage == nil {
				t.Fatal("expected non-nil usage")
			}
			if reply.Usage.PromptTokens != tc.wantPrompt || reply.Usage.CompletionTokens != tc.wantComp || reply.Usage.CachedTokens != tc.wantCached {
				t.Fatalf("got usage %+v, want prompt=%d completion=%d cached=%d",
					*reply.Usage, tc.wantPrompt, tc.wantComp, tc.wantCached)
			}
		})
	}
}
