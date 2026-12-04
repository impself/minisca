package httpapi

import (
	"bytes"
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
	// 正常新事件由 PostgreSQL LISTEN/NOTIFY 毫秒级唤醒，轮询仅作断线/漏通知兜底。
	defaultSSEPoll      = 30 * time.Second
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
	after, ok := sseCursor(c)
	if !ok {
		return
	}
	openSSEFeed(c)

	ctx := c.Request.Context()
	notifyCh, unsubEvents := a.svc.Store.SubscribeScanEvents(id)
	defer unsubEvents()
	initialThinking, thinkingCh, unsubThinking := a.svc.SubscribeLiveThinking(id)
	defer unsubThinking()
	// 先回放已提交的历史事件，再发送实时进度快照：刷新正在续审的会话时，
	// 历史里旧运行的终态事件不得清掉进行中运行的实时进度。回放循环推高
	// after 直到取空，之后的事件推送只会看到实时产生的新事件。
	flushPending := func() bool {
		for {
			events, err := a.svc.Store.ListScanEvents(ctx, id, after, sseBatchLimit)
			if err != nil {
				log.Printf("sse: query events of %s after %d: %v", id, after, err)
				return false
			}
			if len(events) == 0 {
				return true
			}
			for _, e := range events {
				if err := writeSSE(c, e); err != nil {
					return false
				}
				after = e.Seq
			}
			c.Writer.Flush()
			if len(events) < sseBatchLimit {
				return true
			}
		}
	}
	if !flushPending() {
		return
	}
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
		case <-notifyCh:
			if !flushPending() {
				return
			}
		case <-poll.C:
			if !flushPending() {
				return
			}
		}
	}
}

// sseCursor 使用较大的进度，避免浏览器重连时重复发送已经收到的事件。
func sseCursor(c *gin.Context) (int64, bool) {
	var after int64
	if s := c.Query("cursor"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_cursor", "cursor 须为非负整数")
			return 0, false
		}
		after = n
	}
	if s := c.GetHeader("Last-Event-ID"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil || n < 0 {
			respondError(c, http.StatusBadRequest, "invalid_cursor", "Last-Event-ID 须为非负整数")
			return 0, false
		}
		after = max(after, n)
	}
	return after, true
}

func startSSE(c *gin.Context) {
	header := c.Writer.Header()
	header.Set("Content-Type", "text/event-stream; charset=utf-8")
	header.Set("Cache-Control", "no-cache")
	header.Set("Connection", "keep-alive")
	header.Set("X-Accel-Buffering", "no")
	c.Writer.Flush()
}

func openSSEFeed(c *gin.Context) {
	startSSE(c)
	// 初始注释使尚无事件的响应也有内容，避免被代理当作错误。
	_, _ = c.Writer.WriteString(": stream open\n\n")
	c.Writer.Flush()
}

func writeSSE(c *gin.Context, e store.Event) error {
	payload := e.Payload
	if e.Type == "run.round" && bytes.Contains(payload, []byte("reasoning")) {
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
