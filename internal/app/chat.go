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

	// 请求受理后，页面断开只停止输出，不取消模型调用与结果保存；只有用户
	// 手动停止才取消在途调用。受理本身保证该会话同一时刻只有这一条调用
	// 在途（StartAgentCall 在事务内拒绝第二条），取消登记与本次调用一一对应。
	callCtx, cancelCall := context.WithCancel(context.WithoutCancel(ctx))
	s.registerAgentCallCancel(sessionID, cancelCall)
	reply, status := s.runAgentCall(callCtx, sessionID, client, onDelta)
	s.unregisterAgentCallCancel(sessionID)
	cancelCall()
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
		answer, sendErr = client.ChatTurns(ctx, turns, 0)
	}
	if sendErr != nil {
		if ctx.Err() != nil {
			// 手动停止：调用上下文只被停止请求取消。已收到的部分回复如实
			// 保存；一个字都没收到时说明情况，不冒充模型回复。
			if strings.TrimSpace(answer.Content) == "" {
				answer.Content = "已手动停止生成，未收到模型回复。"
			}
			return answer, "failed"
		}
		return llm.Reply{Content: "未收到完整的模型回复，本次请求未自动重试。", Usage: answer.Usage}, "unknown"
	}
	return answer, "completed"
}

// ErrAgentCallNotRunning 表示该会话当前没有进行中的模型调用，不能执行手动停止。
var ErrAgentCallNotRunning = errors.New("agent call not running")

// CancelAgentCall 停止会话在途的模型调用：取消供应商请求，已接收的部分回复照常保存。
func (s *Service) CancelAgentCall(ctx context.Context, sessionID string) error {
	if _, err := s.Store.GetAgentSession(ctx, sessionID); err != nil {
		return err
	}
	return s.stopAgentCall(sessionID)
}

// stopAgentCall 取消本进程在途的模型调用；没有在途调用时如实报告，不冒充已停止。
func (s *Service) stopAgentCall(sessionID string) error {
	s.agentCancels.mu.Lock()
	cancel, running := s.agentCancels.m[sessionID]
	s.agentCancels.mu.Unlock()
	if !running {
		return ErrAgentCallNotRunning
	}
	cancel()
	return nil
}

// registerAgentCallCancel 登记会话在途调用的取消函数；同一会话同一时刻至多一个在途调用。
func (s *Service) registerAgentCallCancel(sessionID string, cancel context.CancelFunc) {
	s.agentCancels.mu.Lock()
	if s.agentCancels.m == nil {
		s.agentCancels.m = make(map[string]context.CancelFunc)
	}
	s.agentCancels.m[sessionID] = cancel
	s.agentCancels.mu.Unlock()
}

func (s *Service) unregisterAgentCallCancel(sessionID string) {
	s.agentCancels.mu.Lock()
	delete(s.agentCancels.m, sessionID)
	s.agentCancels.mu.Unlock()
}

// IsAgentCallRunning 报告本进程内该会话当前是否有在途的模型生成调用。
func (s *Service) IsAgentCallRunning(sessionID string) bool {
	s.agentCancels.mu.Lock()
	_, running := s.agentCancels.m[sessionID]
	s.agentCancels.mu.Unlock()
	return running
}

func (s *Service) agentLLM(ctx context.Context, session store.AgentSession) (*llm.Client, error) {
	if session.ModelProfileID == nil {
		client, _, _, err := s.resolveScanLLM(ctx)
		if err != nil {
			return nil, nil
		}
		return client, nil
	}
	profile, err := s.Store.GetModelProfile(ctx, *session.ModelProfileID)
	if errors.Is(err, store.ErrModelProfileNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !profile.Enabled {
		return nil, nil
	}
	client, _, err := s.buildClientFromProfile(profile)
	if err != nil {
		return nil, nil
	}
	return client, nil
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
