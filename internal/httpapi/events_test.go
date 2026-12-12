package httpapi

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/impself/minisca/internal/app"
	"github.com/impself/minisca/internal/store"
)

// readSSE 在真实 HTTP 服务器上打开事件流，收集到满足条件或超时，
// 返回原始文本由调用方断言（心跳类测试依赖超时路径返回已收集内容）。
func readSSE(t *testing.T, url string, header map[string]string, wantEvents int, timeout time.Duration) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d", resp.StatusCode)
	}

	var collected []string
	scanner := bufio.NewScanner(resp.Body)
	events := 0
	done := false
	for scanner.Scan() {
		line := scanner.Text()
		collected = append(collected, line)
		if done && line == "" {
			// 已集齐目标事件并读到该事件的结束空行，data 行必然在内。
			return strings.Join(collected, "\n")
		}
		if strings.HasPrefix(line, "event: import.") {
			events++
			if events >= wantEvents {
				done = true
			}
		}
		if ctx.Err() != nil {
			break
		}
	}
	return strings.Join(collected, "\n")
}

func TestScanEventsStream(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "SSE 顺序验证"})
	if err != nil {
		t.Fatal(err)
	}

	// 短轮询实例承接流请求；事件已由 ImportTask 事务写入。
	short := newRouter(svc, 30*time.Millisecond, time.Hour)
	server := httptest.NewServer(short)
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	body := readSSE(t, server.URL+"/api/scans/"+imported.Task.ID+"/events?cursor=0", nil, 2, 3*time.Second)
	for _, want := range []string{
		"id: 1",
		"event: import.started",
		"id: 2",
		"event: import.completed",
		`"file_count":1`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("事件流缺少 %q:\n%s", want, body)
		}
	}
}

func TestScanEventsOmitsRoundReasoning(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "执行记录验证"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Store.AppendRunEvent(t.Context(), imported.Task.ID, "run.round", map[string]any{
		"run_id": imported.Task.ID, "round": 1, "status": "ok",
		"note": "第 1 轮", "reasoning": "先检查入口鉴权逻辑", "reasoning_excerpt": "入口鉴权",
	}); err != nil {
		t.Fatal(err)
	}

	short := newRouter(svc, 30*time.Millisecond, time.Hour)
	server := httptest.NewServer(short)
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	body := readSSE(t, server.URL+"/api/scans/"+imported.Task.ID+"/events?cursor=2", nil, 99, 1200*time.Millisecond)
	if !strings.Contains(body, "event: run.round") || !strings.Contains(body, `"note":"第 1 轮"`) {
		t.Fatalf("应收到 run.round 事件及正常字段:\n%s", body)
	}
	if strings.Contains(body, `"reasoning"`) || strings.Contains(body, `"reasoning_excerpt"`) {
		t.Fatalf("SSE 不应发送内部推理字段:\n%s", body)
	}
}

func TestScanEventsResume(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "续传验证"})
	if err != nil {
		t.Fatal(err)
	}

	short := newRouter(svc, 30*time.Millisecond, time.Hour)
	server := httptest.NewServer(short)
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	for _, tc := range []struct{ name, cursor, header string }{
		{"header", "0", "1"},
		{"query", "1", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := readSSE(t, server.URL+"/api/scans/"+imported.Task.ID+"/events?cursor="+tc.cursor,
				map[string]string{"Last-Event-ID": tc.header}, 1, 3*time.Second)
			if !strings.Contains(body, "event: import.completed") || strings.Contains(body, "event: import.started") {
				t.Fatalf("应从较大的游标续传 import.completed:\n%s", body)
			}
		})
	}
}

