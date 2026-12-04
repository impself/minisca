package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/impself/minisca/internal/config"
)

type Client struct { /* cfg + http.Client */
	llmConfig config.LLMConfig
	client    http.Client
	// gatewayBound、profileID 与 configVersion 仅在隔离 Worker 经受控内网网关
	// 调用时设置：让授权、实际发送与账本记录绑定到同一份模型配置内容版本。
	gatewayBound  bool
	profileID     string
	configVersion string
}

// GatewayModelMeta 是受控内网模型网关向隔离 Worker 提供的非敏感模型元信息。
// 绝不包含上游供应商地址或真实 API Key。
type GatewayModelMeta struct {
	Model          string `json:"model"`
	ProfileID      string `json:"profile_id"`
	ConfigVersion  string `json:"config_version"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

const maxResponseBytes = 16 << 20

func readBoundedBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBytes {
		return nil, fmt.Errorf("response body exceeds %d bytes limit", maxResponseBytes)
	}
	return body, nil
}

func New(cfg config.LLMConfig) *Client {
	return &Client{
		llmConfig: cfg,
		client: http.Client{
			Transport: defaultTransport,
			// 不设置单次 HTTP 总超时，避免长思维链流式输出中途被截断；
			// 取消完全由调用方 ctx 控制，首字节响应由 Transport.ResponseHeaderTimeout 兜底。
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// WithGatewayModel 返回绑定到具体模型与配置编号（空串表示网关静态上游）的派生客户端。
func (c *Client) WithGatewayModel(meta GatewayModelMeta) *Client {
	nextCfg := c.llmConfig
	if strings.TrimSpace(meta.Model) != "" {
		nextCfg.Model = strings.TrimSpace(meta.Model)
	}
	if meta.TimeoutSeconds >= 0 {
		nextCfg.Timeout = meta.TimeoutSeconds
	}
	return &Client{
		llmConfig:     nextCfg,
		gatewayBound:  true,
		profileID:     strings.TrimSpace(meta.ProfileID),
		configVersion: strings.TrimSpace(meta.ConfigVersion),
		client: http.Client{
			Transport: gatewayTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// FetchGatewayActiveModel 向受控内网网关查询当前生效的非敏感模型名与配置编号。
func (c *Client) FetchGatewayActiveModel(ctx context.Context) (GatewayModelMeta, error) {
	endpoint := strings.TrimRight(c.llmConfig.BaseURL, "/") + "/active-model"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return GatewayModelMeta{}, fmt.Errorf("build gateway meta request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.llmConfig.APIKey)

	resp, err := c.client.Do(req)
	if err != nil {
		return GatewayModelMeta{}, fmt.Errorf("fetch gateway active model failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return GatewayModelMeta{}, fmt.Errorf("read gateway active model response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GatewayModelMeta{}, parseAPIError(resp.StatusCode, body)
	}
	var meta GatewayModelMeta
	if err := json.Unmarshal(body, &meta); err != nil {
		return GatewayModelMeta{}, fmt.Errorf("parse gateway active model response: %w", err)
	}
	if strings.TrimSpace(meta.Model) == "" || strings.TrimSpace(meta.ConfigVersion) == "" {
		return GatewayModelMeta{}, fmt.Errorf("gateway active model response missing model or config_version")
	}
	return meta, nil
}

// Usage 是服务端报告的一次调用 token 用量，字段语义见 Reply.Usage。
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
}

// StreamDelta 表示流式响应中的一次增量输出（思考过程或正文片段）。
type StreamDelta struct {
	Reasoning string `json:"reasoning,omitempty"`
	Content   string `json:"content,omitempty"`
}

type Reply struct {
	Content string
	// Reasoning 是供应商返回的思考文本（reasoning_content / reasoning 字段）；
	// 端点不返回时为空串。供界面可折叠展示，不替代源码证据。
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

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// chatRequest / chatResponse 是 OpenAI 兼容 chat/completions 协议的最小子集。
type chatRequest struct {
	Model         string         `json:"model"`
	Messages      []chatMessage  `json:"messages"`
	MaxTokens     int            `json:"max_tokens,omitempty"`
	Stream        bool           `json:"stream,omitempty"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
		} `json:"message"`
	} `json:"choices"`
	// 指针：nil = 响应体没有 usage 对象，与对象存在但数值为 0 区分。
	Usage *Usage `json:"usage"`
}

type chatStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
		} `json:"delta"`
	} `json:"choices"`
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
	return c.complete(ctx, []chatMessage{{Role: "user", Content: userPrompt}}, 0)
}

// Review 将工具说明与不受信任的源码材料分开提交；不向模型发送 max_tokens 截断限制。
func (c *Client) Review(ctx context.Context, instruction, materials string, _ int) (Reply, error) {
	return c.complete(ctx, []chatMessage{{Role: "system", Content: instruction}, {Role: "user", Content: materials}}, 0)
}

// ReviewStream 以流式发送源码审查请求，实时回调思考与正文增量，结束返回聚合后的完整 Reply；
// 不向模型发送 max_tokens 截断限制。
func (c *Client) ReviewStream(ctx context.Context, instruction, materials string, _ int, onDelta func(StreamDelta)) (Reply, error) {
	return c.completeStream(ctx, []chatMessage{{Role: "system", Content: instruction}, {Role: "user", Content: materials}}, 0, onDelta)
}

// Turn 是通用会话发给模型的一轮文本，role 只取 system/user/assistant。
type Turn struct {
	Role    string
	Content string
}

// ChatTurns 按给定顺序发送多轮文本。调用方负责组装历史与系统提示。
// maxOutputTokens 与 Review 同义：正数限制本次输出，0 表示不设限。
func (c *Client) ChatTurns(ctx context.Context, turns []Turn, maxOutputTokens int) (Reply, error) {
	messages := make([]chatMessage, 0, len(turns))
	for _, turn := range turns {
		messages = append(messages, chatMessage{Role: turn.Role, Content: turn.Content})
	}
	return c.complete(ctx, messages, maxOutputTokens)
}

// ChatTurnsStream 以流式发送多轮对话，实时回调思考与正文增量，结束返回聚合后的完整 Reply。
func (c *Client) ChatTurnsStream(ctx context.Context, turns []Turn, onDelta func(StreamDelta)) (Reply, error) {
	messages := make([]chatMessage, 0, len(turns))
	for _, turn := range turns {
		messages = append(messages, chatMessage{Role: turn.Role, Content: turn.Content})
	}
	return c.completeStream(ctx, messages, 0, onDelta)
}

