package app

import (
	"context"
	"encoding/json"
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

func (s *Service) handleModelRequest(ctx context.Context, gate *modelgate.Service, scanID, runID, executorID string, msg map[string]json.RawMessage, authorize authorizeModelRequest) map[string]any {
	// purpose/instruction/materials 由 Python 放在消息顶层。材料内容按
	// UTF-8 字节数设上限，超限直接拒绝，不登记不发送。
	instruction := rawString(msg, "instruction")
	materials := rawString(msg, "materials")
	if len([]byte(materials)) > materialsByteLimit {
		return failResult("materials_too_large")
	}
	// 发送前按输入估算预留预算，并取回按剩余预算允许的输出上限。
	estInput := modelgate.EstimateTokens(instruction + materials)
	// 用户请求暂停：与预算耗尽同样不登记、不发送，由 Python 按暂停收尾并保存检查点。
	if ctrl := s.runControlOf(runID); ctrl != nil && ctrl.pause.Load() {
		return map[string]any{"type": "model.result", "ok": false, "reason": "user_paused",
			"error": "用户请求暂停，本次模型请求未发送"}
	}
	// 每次请求都读取当前生效模型并随调用登记：运行中途切换模型后，
	// 后续用量记在实际使用的模型名下。生效配置不可用时直接拒绝，绝不回退默认服务。
	client, modelName, profileID, resolveErr := s.resolveScanLLM(ctx)
	decision, err := authorize(ctx, scanID, runID, rawString(msg, "request_id"), rawString(msg, "purpose"), estInput, modelName, profileID)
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
	purpose := rawString(msg, "purpose")
	live := s.liveRun(scanID, runID, executorID)
	live.start(purpose)
	defer live.finish()
	reply, err := client.ReviewStream(ctx, instruction, materials, 0, func(d llm.StreamDelta) {
		if d.Reasoning != "" {
			live.append(d.Reasoning)
		}
		if d.Content != "" {
			live.appendContent(purpose, len(d.Content))
		}
	})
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
	var promptTokens, completionTokens *int
	if reply.Usage != nil {
		promptTokens, completionTokens = &reply.Usage.PromptTokens, &reply.Usage.CompletionTokens
		usage = map[string]any{"prompt_tokens": reply.Usage.PromptTokens,
			"completion_tokens": reply.Usage.CompletionTokens}
	}
	if err := gate.Complete(settleCtx, decision.CallID, promptTokens, completionTokens); err != nil {
		return failResult(err.Error())
	}
	return map[string]any{"type": "model.result", "ok": true,
		"content": reply.Content, "call_id": decision.CallID, "usage": usage}
}
