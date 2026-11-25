package app

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestLiveThinkingHubStreamAndSnapshot(t *testing.T) {
	svc := &Service{}
	scanID := "scan-1"

	initial, ch, unsub := svc.SubscribeLiveThinking(scanID)
	defer unsub()
	if initial != nil {
		t.Fatalf("无在途调用时不应有初始快照: %+v", initial)
	}

	old := svc.liveRun(scanID, "run-1", "worker-1")
	old.start("investigate")
	ev := <-ch
	if !ev.Reset || ev.RunID != "run-1" || ev.Purpose != "investigate" {
		t.Fatalf("期望 Reset 事件: %+v", ev)
	}

	old.append("先检查入口鉴权")
	ev = <-ch
	if ev.Delta != "先检查入口鉴权" {
		t.Fatalf("期望增量文本: %+v", ev)
	}

	// 途中新订阅者（如刷新页面）应立即获得已累计快照。
	snap, ch2, unsub2 := svc.SubscribeLiveThinking(scanID)
	defer unsub2()
	if snap == nil || !snap.Reset || snap.Delta != "先检查入口鉴权" {
		t.Fatalf("期望初始快照包含已累计思考文本: %+v", snap)
	}

	old.finish()
	ev1 := <-ch
	ev2 := <-ch2
	if !ev1.Done || !ev2.Done {
		t.Fatalf("期望两订阅者均收到 Done: ev1=%+v ev2=%+v", ev1, ev2)
	}

	// 结束后再订阅不应残留旧快照。
	afterSnap, _, unsub3 := svc.SubscribeLiveThinking(scanID)
	defer unsub3()
	if afterSnap != nil {
		t.Fatalf("结束后不应残留快照: %+v", afterSnap)
	}
}

// 不返回思考的模型只产生正文字节数；模型调用结束后工具执行进度接续展示，
// 中途订阅者两种阶段都能拿到当前进度的快照。
func TestLiveThinkingContentBytesAndTool(t *testing.T) {
	svc := &Service{}
	scanID := "scan-1"

	_, ch, unsub := svc.SubscribeLiveThinking(scanID)
	defer unsub()

	run := svc.liveRun(scanID, "run-1", "worker-1")
	run.start("investigate")
	<-ch
	run.appendContent("investigate", 12)
	run.appendContent("investigate", 8)
	for _, want := range []int{12, 20} {
		ev := <-ch
		if ev.ContentBytes != want || ev.Delta != "" {
			t.Fatalf("期望只有累计正文字节数 %d: %+v", want, ev)
		}
	}

	snap, ch2, unsub2 := svc.SubscribeLiveThinking(scanID)
	defer unsub2()
	if snap == nil || !snap.Reset || snap.ContentBytes != 20 || snap.Tool != nil {
		t.Fatalf("期望快照带累计正文字节数: %+v", snap)
	}

	run.finish()
	run.startTool(LiveTool{Tool: "read", Path: "internal/app/agent.go", Start: 1, End: 120})
	for _, sub := range []<-chan LiveThinkingEvent{ch, ch2} {
		if ev := <-sub; !ev.Done {
			t.Fatalf("期望模型调用结束事件: %+v", ev)
		}
		ev := <-sub
		if ev.Tool == nil || ev.Tool.Tool != "read" || ev.Tool.Start != 1 || ev.Tool.End != 120 {
			t.Fatalf("期望工具执行进度: %+v", ev)
		}
	}
	toolSnap, _, unsub3 := svc.SubscribeLiveThinking(scanID)
	defer unsub3()
	if toolSnap == nil || toolSnap.Tool == nil || toolSnap.Delta != "" || toolSnap.ContentBytes != 0 {
		t.Fatalf("工具执行期间的快照应只含工具摘要: %+v", toolSnap)
	}
}

func TestClipRunes(t *testing.T) {
	if got := clipRunes("internal/app/agent.go", 80); got != "internal/app/agent.go" {
		t.Fatalf("未超限的文本不应改变: %q", got)
	}
	if got := clipRunes("检查越权访问风险", 4); got != "检查越权…" {
		t.Fatalf("应按字符而非字节截断: %q", got)
	}
}

