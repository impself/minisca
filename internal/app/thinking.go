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
	// ContentBytes 是本次模型调用已接收的正文累计 UTF-8 字节数（不含思考）。
	ContentBytes int `json:"content_bytes,omitempty"`
	// Tool 非空表示 Agent 正在等待该工具执行完成；ToolDone 表示该工具已
	// 返回，页面应立即清除对应提示。
	Tool     *LiveTool `json:"tool,omitempty"`
	ToolDone bool      `json:"tool_done,omitempty"`
}

// LiveTool 是实时进度里的工具调用摘要：只保留说明当前动作所需的名称与定位字段。
type LiveTool struct {
	Tool   string `json:"tool"`
	Path   string `json:"path,omitempty"`
	Start  int    `json:"start,omitempty"`
	End    int    `json:"end,omitempty"`
	Needle string `json:"needle,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Symbol string `json:"symbol,omitempty"`
}

// liveRun 是一次 Worker 执行持有的实时进度句柄。暂停一经保存就可以恢复，
// 新旧 Worker 会在同一 run_id 下交叠：旧 Worker 迟到的推送、清理都不得
// 触碰新 Worker 的进度，所以每个操作都核对缓存归属（owner 即本次执行的
// executor_id）。
type liveRun struct {
	svc           *Service
	scanID, runID string
	owner         string
}

type liveThinkingState struct {
	runID   string
	owner   string
	purpose string
	buf     strings.Builder
	// tool 在模型调用结束、Agent 执行工具期间非空；下一次模型请求开始时随状态重建清空。
	tool         *LiveTool
	contentBytes int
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
			ScanID: scanID, RunID: st.runID, Purpose: st.purpose, Reset: true,
			Delta: st.buf.String(), ContentBytes: st.contentBytes, Tool: st.tool,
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

// liveRun 返回一次 Worker 执行的实时进度句柄：owner 是本次执行的
// executor_id，用来在恢复交叠时区分新旧 Worker。
func (s *Service) liveRun(scanID, runID, owner string) liveRun {
	return liveRun{svc: s, scanID: scanID, runID: runID, owner: owner}
}

// stateLocked 返回本次执行可写的进度缓存，并同时报告它是否属于本次执行。
// 缓存属于别的执行时返回 nil：同一 run_id 下交叠的旧 Worker 不得读写
// 新 Worker 的进度。
func (h *liveThinkingHub) stateLocked(scanID, owner string) (st *liveThinkingState, mine bool) {
	st = h.active[scanID]
	if st == nil {
		return nil, false
	}
	return st, st.owner == owner
}

func (r liveRun) start(purpose string) {
	h := &r.svc.thinking
	h.mu.Lock()
	if h.active == nil {
		h.active = make(map[string]*liveThinkingState)
	}
	// 别的执行占着缓存（旧 Worker 迟到的新一轮请求）：不动它。
	if st, mine := h.stateLocked(r.scanID, r.owner); st != nil && !mine {
		h.mu.Unlock()
		return
	}
	h.active[r.scanID] = &liveThinkingState{runID: r.runID, owner: r.owner, purpose: purpose}
	h.broadcastLocked(r.scanID, LiveThinkingEvent{ScanID: r.scanID, RunID: r.runID, Purpose: purpose, Reset: true})
	h.mu.Unlock()
}

func (r liveRun) append(delta string) {
	if delta == "" {
		return
	}
	h := &r.svc.thinking
	h.mu.Lock()
	if h.active == nil {
		h.active = make(map[string]*liveThinkingState)
	}
	st, mine := h.stateLocked(r.scanID, r.owner)
	if st == nil {
		st = &liveThinkingState{runID: r.runID, owner: r.owner}
		h.active[r.scanID] = st
	} else if !mine {
		// 属于别的执行：迟到的增量不得拼进新 Worker 的进度，也不得重建
		// 一份会在本次执行结束后残留的状态。
		h.mu.Unlock()
		return
	}
	if st.buf.Len() < maxLiveThinkingBytes {
		remain := maxLiveThinkingBytes - st.buf.Len()
		if len(delta) > remain {
			st.buf.WriteString(delta[:remain])
		} else {
			st.buf.WriteString(delta)
		}
	}
	h.broadcastLocked(r.scanID, LiveThinkingEvent{
		ScanID:  r.scanID,
		RunID:   r.runID,
		Purpose: st.purpose,
		Delta:   delta,
	})
	h.mu.Unlock()
}

// appendContent 累计本次模型调用的正文字节数并广播。不返回思考模型的
// 正文本身：正文是待解析的行动 JSON 或报告，原文不属于实时展示内容。
func (r liveRun) appendContent(purpose string, bytes int) {
	h := &r.svc.thinking
	h.mu.Lock()
	st, mine := h.stateLocked(r.scanID, r.owner)
	if !mine {
		h.mu.Unlock()
		return
	}
	st.contentBytes += bytes
	h.broadcastLocked(r.scanID, LiveThinkingEvent{
		ScanID: r.scanID, RunID: r.runID, Purpose: purpose, ContentBytes: st.contentBytes,
	})
	h.mu.Unlock()
}

// finish 结束本次执行的当前模型调用进度。只清除属于自己的缓存：旧 Worker
// 退出时，新 Worker 可能已在同一 run_id 下推送，不能被它清掉。
func (r liveRun) finish() {
	h := &r.svc.thinking
	h.mu.Lock()
	if st, mine := h.stateLocked(r.scanID, r.owner); st != nil && mine {
		delete(h.active, r.scanID)
		h.broadcastLocked(r.scanID, LiveThinkingEvent{ScanID: r.scanID, RunID: r.runID, Done: true})
	}
	h.mu.Unlock()
}

// startTool 标记 Agent 正在等待某个工具执行。模型调用结束时状态已被
// finish 清除，这里重建一份只含工具的进度；随后的模型请求会以 start
// 整体替换。别的执行占着缓存时不动它。
func (r liveRun) startTool(tool LiveTool) {
	h := &r.svc.thinking
	h.mu.Lock()
	if h.active == nil {
		h.active = make(map[string]*liveThinkingState)
	}
	st, mine := h.stateLocked(r.scanID, r.owner)
	if st == nil {
		st = &liveThinkingState{runID: r.runID, owner: r.owner}
		h.active[r.scanID] = st
	} else if !mine {
		h.mu.Unlock()
		return
	}
	st.tool = &tool
	h.broadcastLocked(r.scanID, LiveThinkingEvent{ScanID: r.scanID, RunID: r.runID, Tool: &tool})
	h.mu.Unlock()
}

// finishTool 在工具执行返回后清除等待状态：暂停被拒的下一次模型请求
// 不会重建进度，残留的已完成工具状态会误导重新连接的页面。
func (r liveRun) finishTool() {
	h := &r.svc.thinking
	h.mu.Lock()
	if st, mine := h.stateLocked(r.scanID, r.owner); st != nil && mine && st.tool != nil {
		st.tool = nil
		// 带明确的完成标记：不带任何字段的事件无法让页面把提示清掉。
		h.broadcastLocked(r.scanID, LiveThinkingEvent{ScanID: r.scanID, RunID: r.runID, ToolDone: true})
	}
	h.mu.Unlock()
}

// clearLiveThinking 按运行清除实时进度，不核对执行归属。供用户取消运行
// 使用：取消针对运行本身，此时没有可对应的 Worker 身份。
func (s *Service) clearLiveThinking(scanID, runID string) {
	h := &s.thinking
	h.mu.Lock()
	if st, ok := h.active[scanID]; ok && st.runID == runID {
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
