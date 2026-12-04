package httpapi

import (
	"encoding/json/v2"
	"testing"
	"time"

	"github.com/impself/minisca/internal/store"
)

func TestStageTimingsOf(t *testing.T) {
	if got := stageTimingsOf(nil); got != nil {
		t.Fatalf("empty input should return nil, got %+v", got)
	}

	base := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	ts := func(d time.Duration) *time.Time {
		v := base.Add(d)
		return &v
	}

	items := []store.WorkItem{
		{
			Kind: "finalize", CallCount: 0, TotalTokens: 0,
			// 缺起止时间：应省略 duration_ms，不伪造 0。
		},
		{
			Kind: "investigate", CallCount: 2, TotalTokens: 1200,
			StartedAt: ts(10 * time.Second), FinishedAt: ts(25 * time.Second),
		},
		{
			Kind: "investigate", CallCount: 3, TotalTokens: 1800,
			StartedAt: ts(12 * time.Second), FinishedAt: ts(30 * time.Second),
		},
		{
			Kind: "investigate", CallCount: 1, TotalTokens: 500,
			StartedAt: ts(15 * time.Second), // 未完成：不计入 known_count，但计入 item_count 和调用量。
		},
		{
			Kind: "plan", CallCount: 1, TotalTokens: 400,
			StartedAt: ts(0), FinishedAt: ts(4 * time.Second),
		},
	}

	got := stageTimingsOf(items)
	if len(got) != 3 {
		t.Fatalf("want 3 stages, got %d: %+v", len(got), got)
	}

	// 固定阶段顺序：plan -> investigate -> finalize（verify 无工作项被省略）。
	if got[0].Stage != "plan" || got[0].ItemCount != 1 || got[0].KnownCount != 1 ||
		got[0].DurationMS == nil || *got[0].DurationMS != 4000 ||
		got[0].CallCount != 1 || got[0].TotalTokens != 400 {
		t.Fatalf("unexpected plan timing: %+v", got[0])
	}

	// 并行 investigate 取墙钟跨度 30s - 10s = 20000ms，而非 15s + 18s。
	if got[1].Stage != "investigate" || got[1].ItemCount != 3 || got[1].KnownCount != 2 ||
		got[1].DurationMS == nil || *got[1].DurationMS != 20000 ||
		got[1].CallCount != 6 || got[1].TotalTokens != 3500 {
		t.Fatalf("unexpected investigate timing: %+v", got[1])
	}

	// finalize 缺少起止时间：duration_ms 为 nil，序列化后不包含该键。
	if got[2].Stage != "finalize" || got[2].ItemCount != 1 || got[2].KnownCount != 0 || got[2].DurationMS != nil {
		t.Fatalf("unexpected finalize timing: %+v", got[2])
	}
	raw, err := json.Marshal(got[2])
	if err != nil {
		t.Fatalf("marshal finalize timing: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal finalize timing: %v", err)
	}
	if _, exists := decoded["duration_ms"]; exists {
		t.Fatalf("missing timestamps must omit duration_ms, got %s", string(raw))
	}
}
