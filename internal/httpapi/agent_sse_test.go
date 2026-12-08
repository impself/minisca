package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestAgentSessionEventsImmediateFlushAndRealtimeNotify 验证：
// 1. 建连后即便 ssePoll 为生产默认值 30s，已存在的历史消息也会立即 flush 推送；
// 2. 随后新写入数据库的消息经 PostgreSQL LISTEN/NOTIFY 毫秒级实时推送，绝不退化为 30s 轮询。
func TestAgentSessionEventsImmediateFlushAndRealtimeNotify(t *testing.T) {
	_, svc := newTestRouter(t)
	ctx := t.Context()

	session, err := svc.Store.CreateAgentSession(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	callID, err := svc.Store.StartAgentCall(ctx, session.ID, "第一条历史消息", "req-sse-1")
	if err != nil || callID == "" {
		t.Fatalf("StartAgentCall failed: callID=%q err=%v", callID, err)
	}

	// 明确配置 30s 兜底轮询，以严格验证建连立即 flush 与 NOTIFY 实时推送。
	r := newRouter(svc, 30*time.Second, time.Hour)
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, server.URL+"/api/agent/sessions/"+session.ID+"/events?cursor=0", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("unexpected SSE status %d", resp.StatusCode)
	}

	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	waitForData := func(substr string, timeout time.Duration) time.Duration {
		t.Helper()
		start := time.Now()
		deadline := time.After(timeout)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("SSE stream closed before receiving %q", substr)
				}
				if strings.Contains(line, substr) {
					return time.Since(start)
				}
			case <-deadline:
				t.Fatalf("timed out after %v waiting for SSE payload containing %q (30s poll degradation?)", timeout, substr)
			}
		}
	}

	// 1. 建连立即 flush 历史用户消息（应在毫秒级到达，远小于 30s）
	d1 := waitForData("第一条历史消息", 1500*time.Millisecond)
	t.Logf("initial flush latency: %v", d1)

	// 2. 写入助手回复：通过 PG LISTEN/NOTIFY 毫秒级推送给在线 SSE 连接
	if _, err := svc.Store.FinishAgentCall(ctx, callID, "completed", "实时推送的助手回复", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	d2 := waitForData("实时推送的助手回复", 1500*time.Millisecond)
	t.Logf("realtime NOTIFY push latency: %v", d2)
}
