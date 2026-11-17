package httpapi

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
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
			events, err := a.svc.Store.ListScanEvents(ctx, id, after, sseBatchLimit)
			if err != nil {
				// 事件查询失败说明读取端出了问题，静默重试会让连接
				// 假装"实时"却推不出任何事件。记录原因并终止流，
				// 由浏览器重连机制恢复。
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
		// 历史保存的轮次事件可能带 reasoning_excerpt（内部推理不对外
		// 展示）；发送前剔除，已存内容不改写。
		var m map[string]any
		if json.Unmarshal(payload, &m) == nil {
			if _, ok := m["reasoning_excerpt"]; ok {
				delete(m, "reasoning_excerpt")
				if cleaned, err := json.Marshal(m); err == nil {
					payload = cleaned
				}
			}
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