// TestLiveToolClearedOnReturn 工具请求返回后清除等待状态：重新订阅的
// 页面不得再看到已执行完毕的工具状态（暂停被拒的模型请求不会重建进度）。
func TestLiveToolClearedOnReturn(t *testing.T) {
	svc := &Service{}
	scanID := "scan-1"

	run := svc.liveRun(scanID, "run-1", "worker-1")
	run.startTool(LiveTool{Tool: "read", Path: "a.go"})
	snap, _, unsub := svc.SubscribeLiveThinking(scanID)
	if snap == nil || snap.Tool == nil || snap.Tool.Tool != "read" || snap.Tool.Path != "a.go" {
		t.Fatalf("工具执行期间快照应带工具状态: %+v", snap)
	}
	unsub()

	run.finishTool()
	snap2, _, unsub2 := svc.SubscribeLiveThinking(scanID)
	defer unsub2()
	if snap2 == nil || snap2.Tool != nil {
		t.Fatalf("工具返回后快照不应再带工具状态: %+v", snap2)
	}
}

// TestLiveToolDoneEventCarriesMarker 已连接的页面靠事件更新提示：工具返回
// 事件必须带明确的完成标记。不带任何字段的事件无法让页面清除提示，
// 「正在执行工具」会一直挂到下一次模型请求。
func TestLiveToolDoneEventCarriesMarker(t *testing.T) {
	svc := &Service{}
	scanID := "scan-1"

	_, ch, unsub := svc.SubscribeLiveThinking(scanID)
	defer unsub()
	run := svc.liveRun(scanID, "run-1", "worker-1")
	run.startTool(LiveTool{Tool: "read", Path: "a.go"})
	started := <-ch
	if started.Tool == nil || started.ToolDone {
		t.Fatalf("期望工具开始事件: %+v", started)
	}

	run.finishTool()
	done := <-ch
	if !done.ToolDone || done.Tool != nil || done.Reset || done.Done || done.Delta != "" {
		t.Fatalf("工具返回事件应带 tool_done 标记且不带其他状态: %+v", done)
	}
	// 线上传输的是 JSON：标记字段名必须与前端解析的 tool_done 一致。
	raw, err := json.Marshal(done)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"tool_done":true`) {
		t.Fatalf("序列化后应包含 tool_done 标记: %s", raw)
	}

	// 没有在途工具时不发完成事件。
	run.finishTool()
	select {
	case ev := <-ch:
		t.Fatalf("没有在途工具时不应再发事件: %+v", ev)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestStaleWorkerCannotTouchResumedProgress 固定「暂停已保存 → 新 Worker
// 已开始推送 → 旧 Worker 才收尾」的顺序。恢复沿用同一个 run_id，所以
// 归属不能靠 run_id 判断：旧 Worker 迟到的任何操作都不得改动新 Worker
// 的进度，包括退出兜底清理、工具返回、模型流回调与新一轮请求。
func TestStaleWorkerCannotTouchResumedProgress(t *testing.T) {
	const scanID, runID = "scan-1", "run-1"

	// newProgress 模拟新 Worker 的一次模型调用：开始并推送一段思考。
	newProgress := func(svc *Service) liveRun {
		fresh := svc.liveRun(scanID, runID, "worker-new")
		fresh.start("investigate")
		fresh.append("新 Worker 正在分析入口")
		return fresh
	}
	// assertIntact 核对缓存仍属于新 Worker 且内容未被改动。
	assertIntact := func(t *testing.T, svc *Service) {
		t.Helper()
		snap, _, unsub := svc.SubscribeLiveThinking(scanID)
		defer unsub()
		if snap == nil || snap.Delta != "新 Worker 正在分析入口" {
			t.Fatalf("新 Worker 的进度被旧 Worker 改动: %+v", snap)
		}
	}

	t.Run("退出兜底清理", func(t *testing.T) {
		svc := &Service{}
		stale := svc.liveRun(scanID, runID, "worker-old")
		_ = stale
		newProgress(svc)

		// 旧 Worker 退出时的兜底：缓存不属于它，不得清除，也不得广播 done。
		_, ch, unsub := svc.SubscribeLiveThinking(scanID)
		defer unsub()
		stale.finish()
		select {
		case ev := <-ch:
			t.Fatalf("旧 Worker 退出不得向页面广播结束事件: %+v", ev)
		case <-time.After(30 * time.Millisecond):
		}
		assertIntact(t, svc)
	})

	t.Run("迟到的模型流回调", func(t *testing.T) {
		svc := &Service{}
		stale := svc.liveRun(scanID, runID, "worker-old")
		newProgress(svc)

		stale.append("旧 Worker 的残留思考")
		stale.appendContent("investigate", 99)
		assertIntact(t, svc)
	})

	t.Run("旧 Worker 的新一轮模型请求", func(t *testing.T) {
		svc := &Service{}
		stale := svc.liveRun(scanID, runID, "worker-old")
		newProgress(svc)

		// start 会整体重建进度：不属于它的缓存必须保持原样。
		stale.start("verify")
		assertIntact(t, svc)
	})

	t.Run("旧 Worker 的工具进度", func(t *testing.T) {
		svc := &Service{}
		fresh := svc.liveRun(scanID, runID, "worker-new")
		fresh.startTool(LiveTool{Tool: "read", Path: "new.go"})
		stale := svc.liveRun(scanID, runID, "worker-old")

		// 旧 Worker 的工具返回不得清掉新 Worker 正在执行的工具提示。
		_, ch, unsub := svc.SubscribeLiveThinking(scanID)
		defer unsub()
		stale.finishTool()
		select {
		case ev := <-ch:
			t.Fatalf("旧 Worker 的工具返回不得清除新 Worker 的提示: %+v", ev)
		case <-time.After(30 * time.Millisecond):
		}
		snap, _, unsub2 := svc.SubscribeLiveThinking(scanID)
		defer unsub2()
		if snap == nil || snap.Tool == nil || snap.Tool.Path != "new.go" {
			t.Fatalf("新 Worker 的工具提示被改动: %+v", snap)
		}

		// 旧 Worker 开始新工具同样不得替换。
		stale.startTool(LiveTool{Tool: "read", Path: "old.go"})
		snap, _, unsub3 := svc.SubscribeLiveThinking(scanID)
		defer unsub3()
		if snap == nil || snap.Tool == nil || snap.Tool.Path != "new.go" {
			t.Fatalf("旧 Worker 的新工具替换了新 Worker 的进度: %+v", snap)
		}
	})

	t.Run("新 Worker 自己收尾仍然生效", func(t *testing.T) {
		svc := &Service{}
		fresh := newProgress(svc)

		_, ch, unsub := svc.SubscribeLiveThinking(scanID)
		defer unsub()
		fresh.finish()
		select {
		case ev := <-ch:
			if !ev.Done {
				t.Fatalf("期望新 Worker 自己的结束事件: %+v", ev)
			}
		case <-time.After(time.Second):
			t.Fatal("新 Worker 结束自己的模型调用后应广播 done")
		}
		if snap, _, unsub := svc.SubscribeLiveThinking(scanID); snap != nil {
			unsub()
			t.Fatalf("新 Worker 结束后不应残留快照: %+v", snap)
		}
	})
}

// TestCancelRunClearsProgressWithoutOwner 用户取消运行针对运行本身，没有
// 可对应的 Worker 身份：按运行清除，不核对归属。
func TestCancelRunClearsProgressWithoutOwner(t *testing.T) {
	svc := &Service{}
	newProgress := svc.liveRun("scan-1", "run-1", "worker-new")
	newProgress.start("investigate")

	_, ch, unsub := svc.SubscribeLiveThinking("scan-1")
	defer unsub()
	svc.clearLiveThinking("scan-1", "run-1")
	select {
	case ev := <-ch:
		if !ev.Done {
			t.Fatalf("期望取消后的结束事件: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("取消运行应广播 done")
	}
	if snap, _, unsub := svc.SubscribeLiveThinking("scan-1"); snap != nil {
		unsub()
		t.Fatalf("取消后不应残留快照: %+v", snap)
	}
}
