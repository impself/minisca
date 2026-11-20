package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

// agentChatHistoryLimit 控制一次请求携带的历史消息数量；超出时只送最近
// 这些消息，更早内容仍保留在会话记录中供查阅。
const agentChatHistoryLimit = 40

const agentChatSystemPrompt = `你是 MiniSCA Agent 工作台的通用助手。平台核心能力是代码安全分析：\
当用户提供源码审查报告、漏洞线索或源码片段时，优先给出可核对的依据与下一步验证方式；\
没有源码证据时明确说明推断或不确定的部分，不编造文件、行号或运行结果。`

// ErrAgentRequestPending 表示同一提交键已有用户消息但助手回复尚未保存。
var ErrAgentRequestPending = errors.New("agent request still in progress")

// AgentChatResult 是一次发送的结果。replayed 表示未产生新模型调用。
type AgentChatResult struct {
	Message  store.AgentMessage `json:"message"`
	Replayed bool               `json:"replayed"`
}

// SendAgentMessage 保存用户消息、经模型网关发送一次真实请求并保存回复。
// 同一 request_id 重复提交只回读已保存的助手消息，不重复调用模型。
func (s *Service) SendAgentMessage(ctx context.Context, sessionID, content, requestID string) (AgentChatResult, error) {
	return s.SendAgentMessageStream(ctx, sessionID, content, requestID, nil)
}

// SendAgentMessageStream 与 SendAgentMessage 语义一致，但以流式接收模型回复，
// 实时通过 onDelta 推送片段，最终保存完整回复。
func (s *Service) SendAgentMessageStream(ctx context.Context, sessionID, content, requestID string, onDelta func(llm.StreamDelta)) (AgentChatResult, error) {
	session, err := s.Store.GetAgentSession(ctx, sessionID)
	if err != nil {
		return AgentChatResult{}, err
	}
	client, err := s.agentLLM(ctx, session)
	if err != nil {
		return AgentChatResult{}, err
	}
	callID, err := s.Store.StartAgentCall(ctx, sessionID, content, requestID)
	if err != nil {
		return AgentChatResult{}, err
	}
	if callID == "" {
		reply, err := s.Store.AgentMessageByRequest(ctx, sessionID, requestID, "assistant")
		if errors.Is(err, store.ErrAgentMessageNotFound) {
			return AgentChatResult{}, ErrAgentRequestPending
		}
		if err != nil {
			return AgentChatResult{}, err
		}
		return AgentChatResult{Message: reply, Replayed: true}, nil
	}

	// 请求受理后，页面断开只停止输出，不取消模型调用与结果保存。
	reply, status := s.runAgentCall(context.WithoutCancel(ctx), sessionID, client, onDelta)
	var promptTokens, completionTokens *int
	if reply.Usage != nil {
		promptTokens = &reply.Usage.PromptTokens
		completionTokens = &reply.Usage.CompletionTokens
	}
	saveCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	message, err := s.Store.FinishAgentCall(saveCtx, callID, status, reply.Content, reply.Reasoning,
		promptTokens, completionTokens)
	return AgentChatResult{Message: message}, err
}

func (s *Service) runAgentCall(ctx context.Context, sessionID string, client *llm.Client, onDelta func(llm.StreamDelta)) (llm.Reply, string) {
	if client == nil {
		return llm.Reply{Content: "未配置可用于此地址的模型凭据，本次请求未发送。"}, "denied"
	}
	loadCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	turns, err := s.agentTurns(loadCtx, sessionID)
	cancel()
	if err != nil {
		return llm.Reply{Content: "读取对话历史失败，本次请求未发送。"}, "failed"
	}
	var answer llm.Reply
	var sendErr error
	if onDelta != nil {
		answer, sendErr = client.ChatTurnsStream(ctx, turns, onDelta)
	} else {
		answer, sendErr = client.ChatTurns(ctx, turns)
	}
	if sendErr != nil {
		return llm.Reply{Content: "未收到完整的模型回复，本次请求未自动重试。", Usage: answer.Usage}, "unknown"
	}
	return answer, "completed"
}

func (s *Service) agentLLM(ctx context.Context, session store.AgentSession) (*llm.Client, error) {
	if s.LLM == nil || session.ModelProfileID == nil {
		return s.LLM, nil
	}
	profile, err := s.Store.GetModelProfile(ctx, *session.ModelProfileID)
	if errors.Is(err, store.ErrModelProfileNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !profile.Enabled || (profile.BaseURL != "" &&
		strings.TrimRight(profile.BaseURL, "/") != strings.TrimRight(s.LLMConfig.BaseURL, "/")) {
		return nil, nil
	}
	cfg := s.LLMConfig
	if profile.Model != "" {
		cfg.Model = profile.Model
	}
	if profile.TimeoutSeconds > 0 {
		cfg.Timeout = profile.TimeoutSeconds
	}
	return llm.New(cfg), nil
}

// agentTurns 把已保存的会话整理为模型输入；失败的助手消息不进入上下文。
func (s *Service) agentTurns(ctx context.Context, sessionID string) ([]llm.Turn, error) {
	messages, err := s.Store.AgentMessages(ctx, sessionID, agentChatHistoryLimit)
	if err != nil {
		return nil, err
	}
	turns := make([]llm.Turn, 0, len(messages)+1)
	turns = append(turns, llm.Turn{Role: "system", Content: agentChatSystemPrompt})
	for _, message := range messages {
		if message.Content == "" || message.Role == "assistant" && message.Status != "completed" {
			continue
		}
		turns = append(turns, llm.Turn{Role: message.Role, Content: message.Content})
	}
	return turns, nil
}
