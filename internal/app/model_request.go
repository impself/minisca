package app

import (
	"context"
	jsonv1 "encoding/json"
	"errors"
	"time"

	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/modelgate"
)

// handleModelRequest 经统一准入处理模型请求。run 模式且平台持有发送
// 客户端时真实调用供应商：成功结算用量，发送失败保留未知编号不重发；
// 明确没有发送资格（未配置模型、无运行绑定）登记 denied，与"已发送但
// 结果未知"区分。
type authorizeModelRequest func(context.Context, string, string, string, string, int, string, string) (modelgate.Decision, error)

func (s *Service) handleModelRequest(ctx context.Context, gate *modelgate.Service, scanID, runID, executorID string, msg map[string]jsonv1.RawMessage, authorize authorizeModelRequest) map[string]any {
	// 支持多轮 messages + 原生 tools 协议，以及旧版 instruction + materials 单轮模式。
	// 材料内容按 UTF-8 字节数设上限，超限直接拒绝，不登记不发送。
	instruction := rawString(msg, "instruction")
	materials := rawString(msg, "materials")
	var messages []llm.AgentMessage
	var toolDefs []llm.ToolDef
	if raw := msg["messages"]; len(raw) > 0 && string(raw) != "null" {
		if len(raw)+len(msg["tools"]) > materialsByteLimit {
			return failResult("materials_too_large")
		}
		if err := jsonv1.Unmarshal(raw, &messages); err != nil {
			return failResult("bad messages payload")
		}
		if rawTools := msg["tools"]; len(rawTools) > 0 && string(rawTools) != "null" {
			if err := jsonv1.Unmarshal(rawTools, &toolDefs); err != nil {
				return failResult("bad tools payload")
			}
		}
	} else if len(materials) > materialsByteLimit {
		return failResult("materials_too_large")
	}
	// 发送前按输入估算预留预算。
	var estInput int
	if len(messages) > 0 {
		estInput = modelgate.EstimateTokens(string(msg["messages"]) + string(msg["tools"]))
	} else {
		estInput = modelgate.EstimateTokens(instruction + materials)
	}
	// 用户请求暂停：与预算耗尽同样不登记、不发送，由 Python 按暂停收尾并保存检查点。
	if ctrl := s.runControlOf(runID); ctrl != nil && ctrl.pause.Load() {
		return map[string]any{"type": "model.result", "ok": false, "reason": "user_paused",
			"error": "用户请求暂停，本次模型请求未发送"}
	}
	// 每次请求都读取当前生效模型并按 purpose 应用可选分级路由，实际模型名随调用记入账本。
	purpose := rawString(msg, "purpose")
	client, modelName, profileID, resolveErr := s.resolveScanLLMForPurpose(ctx, purpose)
	decision, err := authorize(ctx, scanID, runID, rawString(msg, "request_id"), purpose, estInput, modelName, profileID)
	if err != nil {
		reason := "send_failed"
		if errors.Is(err, modelgate.ErrDuplicateRequest) {
			reason = "duplicate"
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": reason,
			"error": err.Error(), "call_id": decision.CallID}
	}
	if runID == "" || client == nil || resolveErr != nil {
		if err := gate.MarkDenied(ctx, decision.CallID); err != nil {
			return failResult(err.Error())
		}
		errMsg := "no send grant for this request"
		if resolveErr != nil {
			errMsg = resolveErr.Error()
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "no_grant",
			"error": errMsg, "call_id": decision.CallID}
	}
	live := s.liveRun(scanID, runID, executorID)
	live.start(purpose)
	defer live.finish()
	onDelta := func(d llm.StreamDelta) {
		if d.Reasoning != "" {
			live.append(d.Reasoning)
		}
		if d.Content != "" {
			live.appendContent(purpose, len(d.Content))
		}
	}
	var reply llm.Reply
	if len(messages) > 0 {
		reply, err = client.ReviewMessagesStream(ctx, messages, toolDefs, onDelta)
	} else {
		reply, err = client.ReviewStream(ctx, instruction, materials, onDelta)
	}
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		// 结果未知时保留原请求编号，禁止自动重发。
		if uerr := gate.MarkUnknownAfterAuthorize(settleCtx, decision.CallID); uerr != nil {
			return failResult(uerr.Error())
		}
		return map[string]any{"type": "model.result", "ok": false, "reason": "send_failed",
			"error": err.Error(), "call_id": decision.CallID}
	}
	var usage map[string]any
	var promptTokens, completionTokens, cachedTokens *int
	if reply.Usage != nil {
		promptTokens, completionTokens, cachedTokens = &reply.Usage.PromptTokens, &reply.Usage.CompletionTokens, &reply.Usage.CachedTokens
		usage = map[string]any{
			"prompt_tokens":     reply.Usage.PromptTokens,
			"completion_tokens": reply.Usage.CompletionTokens,
		}
		if reply.Usage.CachedTokens > 0 {
			usage["cached_tokens"] = reply.Usage.CachedTokens
		}
	}
	if err := gate.Complete(settleCtx, decision.CallID, promptTokens, completionTokens, cachedTokens); err != nil {
		return failResult(err.Error())
	}
	res := map[string]any{"type": "model.result", "ok": true,
		"content": reply.Content, "call_id": decision.CallID, "usage": usage}
	if len(reply.ToolCalls) > 0 {
		res["tool_calls"] = reply.ToolCalls
	}
	return res
}