func TestScanEventsStreamsCommittedGitHubExpansion(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "related.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "检查相关源码"})
	if err != nil {
		t.Fatal(err)
	}
	scanID := imported.Task.ID
	runID, err := svc.Store.StartReview(t.Context(), scanID, *imported.Task.SourceDigest, "local-check", "", "", store.RunIdempotency{})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := svc.Store.Pool().Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(t.Context())
	if err := store.RecordGitHubScopeExpansion(t.Context(), tx, scanID, runID, []string{"related.go"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(newRouter(svc, 30*time.Millisecond, time.Hour))
	t.Cleanup(server.Close)
	endpoint := server.URL + "/api/scans/" + scanID + "/events"
	body := readSSE(t, endpoint, map[string]string{"Last-Event-ID": "2"}, 99, time.Second)
	for _, want := range []string{"event: run.scope_expanded", `"run_id":"` + runID + `"`, `"paths":["related.go"]`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %q in event stream: %s", want, body)
		}
	}
	if strings.Contains(body, "event: import.") || strings.Count(body, "event: run.scope_expanded") != 1 {
		t.Fatalf("unexpected expansion event replay: %s", body)
	}
}

func TestEventStreamsRejectInvalidCursor(t *testing.T) {
	router := NewRouter(&app.Service{})
	const id = "00000000-0000-0000-0000-000000000000"
	for _, path := range []string{"/api/scans/" + id + "/events", "/api/agent/sessions/" + id + "/events"} {
		for _, tc := range []struct{ query, header, message string }{
			{"?cursor=-1", "invalid", "cursor 须为非负整数"},
			{"?cursor=0", "invalid", "Last-Event-ID 须为非负整数"},
		} {
			req := httptest.NewRequest(http.MethodGet, path+tc.query, nil)
			req.Header.Set("Last-Event-ID", tc.header)
			resp := httptest.NewRecorder()
			router.ServeHTTP(resp, req)
			if resp.Code != http.StatusBadRequest || !strings.Contains(resp.Body.String(), tc.message) {
				t.Fatalf("%s%s：状态码 %d，响应 %s", path, tc.query, resp.Code, resp.Body.String())
			}
		}
	}
}

func TestScanEventsHeartbeatAndErrors(t *testing.T) {
	_, svc := newTestRouter(t)
	archive := writeSourceZip(t, "main.go", "package main\n")
	imported, err := svc.ImportTask(t.Context(), archive, app.ScanInput{Goal: "心跳验证"})
	if err != nil {
		t.Fatal(err)
	}

	short := newRouter(svc, time.Hour, 100*time.Millisecond)
	server := httptest.NewServer(short)
	t.Cleanup(server.Close)
	t.Cleanup(server.CloseClientConnections)

	// 心跳：无新事件时约每 100ms 一条 ping，900ms 内至少 3 条。
	ctx, cancel := context.WithTimeout(t.Context(), 900*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet,
		server.URL+"/api/scans/"+imported.Task.ID+"/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	pings := 0
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if scanner.Text() == ": ping" {
			pings++
		}
	}
	if pings < 3 {
		t.Fatalf("心跳不足：收到 %d 条 ping", pings)
	}

	// 入口校验在流开始前返回普通错误响应。
	badW := httptest.NewRecorder()
	short.ServeHTTP(badW, httptest.NewRequest(http.MethodGet, "/api/scans/not-a-uuid/events", nil))
	if badW.Code != http.StatusBadRequest {
		t.Fatalf("非法编号应 400: %d", badW.Code)
	}

	// 不存在的会话：流正常打开（200 + event-stream + 首行注释），无事件。
	// 流式端点不会主动结束，必须经真实服务器 + 客户端超时验证，
	// 不能用 Recorder（会因心跳死循环）。
	missingCtx, missingCancel := context.WithTimeout(t.Context(), 400*time.Millisecond)
	defer missingCancel()
	missingReq, _ := http.NewRequestWithContext(missingCtx, http.MethodGet,
		server.URL+"/api/scans/00000000-0000-0000-0000-000000000000/events", nil)
	missingResp, err := http.DefaultClient.Do(missingReq)
	if err != nil {
		t.Fatal(err)
	}
	defer missingResp.Body.Close()
	if missingResp.StatusCode != http.StatusOK {
		t.Fatalf("不存在的会话流状态应 200: %d", missingResp.StatusCode)
	}
	if ct := missingResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type 应为 event-stream: %s", ct)
	}
	first, _ := bufio.NewReader(missingResp.Body).ReadString('\n')
	if strings.TrimSpace(first) != ": stream open" {
		t.Fatalf("流首行应为注释行: %q", first)
	}
}
