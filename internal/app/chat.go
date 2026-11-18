package app

import (
	"context"
	"errors"
	"log"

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
	session, err := s.Store.GetAgentSession(ctx, sessionID)
	if err != nil {
		return AgentChatResult{}, err
	}
	_, inserted, err := s.Store.InsertAgentUserMessage(ctx, sessionID, content, requestID)
	if err != nil {
		return AgentChatResult{}, err
	}
	if !inserted {
		reply, err := s.Store.AgentMessageByRequest(ctx, sessionID, requestID, "assistant")
		if errors.Is(err, store.ErrAgentMessageNotFound) {
			return AgentChatResult{}, ErrAgentRequestPending
		}
		if err != nil {
			return AgentChatResult{}, err
		}
		return AgentChatResult{Message: reply, Replayed: true}, nil
	}

	callID, err := s.Store.AuthorizeAgentCall(ctx, sessionID, requestID)
	if err != nil {
		return AgentChatResult{}, err
	}
	turns, err := s.agentTurns(ctx, sessionID)
	if err != nil {
		return AgentChatResult{}, err
	}

	client := s.agentLLM(ctx, session)
	if client == nil {
		if err := s.Store.FinishAgentCall(ctx, callID, "denied"); err != nil {
			return AgentChatResult{}, err
		}
		reply, err := s.Store.InsertAgentAssistantMessage(ctx, sessionID,
			"模型未配置，本次请求未发送。", "failed", requestID, &callID)
		return AgentChatResult{Message: reply}, err
	}

	answer, sendErr := client.ChatTurns(ctx, turns)
	if sendErr != nil {
		if err := s.Store.FinishAgentCall(ctx, callID, "unknown"); err != nil {
			return AgentChatResult{}, err
		}
		reply, err := s.Store.InsertAgentAssistantMessage(ctx, sessionID,
			"模型请求失败（网络或供应商拒绝），未自动重试。", "failed", requestID, &callID)
		return AgentChatResult{Message: reply}, err
	}

	var promptTokens, completionTokens *int
	if answer.Usage != nil {
		promptTokens = &answer.Usage.PromptTokens
		completionTokens = &answer.Usage.CompletionTokens
	}
	if err := s.Store.CompleteAgentCall(ctx, callID, promptTokens, completionTokens); err != nil {
		return AgentChatResult{}, err
	}
	reply, err := s.Store.InsertAgentAssistantMessage(ctx, sessionID,
		answer.Content, "completed", requestID, &callID)
	return AgentChatResult{Message: reply}, err
}

// agentLLM 按会话选择的 profile 构造客户端。profile 不存在、已停用或读取
// 失败时回退默认客户端；APIKey 始终取基础配置，不来自 profile 或数据库。
func (s *Service) agentLLM(ctx context.Context, session store.AgentSession) *llm.Client {
	if s.LLM == nil || session.ModelProfileID == nil {
		return s.LLM
	}
	profile, err := s.Store.GetModelProfile(ctx, *session.ModelProfileID)
	if err != nil {
		if !errors.Is(err, store.ErrModelProfileNotFound) {
			log.Printf("agent: 读取模型配置 %s 失败，回退默认: %v", *session.ModelProfileID, err)
		}
		return s.LLM
	}
	if !profile.Enabled {
		return s.LLM
	}
	cfg := s.LLMConfig
	if profile.BaseURL != "" {
		cfg.BaseURL = profile.BaseURL
	}
	if profile.Model != "" {
		cfg.Model = profile.Model
	}
	if profile.TimeoutSeconds > 0 {
		cfg.Timeout = profile.TimeoutSeconds
	}
	return llm.New(cfg)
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
