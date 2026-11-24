package app

import (
	"strings"
	"sync"
)

const maxLiveThinkingBytes = 64 * 1024

// LiveThinkingEvent 是模型推理过程中的瞬时思考增量，仅用于前端实时展示，不落库。
type LiveThinkingEvent struct {
	ScanID  string `json:"scan_id"`
	RunID   string `json:"run_id"`
	Purpose string `json:"purpose,omitempty"`
	Reset   bool   `json:"reset,omitempty"`
	Done    bool   `json:"done,omitempty"`
	Delta   string `json:"delta,omitempty"`
}

type liveThinkingState struct {
	runID   string
	purpose string
	buf     strings.Builder
}

type liveThinkingHub struct {
	mu     sync.Mutex
	active map[string]*liveThinkingState
	subs   map[string]map[chan LiveThinkingEvent]struct{}
}

// SubscribeLiveThinking 订阅指定会话的实时思考流。若当前已有进行中的模型调用，
// 同步返回已累计的思考快照，便于页面刷新后立即衔接。
func (s *Service) SubscribeLiveThinking(scanID string) (*LiveThinkingEvent, <-chan LiveThinkingEvent, func()) {
	ch := make(chan LiveThinkingEvent, 64)
	h := &s.thinking
	h.mu.Lock()
	if h.subs == nil {
		h.subs = make(map[string]map[chan LiveThinkingEvent]struct{})
	}
	if h.subs[scanID] == nil {
		h.subs[scanID] = make(map[chan LiveThinkingEvent]struct{})
	}
	h.subs[scanID][ch] = struct{}{}

	var initial *LiveThinkingEvent
	if st, ok := h.active[scanID]; ok {
		initial = &LiveThinkingEvent{
			ScanID:  scanID,
			RunID:   st.runID,
			Purpose: st.purpose,
			Reset:   true,
			Delta:   st.buf.String(),
		}
	}
	h.mu.Unlock()

	unsub := func() {
		h.mu.Lock()
		if set := h.subs[scanID]; set != nil {
			delete(set, ch)
			if len(set) == 0 {
				delete(h.subs, scanID)
			}
		}
		h.mu.Unlock()
	}
	return initial, ch, unsub
}

func (s *Service) startLiveThinking(scanID, runID, purpose string) {
	h := &s.thinking
	h.mu.Lock()
	if h.active == nil {
		h.active = make(map[string]*liveThinkingState)
	}
	h.active[scanID] = &liveThinkingState{runID: runID, purpose: purpose}
	ev := LiveThinkingEvent{ScanID: scanID, RunID: runID, Purpose: purpose, Reset: true}
	h.broadcastLocked(scanID, ev)
	h.mu.Unlock()
}

func (s *Service) appendLiveThinking(scanID, runID, purpose, delta string) {
	if delta == "" {
		return
	}
	h := &s.thinking
	h.mu.Lock()
	if h.active == nil {
		h.active = make(map[string]*liveThinkingState)
	}
	st, ok := h.active[scanID]
	if !ok {
		st = &liveThinkingState{runID: runID, purpose: purpose}
		h.active[scanID] = st
	}
	if st.buf.Len() < maxLiveThinkingBytes {
		remain := maxLiveThinkingBytes - st.buf.Len()
		if len(delta) > remain {
			st.buf.WriteString(delta[:remain])
		} else {
			st.buf.WriteString(delta)
		}
	}
	h.broadcastLocked(scanID, LiveThinkingEvent{
		ScanID:  scanID,
		RunID:   runID,
		Purpose: purpose,
		Delta:   delta,
	})
	h.mu.Unlock()
}

func (s *Service) finishLiveThinking(scanID, runID string) {
	h := &s.thinking
	h.mu.Lock()
	if h.active != nil {
		delete(h.active, scanID)
	}
	h.broadcastLocked(scanID, LiveThinkingEvent{ScanID: scanID, RunID: runID, Done: true})
	h.mu.Unlock()
}

func (h *liveThinkingHub) broadcastLocked(scanID string, ev LiveThinkingEvent) {
	for ch := range h.subs[scanID] {
		select {
		case ch <- ev:
		default:
			// 慢消费端丢弃瞬时片段，不阻塞模型流式接收。
		}
	}
}
