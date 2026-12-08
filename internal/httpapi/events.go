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
	id, ok := scanIDParam(c)
	if !ok {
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

	a.streamSSE(c, sseFeed{
		after:  after,
		notify: notifyCh,
		flush: func(after int64) (int64, bool) {
			for {
				events, err := a.svc.Store.ListScanEvents(ctx, id, after, sseBatchLimit)
				if err != nil {
					log.Printf("sse: query events of %s after %d: %v", id, after, err)
					return after, false
				}
				if len(events) == 0 {
					return after, true
				}
				for _, e := range events {
					if err := writeSSE(c, e); err != nil {
						return after, false
					}
					after = e.Seq
				}
				c.Writer.Flush()
				if len(events) < sseBatchLimit {
					return after, true
				}
			}
		},
		// 回放历史事件后再补发实时进度快照：刷新正在续审的会话时，历史里旧运行
		// 的终态事件不得清掉进行中运行的实时进度。
		onOpen: func(after int64) (int64, bool) {
			if initialThinking == nil {
				return after, true
			}
			if err := writeLiveThinkingSSE(c, *initialThinking); err != nil {
				return after, false
			}
			c.Writer.Flush()
			return after, true
		},
		thinking:   thinkingCh,
		onThinking: func(ev app.LiveThinkingEvent) error { return writeLiveThinkingSSE(c, ev) },
	})
}

// sseFeed 描述一次 SSE 连接：起始游标、持久事件回放与唤醒通道，以及可选的开场
// 补发与实时思考源。flush 与 onOpen 返回新游标；ok 为 false 表示连接应结束。
type sseFeed struct {
	after      int64
	notify     <-chan struct{}
	flush      func(after int64) (int64, bool)
	onOpen     func(after int64) (int64, bool)
	thinking   <-chan app.LiveThinkingEvent
	onThinking func(app.LiveThinkingEvent) error
}

// streamSSE 运行一次 SSE 连接的主循环：首次回放、可选开场补发、心跳、NOTIFY
// 唤醒与兜底轮询。客户端断开、写出失败或回放失败时返回。
func (a api) streamSSE(c *gin.Context, f sseFeed) {
	after := f.after
	var ok bool
	if after, ok = f.flush(after); !ok {
		return
	}
	if f.onOpen != nil {
		if after, ok = f.onOpen(after); !ok {
			return
		}
	}

	ctx := c.Request.Context()
	poll := time.NewTicker(a.ssePoll)
	defer poll.Stop()
	heartbeat := time.NewTicker(a.sseHeartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		// thinking 为 nil 时此分支永不就绪，没有实时进度的流不受影响。
		case ev := <-f.thinking:
			if f.onThinking(ev) != nil {
				return
			}
			c.Writer.Flush()
		case <-heartbeat.C:
			if _, err := c.Writer.WriteString(": ping\n\n"); err != nil {
				return
			}
			c.Writer.Flush()
		case <-f.notify:
			if after, ok = f.flush(after); !ok {
				return
			}
		case <-poll.C:
			if after, ok = f.flush(after); !ok {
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

// writeSSEFrame 写一条 SSE 帧；id 为空时不写 id 行，瞬时事件因此不占用 Last-Event-ID 游标。
func writeSSEFrame(c *gin.Context, id, event string, data []byte) error {
	if id != "" {
		if _, err := c.Writer.WriteString("id: " + id + "\n"); err != nil {
			return err
		}
	}
	if _, err := c.Writer.WriteString("event: " + event + "\n"); err != nil {
		return err
	}
	_, err := c.Writer.WriteString("data: " + string(data) + "\n\n")
	return err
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
	return writeSSEFrame(c, strconv.FormatInt(e.Seq, 10), e.Type, data)
}

// writeLiveThinkingSSE 推送瞬时模型思考增量：不写 id 行，不影响已提交事件的 Last-Event-ID 游标。
func writeLiveThinkingSSE(c *gin.Context, ev app.LiveThinkingEvent) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return writeSSEFrame(c, "", "run.thinking", data)
}
