package store

import (
	"testing"
	"time"
)

func TestEventHubFanoutAndUnsubscribe(t *testing.T) {
	var hub eventHub
	ch1, unsub1 := hub.subscribe(nil, "scan-1")
	ch2, unsub2 := hub.subscribe(nil, "scan-1")
	other, unsubOther := hub.subscribe(nil, "scan-2")
	defer unsub2()
	defer unsubOther()

	// 多次连续通知应合并为单信号且永不阻塞。
	hub.notify("scan-1")
	hub.notify("scan-1")

	for i, ch := range []<-chan struct{}{ch1, ch2} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatalf("subscriber %d did not receive notification", i+1)
		}
	}
	select {
	case <-other:
		t.Fatal("unrelated scan subscriber should not be notified")
	default:
	}

	unsub1()
	hub.notify("scan-1")
	select {
	case <-ch1:
		t.Fatal("unsubscribed channel should not receive notification")
	default:
	}
	select {
	case <-ch2:
	case <-time.After(time.Second):
		t.Fatal("active subscriber should still receive notification")
	}
	hub.close()
}
