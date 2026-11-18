package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/impself/minisca/internal/config"
	"io"
	"net/http"
	"strings"
	"time"
)

type Client struct { /* cfg + http.Client */
	llmConfig config.LLMConfig
	client    http.Client
}

func New(cfg config.LLMConfig) *Client {
	return &Client{
		llmConfig: cfg,
		client: http.Client{
			Timeout: time.Duration(cfg.Timeout) * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Usage 是服务端报告的一次调用 token 用量，字段语义见 Reply.Usage。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

type Reply struct {
	Content string
	// Reasoning 是供应商返回的思考文本（reasoning_content 字段）；
	// 端点不返回时为空串。只作过程记录展示，不参与审查结论。
	Reasoning string
	// Usage 为 nil 表示服务端响应中没有 usage 对象（未知），不能伪造为 0；
	// 对象存在但数值为 0 表示服务端明确报告的零。保存调用记录时，
	// usage_status=unknown/known 由 nil 与否推导。
	Usage *Usage
}

// APIError 表示服务端明确拒绝（HTTP 4xx/5xx），Message 优先取响应体里的
// error.message，解析不出则截取响应体前 200 字符兜底。
// 调用方用 errors.As(err, &apiErr) 识别，与网络/超时错误区分开。
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("LLM 请求失败 (HTTP %d): %s", e.StatusCode, e.Message)
}

// chatRequest / chatResponse 是 OpenAI 兼容 chat/completions 协议的最小子集。
type chatRequest struct {
	Model    string        `json:"model"`
	Messages []chatMessage `json:"messages"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   string `json:"content"`
			Reasoning string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
	// 指针：nil = 响应体没有 usage 对象，与对象存在但数值为 0 区分。
	Usage *Usage `json:"usage"`
}

// apiErrorResponse 是 OpenAI 兼容的错误负载：{"error":{"message":"..."}}
type apiErrorResponse struct {
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// endpoint 在 base_url 后拼 /chat/completions；TrimRight 防配置末尾多斜杠。
func (c *Client) endpoint() string {
	return strings.TrimRight(c.llmConfig.BaseURL, "/") + "/chat/completions"
}

// Chat 发一次非流式请求；错误要分类：网络/超时 vs HTTP 4xx/5xx（解析 error.message）
func (c *Client) Chat(ctx context.Context, userPrompt string) (Reply, error) {
	return c.complete(ctx, []chatMessage{{Role: "user", Content: userPrompt}})
}

// Review 将工具说明与不受信任的源码材料分开提交。
func (c *Client) Review(ctx context.Context, instruction, materials string) (Reply, error) {
	return c.complete(ctx, []chatMessage{{Role: "system", Content: instruction}, {Role: "user", Content: materials}})
}

// Turn 是通用会话发给模型的一轮文本，role 只取 system/user/assistant。
type Turn struct {
	Role    string
	Content string
}

// ChatTurns 按给定顺序发送多轮文本。调用方负责组装历史与系统提示。
func (c *Client) ChatTurns(ctx context.Context, turns []Turn) (Reply, error) {
	messages := make([]chatMessage, 0, len(turns))
	for _, turn := range turns {
		messages = append(messages, chatMessage{Role: turn.Role, Content: turn.Content})
	}
	return c.complete(ctx, messages)
}

func (c *Client) complete(ctx context.Context, messages []chatMessage) (Reply, error) {
	payload, err := json.Marshal(chatRequest{
		Model:    c.llmConfig.Model,
		Messages: messages,
	})
	if err != nil {
		return Reply{}, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
	if err != nil {
		return Reply{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.llmConfig.APIKey)

	resp, err := c.client.Do(req)
	if err != nil {
		// 网络层失败：DNS/连接拒绝/超时/ctx取消。%w 保留错误链，
		// 调用方可 errors.Is(err, context.DeadlineExceeded) 细分。
		return Reply{}, fmt.Errorf("llm request failed (network/timeout): %w", err)
	}
	defer resp.Body.Close()

	// body 只读一次，错误分支和成功分支共用
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return Reply{}, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var ae apiErrorResponse
		msg := truncate(body, 200)
		if json.Unmarshal(body, &ae) == nil && ae.Error.Message != "" {
			msg = ae.Error.Message
		}
		return Reply{}, &APIError{StatusCode: resp.StatusCode, Message: msg}
	}

	var cr chatResponse
	if err := json.Unmarshal(body, &cr); err != nil {
		return Reply{}, fmt.Errorf("parse response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return Reply{}, fmt.Errorf("llm response has no choices (body: %s)", truncate(body, 200))
	}

	return Reply{
		Content:   cr.Choices[0].Message.Content,
		Reasoning: cr.Choices[0].Message.Reasoning,
		Usage:     cr.Usage,
	}, nil
}

// truncate 截断非 JSON 的错误响应体（如 502 的 HTML 错误页），别灌满日志。
func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
