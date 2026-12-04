package store

import (
	"context"
	"sync"
	"time"
)

const scanEventsChannel = "minisca_scan_events"

// eventHub 使用单条后台 PostgreSQL LISTEN 连接监听 scan_events 提交后的 NOTIFY，
// 并按 scanID 扇出给本进程内全部 SSE 连接，消除每连接 1s 轮询数据库风暴。
type eventHub struct {
	mu      sync.Mutex
	subs    map[string]map[chan struct{}]struct{}
	started bool
	closed  bool
	cancel  context.CancelFunc
	done    chan struct{}
}

func (h *eventHub) subscribe(s *Store, scanID string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return ch, func() {}
	}
	if h.subs == nil {
		h.subs = make(map[string]map[chan struct{}]struct{})
	}
	set := h.subs[scanID]
	if set == nil {
		set = make(map[chan struct{}]struct{})
		h.subs[scanID] = set
	}
	set[ch] = struct{}{}
	if !h.started && s != nil && s.pool != nil {
		h.started = true
		ctx, cancel := context.WithCancel(context.Background())
		h.cancel = cancel
		h.done = make(chan struct{})
		go h.listenLoop(ctx, s)
	}
	h.mu.Unlock()

	return ch, func() {
		h.mu.Lock()
		if set := h.subs[scanID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(h.subs, scanID)
			}
		}
		h.mu.Unlock()
	}
}

func (h *eventHub) notify(scanID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs[scanID] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *eventHub) close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	cancel := h.cancel
	done := h.done
	h.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (h *eventHub) listenLoop(ctx context.Context, s *Store) {
	defer close(h.done)
	for {
		if ctx.Err() != nil {
			return
		}
		if err := h.listenOnce(ctx, s); err != nil && ctx.Err() == nil {
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

func (h *eventHub) listenOnce(ctx context.Context, s *Store) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN "+scanEventsChannel); err != nil {
		return err
	}
	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		if n != nil && n.Payload != "" {
			h.notify(n.Payload)
		}
	}
}

// SubscribeScanEvents 订阅指定会话的已提交事件通知信号（仅通知有新事件到达，
// 具体事件行仍由调用方从 scan_events 表按游标读取）。
func (s *Store) SubscribeScanEvents(scanID string) (<-chan struct{}, func()) {
	return s.events.subscribe(s, scanID)
}
