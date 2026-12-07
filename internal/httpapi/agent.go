package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

const (
	maxAgentMessageRunes = 8000
	maxAgentBodyBytes    = 1 << 16
	agentMessageLimit    = 200
	agentCallLimit       = 100
)

func limitAgentBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxAgentBodyBytes)
		c.Next()
	}
}

// createAgentSession 新建一条不依赖源码快照的通用会话。
// 请求体可省略；携带 {"project_id": "..."} 时新会话直接挂在对应项目下。
func (a api) createAgentSession(c *gin.Context) {
	var projectID *string
	if c.Request.ContentLength != 0 {
		var body struct {
			ProjectID string `json:"project_id"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
			return
		}
		if body.ProjectID != "" {
			if !validUUID(body.ProjectID) {
				respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID")
				return
			}
			if _, err := a.svc.Store.GetProject(c.Request.Context(), body.ProjectID); err != nil {
				respondError(c, http.StatusBadRequest, "project_not_found", "项目不存在或已删除")
				return
			}
			id := body.ProjectID
			projectID = &id
		}
	}
	session, err := a.svc.Store.CreateAgentSession(c.Request.Context(), projectID)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusCreated, session)
}

// listAgentSessions 实现 GET /api/agent/sessions：按标题搜索、分页返回。
func (a api) listAgentSessions(c *gin.Context) {
	limit, offset, ok := pageParams(c)
	if !ok {
		return
	}
	query := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(query) > 100 {
		respondError(c, http.StatusBadRequest, "invalid_query", "搜索词超过长度限制")
		return
	}
	sessions, total, err := a.svc.Store.ListAgentSessions(c.Request.Context(), limit, offset, query)
	if err != nil {
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, gin.H{"sessions": sessions, "total": total})
}

// agentSessionDetail 返回会话的已保存消息与模型调用账本，读取不触发模型。
func (a api) agentSessionDetail(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	ctx := c.Request.Context()
	session, err := a.svc.Store.GetAgentSession(ctx, id)
	if errors.Is(err, store.ErrAgentSessionNotFound) {
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
		return
	}
	if err != nil {
		respondInternal(c, err)
		return
	}
	messages, err := a.svc.Store.AgentMessages(ctx, id, agentMessageLimit)
	if err != nil {
		respondInternal(c, err)
		return
	}
	calls, err := a.svc.Store.AgentModelCalls(ctx, id, agentCallLimit)
	if err != nil {
		respondInternal(c, err)
		return
	}
	generating := a.svc.IsAgentCallRunning(id)
	if !generating {
		for _, call := range calls {
			if call.Status == "authorized" {
				generating = true
				break
			}
		}
	}
	respondJSON(c, http.StatusOK, gin.H{"session": session, "messages": messages, "model_calls": calls, "generating": generating})
}

func (a api) deleteAgentSession(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	err := a.svc.Store.DeleteAgentSession(c.Request.Context(), id)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrAgentSessionNotFound):
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
	case errors.Is(err, store.ErrAgentSessionBusy):
		respondError(c, http.StatusConflict, "session_busy", "模型请求进行中，请等待完成后再删除")
	default:
		respondInternal(c, err)
	}
}

// sendAgentMessage 处理 POST /api/agent/sessions/:id/messages：入口验证
// 文本与提交键，真实模型请求由应用层执行并写入独立账本。
func (a api) sendAgentMessage(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	var body struct {
		Content string `json:"content"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_message", "消息须为 JSON 对象")
		return
	}
	if !utf8.ValidString(body.Content) || strings.TrimSpace(body.Content) == "" {
		respondError(c, http.StatusBadRequest, "invalid_message", "消息须为非空 UTF-8 文本")
		return
	}
	if utf8.RuneCountInString(body.Content) > maxAgentMessageRunes {
		respondError(c, http.StatusBadRequest, "invalid_message", "消息超过长度限制")
		return
	}
	requestID := c.GetHeader("Idempotency-Key")
	if requestID == "" || len(requestID) > maxIdempotencyKeyBytes {
		respondError(c, http.StatusBadRequest, "invalid_idempotency_key", "提交键缺失或超过长度限制")
		return
	}
	wantStream := strings.Contains(c.GetHeader("Accept"), "text/event-stream") || c.Query("stream") == "1"
	if wantStream {
		a.sendAgentMessageStream(c, id, strings.TrimSpace(body.Content), requestID)
		return
	}
	result, err := a.svc.SendAgentMessage(c.Request.Context(), id, strings.TrimSpace(body.Content), requestID)
	switch {
	case err == nil:
	case errors.Is(err, store.ErrAgentSessionNotFound):
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
		return
	case errors.Is(err, store.ErrDuplicateAgentRequest):
		respondError(c, http.StatusConflict, "duplicate_request", "提交键已关联其他请求")
		return
	case errors.Is(err, app.ErrAgentRequestPending):
		respondError(c, http.StatusConflict, "request_pending", "同一请求仍在处理，稍后重试")
		return
	case errors.Is(err, store.ErrAgentSessionGenerating):
		respondError(c, http.StatusConflict, "session_generating", "该会话正在生成回复，请等待完成后再发送")
		return
	default:
		respondInternal(c, err)
		return
	}
	respondJSON(c, http.StatusOK, result)
}

// cancelAgentCall 处理 POST /api/agent/sessions/:id/cancel：手动停止在途的模型调用。
// 已接收的部分回复照常保存，并经原来的流式响应返回给页面。
func (a api) cancelAgentCall(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	err := a.svc.CancelAgentCall(c.Request.Context(), id)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrAgentSessionNotFound):
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
	case errors.Is(err, app.ErrAgentCallNotRunning):
		respondError(c, http.StatusConflict, "call_not_running", "当前没有正在生成的回复")
	default:
		respondInternal(c, err)
	}
}

