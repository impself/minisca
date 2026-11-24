package app

import "testing"

func TestLiveThinkingHubStreamAndSnapshot(t *testing.T) {
	svc := &Service{}
	scanID := "scan-1"

	initial, ch, unsub := svc.SubscribeLiveThinking(scanID)
	defer unsub()
	if initial != nil {
		t.Fatalf("无在途调用时不应有初始快照: %+v", initial)
	}

	svc.startLiveThinking(scanID, "run-1", "investigate")
	ev := <-ch
	if !ev.Reset || ev.RunID != "run-1" || ev.Purpose != "investigate" {
		t.Fatalf("期望 Reset 事件: %+v", ev)
	}

	svc.appendLiveThinking(scanID, "run-1", "investigate", "先检查入口鉴权")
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

	svc.finishLiveThinking(scanID, "run-1")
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