func (c *Client) complete(ctx context.Context, messages []chatMessage, maxOutputTokens int) (Reply, error) {
	payload, err := json.Marshal(chatRequest{
		Model:     c.llmConfig.Model,
		Messages:  messages,
		MaxTokens: maxOutputTokens,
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
	c.applyGatewayHeaders(req)

	resp, err := c.client.Do(req)
	if err != nil {
		return Reply{}, fmt.Errorf("llm request failed (network/timeout): %w", err)
	}
	defer resp.Body.Close()

	body, err := readBoundedBody(resp.Body)
	if err != nil {
		return Reply{}, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Reply{}, parseAPIError(resp.StatusCode, body)
	}
	return parseJSONReply(body)
}

func (c *Client) completeStream(ctx context.Context, messages []chatMessage, maxOutputTokens int, onDelta func(StreamDelta)) (Reply, error) {
	payload, err := json.Marshal(chatRequest{
		Model:         c.llmConfig.Model,
		Messages:      messages,
		MaxTokens:     maxOutputTokens,
		Stream:        true,
		StreamOptions: &streamOptions{IncludeUsage: true},
	})
	if err != nil {
		return Reply{}, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint(), bytes.NewReader(payload))
	if err != nil {
		return Reply{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Authorization", "Bearer "+c.llmConfig.APIKey)
	c.applyGatewayHeaders(req)

	resp, err := c.client.Do(req)
	if err != nil {
		return Reply{}, fmt.Errorf("llm request failed (network/timeout): %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, readErr := readBoundedBody(resp.Body)
		if readErr != nil {
			return Reply{}, fmt.Errorf("read error response: %w", readErr)
		}
		return Reply{}, parseAPIError(resp.StatusCode, body)
	}

	// 部分兼容端点忽略 stream:true 直接返回 JSON，平滑回退。
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		body, readErr := readBoundedBody(resp.Body)
		if readErr != nil {
			return Reply{}, fmt.Errorf("read response: %w", readErr)
		}
		reply, parseErr := parseJSONReply(body)
		if parseErr != nil {
			return Reply{}, parseErr
		}
		if onDelta != nil && (reply.Reasoning != "" || reply.Content != "") {
			onDelta(StreamDelta{Reasoning: reply.Reasoning, Content: reply.Content})
		}
		return reply, nil
	}

	return readChatStream(resp.Body, onDelta)
}

func readChatStream(body io.Reader, onDelta func(StreamDelta)) (Reply, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 2*1024*1024)

	var contentBuf strings.Builder
	var reasoningBuf strings.Builder
	var usage *Usage

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		raw, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		data := strings.TrimSpace(raw)
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			if contentBuf.Len() == 0 {
				return Reply{Usage: usage}, fmt.Errorf("llm stream completed without content")
			}
			return Reply{Content: contentBuf.String(), Reasoning: reasoningBuf.String(), Usage: usage}, nil
		}
		var chunk chatStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return Reply{Usage: usage}, fmt.Errorf("parse llm stream chunk: %w", err)
		}
		if chunk.Choices == nil && chunk.Usage == nil {
			return Reply{Usage: usage}, fmt.Errorf("llm stream chunk has no choices or usage")
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		d := chunk.Choices[0].Delta
		reasoning := d.ReasoningContent
		if reasoning == "" {
			reasoning = d.Reasoning
		}
		if reasoning != "" {
			reasoningBuf.WriteString(reasoning)
		}
		if d.Content != "" {
			contentBuf.WriteString(d.Content)
		}
		if onDelta != nil && (reasoning != "" || d.Content != "") {
			onDelta(StreamDelta{Reasoning: reasoning, Content: d.Content})
		}
	}
	if err := scanner.Err(); err != nil {
		// 保留已接收的文本：调用被中止时，调用方据此保存部分回复。
		return Reply{Content: contentBuf.String(), Reasoning: reasoningBuf.String(), Usage: usage},
			fmt.Errorf("read stream response: %w", err)
	}
	return Reply{Usage: usage}, fmt.Errorf("llm stream ended before completion marker: %w", io.ErrUnexpectedEOF)
}

func parseAPIError(statusCode int, body []byte) error {
	var ae apiErrorResponse
	msg := truncate(body, 200)
	if json.Unmarshal(body, &ae) == nil && ae.Error.Message != "" {
		msg = ae.Error.Message
	}
	return &APIError{StatusCode: statusCode, Message: msg}
}

func parseJSONReply(body []byte) (Reply, error) {
	var cr chatResponse
	if err := json.Unmarshal(body, &cr); err != nil {
		return Reply{}, fmt.Errorf("parse response: %w", err)
	}
	if len(cr.Choices) == 0 {
		return Reply{}, fmt.Errorf("llm response has no choices (body: %s)", truncate(body, 200))
	}
	msg := cr.Choices[0].Message
	reasoning := msg.ReasoningContent
	if reasoning == "" {
		reasoning = msg.Reasoning
	}
	return Reply{
		Content:   msg.Content,
		Reasoning: reasoning,
		Usage:     cr.Usage,
	}, nil
}

// applyGatewayHeaders 将本次授权绑定的配置身份传递给受控内网网关，避免
// 授权与发送间隙发生配置切换导致账本与实际模型不一致。
func (c *Client) applyGatewayHeaders(req *http.Request) {
	if !c.gatewayBound {
		return
	}
	if c.configVersion != "" {
		req.Header.Set("X-Minisca-Config-Version", c.configVersion)
	}
	if c.profileID != "" {
		req.Header.Set("X-Minisca-Profile-Id", c.profileID)
		return
	}
	req.Header.Set("X-Minisca-Static-Upstream", "1")
}

// truncate 截断非 JSON 的错误响应体（如 502 的 HTML 错误页），别灌满日志。
func truncate(b []byte, n int) string {
	if len(b) > n {
		return string(b[:n]) + "..."
	}
	return string(b)
}