func (a api) sendAgentMessageStream(c *gin.Context, sessionID, content, requestID string) {
	startSSE(c)

	writeEvent := func(event string, payload any) {
		if c.Request.Context().Err() != nil {
			return
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return
		}
		_, _ = c.Writer.WriteString("event: " + event + "\ndata: " + string(data) + "\n\n")
		c.Writer.Flush()
	}

	result, err := a.svc.SendAgentMessageStream(c.Request.Context(), sessionID, content, requestID, func(d llm.StreamDelta) {
		writeEvent("delta", d)
	})
	if err != nil {
		code, msg := "internal_error", "模型请求失败"
		switch {
		case errors.Is(err, store.ErrAgentSessionNotFound):
			code, msg = "session_not_found", "会话不存在"
		case errors.Is(err, store.ErrDuplicateAgentRequest):
			code, msg = "duplicate_request", "提交键已关联其他请求"
		case errors.Is(err, app.ErrAgentRequestPending):
			code, msg = "request_pending", "同一请求仍在处理，稍后重试"
		case errors.Is(err, store.ErrAgentSessionGenerating):
			code, msg = "session_generating", "该会话正在生成回复，请等待完成后再发送"
		}
		writeEvent("error", map[string]string{"code": code, "message": msg})
		return
	}
	writeEvent("done", result)
}

// agentSessionEvents 只推送已保存的消息。浏览器重连由 Last-Event-ID
// 续传；连接断开不影响模型请求与消息落库。
func (a api) agentSessionEvents(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	after, ok := sseCursor(c)
	if !ok {
		return
	}
	openSSEFeed(c)

	ctx := c.Request.Context()
	poll := time.NewTicker(a.ssePoll)
	defer poll.Stop()
	heartbeat := time.NewTicker(a.sseHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		case <-poll.C:
			messages, err := a.svc.Store.AgentMessagesAfter(ctx, id, after, sseBatchLimit)
			if err != nil {
				log.Printf("sse: query agent messages of %s after %d: %v", id, after, err)
				return
			}
			for _, message := range messages {
				if err := writeAgentSSE(c, id, message); err != nil {
					return
				}
				after = message.Seq
			}
			c.Writer.Flush()
		}
	}
}

func writeAgentSSE(c *gin.Context, sessionID string, message store.AgentMessage) error {
	data, err := json.Marshal(map[string]any{"session_id": sessionID, "message": message})
	if err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("id: " + strconv.FormatInt(message.Seq, 10) + "\n"); err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("event: agent.message\n"); err != nil {
		return err
	}
	_, err = c.Writer.WriteString("data: " + string(data) + "\n\n")
	return err
}

func (a api) setAgentSessionProject(c *gin.Context) {
	a.setProjectRef(c, "id", "invalid_session_id", "会话编号须为 36 位 UUID",
		a.svc.Store.SetAgentSessionProject, "session_not_found", "会话不存在")
}

func (a api) setTaskProject(c *gin.Context) {
	a.setProjectRef(c, "id", "invalid_scan_id", "会话编号须为 36 位 UUID",
		a.svc.Store.SetTaskProject, "scan_not_found", "会话不存在")
}

func (a api) setProjectRef(c *gin.Context, idParam, invalidCode, invalidMessage string,
	set func(context.Context, string, *string) error, notFoundCode, notFoundMessage string) {
	id := c.Param(idParam)
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, invalidCode, invalidMessage)
		return
	}
	var body struct {
		ProjectID *string `json:"project_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	var projectID *string
	if body.ProjectID != nil {
		var ok bool
		projectID, ok = optionalRef(*body.ProjectID)
		if !ok {
			respondError(c, http.StatusBadRequest, "invalid_project_id", "项目编号须为 36 位 UUID 或空串")
			return
		}
	}
	err := set(c.Request.Context(), id, projectID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrProjectNotFound):
		respondError(c, http.StatusNotFound, "project_not_found", "项目不存在")
	case errors.Is(err, store.ErrAgentSessionNotFound), errors.Is(err, store.ErrTaskNotFound):
		respondError(c, http.StatusNotFound, notFoundCode, notFoundMessage)
	default:
		respondInternal(c, err)
	}
}

func (a api) setAgentSessionModel(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_session_id", "会话编号须为 36 位 UUID")
		return
	}
	var body struct {
		ProfileID *string `json:"profile_id"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		respondError(c, http.StatusBadRequest, "invalid_body", "请求体须为 JSON 对象")
		return
	}
	var profileID *string
	if body.ProfileID != nil {
		var ok bool
		profileID, ok = optionalRef(*body.ProfileID)
		if !ok {
			respondError(c, http.StatusBadRequest, "invalid_profile_id", "模型配置编号须为 36 位 UUID 或空串")
			return
		}
	}
	err := a.svc.Store.SetAgentSessionModel(c.Request.Context(), id, profileID)
	switch {
	case err == nil:
		respondJSON(c, http.StatusOK, gin.H{"ok": true})
	case errors.Is(err, store.ErrModelProfileNotFound):
		respondError(c, http.StatusNotFound, "profile_not_found", "模型配置不存在")
	case errors.Is(err, store.ErrAgentSessionNotFound):
		respondError(c, http.StatusNotFound, "session_not_found", "会话不存在")
	default:
		respondInternal(c, err)
	}
}
