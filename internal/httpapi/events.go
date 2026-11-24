package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

const (
	defaultSSEPoll      = time.Second
	defaultSSEHeartbeat = 15 * time.Second
	sseBatchLimit       = 100
)

// scanEvents 实现 GET /api/scans/:id/events：SSE 只读取已提交事件，
// 首次订阅用 cursor 参数定位，浏览器自动重连带 Last-Event-ID，两者取
// 较大值后续传。连接保持打开（心跳维持），由页面在终态后主动关闭；
// 连接断开不影响后台状态。
func (a api) scanEvents(c *gin.Context) {
	id := c.Param("id")
	if !validUUID(id) {
		respondError(c, http.StatusBadRequest, "invalid_scan_id", "会话编号须为 36 位 UUID")
		return
	}
	after := int64(0)
	if s := c.Query("cursor"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_cursor", "cursor 须为非负整数")
			return
		}
		after = n
	}
	// 浏览器 EventSource 重连时自动携带 Last-Event-ID；与 cursor 取较大者，
	// 避免重连后回退重放。
	if s := c.GetHeader("Last-Event-ID"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_cursor", "Last-Event-ID 须为非负整数")
			return
		}
		if n > after {
			after = n
		}
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()
	// 写入初始注释，避免代理把空响应当作错误。
	_, _ = c.Writer.WriteString(": stream open\n\n")
	c.Writer.Flush()

	ctx := c.Request.Context()
	initialThinking, thinkingCh, unsubThinking := a.svc.SubscribeLiveThinking(id)
	defer unsubThinking()
	if initialThinking != nil {
		if err := writeLiveThinkingSSE(c, *initialThinking); err != nil {
			return
		}
		c.Writer.Flush()
	}

	poll := time.NewTicker(a.ssePoll)
	defer poll.Stop()
	heartbeat := time.NewTicker(a.sseHeartbeat)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case live := <-thinkingCh:
			if err := writeLiveThinkingSSE(c, live); err != nil {
				return
			}
			c.Writer.Flush()
		case <-heartbeat.C:
			if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		case <-poll.C:
			events, err := a.svc.Store.ListScanEvents(ctx, id, after, sseBatchLimit)
			if err != nil {
				log.Printf("sse: query events of %s after %d: %v", id, after, err)
				return
			}
			for _, e := range events {
				if err := writeSSE(c, e); err != nil {
					return
				}
				after = e.Seq
			}
			c.Writer.Flush()
		}
	}
}

func writeSSE(c *gin.Context, e store.Event) error {
	payload := e.Payload
	if e.Type == "run.round" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(payload, &fields); err != nil {
			return err
		}
		delete(fields, "reasoning")
		delete(fields, "reasoning_excerpt")
		var err error
		payload, err = json.Marshal(fields)
		if err != nil {
			return err
		}
	}
	data, err := json.Marshal(map[string]any{
		"scan_id":    e.ScanID,
		"type":       e.Type,
		"payload":    payload,
		"created_at": e.CreatedAt,
	})
	if err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("id: " + strconv.FormatInt(e.Seq, 10) + "\n"); err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("event: " + e.Type + "\n"); err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("data: " + string(data) + "\n\n"); err != nil {
		return err
	}
	return nil
}

// writeLiveThinkingSSE 推送瞬时模型思考增量：不写 id 行，不影响已提交事件的 Last-Event-ID 游标。
func writeLiveThinkingSSE(c *gin.Context, ev app.LiveThinkingEvent) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("event: run.thinking\n"); err != nil {
		return err
	}
	if _, err := c.Writer.WriteString("data: " + string(data) + "\n\n"); err != nil {
		return err
	}
	return nil
}
