package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// TestReviewExportIntegration 验证 CLI 复导出用的完整运行记录：run 行
// 与本运行归属的模型调用账本组装在同一 JSON 中（同任务其他运行的调用
// 不混入），调用按 created_at 排序，空账本导出空数组而非 null。
func TestReviewExportIntegration(t *testing.T) {
	pool := newSchemaPool(t)
	migrateForTest(t, pool)
	st := &Store{pool: pool}
	ctx := context.Background()

	task, err := st.CreateTask(ctx, TaskInput{Goal: "导出测试"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := st.MarkTaskReady(ctx, task.ID, "data/tasks/x/source", "digest-x", 3); err != nil {
		t.Fatalf("MarkTaskReady: %v", err)
	}
	runID, err := st.StartReview(ctx, task.ID, "digest-x", "export-test-model", "关注注入", "")
	if err != nil {
		t.Fatalf("StartReview: %v", err)
	}
	// 直接插入三条账本记录（幂等去重属 modelgate 层行为）；显式指定
	// 递增 created_at 验证排序语义。直接 SQL 插入绕过 Authorize 的
	// status='authorized' 初始态，这里只关心导出组装。
	now := time.Now().UTC()
	inserts := []struct {
		req  string
		at   time.Time
		toks *int
	}{
		{"req-2", now, nil},
		{"req-1", now.Add(-2 * time.Second), ptrInt(11)},
		{"req-3", now.Add(time.Second), ptrInt(22)},
	}
	for _, item := range inserts {
		if _, err := pool.Exec(ctx,
			`INSERT INTO model_calls (scan_id, run_id, request_id, purpose, status, prompt_tokens, created_at)
			 VALUES ($1::uuid, $2::uuid, $3, 'investigate', 'denied', $4, $5)`,
			task.ID, runID, item.req, item.toks, item.at); err != nil {
			t.Fatalf("insert model call: %v", err)
		}
	}
	out, err := st.ReviewExportJSON(ctx, runID)
	if err != nil {
		t.Fatalf("ReviewExportJSON: %v", err)
	}
	var doc struct {
		Run struct {
			ID     string `json:"id"`
			Model  string `json:"model"`
			TaskID string `json:"task_id"`
			Focus  string `json:"focus"`
		} `json:"run"`
		ModelCalls []struct {
			RequestID    string `json:"request_id"`
			Status       string `json:"status"`
			PromptTokens *int   `json:"prompt_tokens"`
		} `json:"model_calls"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("unmarshal export: %v\n%s", err, out)
	}
	if doc.Run.ID != runID || doc.Run.Model != "export-test-model" || doc.Run.TaskID != task.ID {
		t.Fatalf("run 字段不符: %+v", doc.Run)
	}
	if doc.Run.Focus != "关注注入" {
		t.Fatalf("运行重点应随导出保存: %q", doc.Run.Focus)
	}
	if len(doc.ModelCalls) != 3 {
		t.Fatalf("model_calls 应为 3 条: %d\n%s", len(doc.ModelCalls), out)
	}
	for i, want := range []string{"req-1", "req-2", "req-3"} {
		got := doc.ModelCalls[i]
		if got.RequestID != want || got.Status != "denied" {
			t.Fatalf("第 %d 条不符: want req-%s denied, got %+v", i+1, want, got)
		}
	}
	if doc.ModelCalls[1].PromptTokens != nil {
		t.Fatalf("NULL tokens 应保持 null: %+v", doc.ModelCalls[1])
	}

	t.Run("empty ledger exports empty array", func(t *testing.T) {
		task2, err := st.CreateTask(ctx, TaskInput{Goal: "空账本导出"})
		if err != nil {
			t.Fatalf("CreateTask: %v", err)
		}
		if err := st.MarkTaskReady(ctx, task2.ID, "data/tasks/y/source", "digest-y", 1); err != nil {
			t.Fatalf("MarkTaskReady: %v", err)
		}
		run2, err := st.StartReview(ctx, task2.ID, "digest-y", "m", "", "")
		if err != nil {
			t.Fatalf("StartReview: %v", err)
		}
		out2, err := st.ReviewExportJSON(ctx, run2)
		if err != nil {
			t.Fatalf("ReviewExportJSON: %v", err)
		}
		var doc2 struct {
			ModelCalls []json.RawMessage `json:"model_calls"`
		}
		if err := json.Unmarshal([]byte(out2), &doc2); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		// null 解出 nil、[] 解出非 nil 空切片：空账本必须是后者。
		if doc2.ModelCalls == nil || len(doc2.ModelCalls) != 0 {
			t.Fatalf("空账本应导出 [] 而非 null: %s", out2)
		}
	})

	t.Run("second run excludes first run calls", func(t *testing.T) {
		// 同任务再次运行：导出只含归属本运行的调用，前次运行的调用
		// 不混入（重复导出的调用数保持稳定）。前次运行先到终态，
		// running 上的部分唯一索引不允许两条并存。
		if _, err := pool.Exec(ctx,
			`UPDATE review_runs SET status='completed', finished_at=now() WHERE id=$1::uuid`, runID); err != nil {
			t.Fatalf("finish first run: %v", err)
		}
		run3, err := st.StartReview(ctx, task.ID, "digest-x", "m", "", "")
		if err != nil {
			t.Fatalf("StartReview: %v", err)
		}
		out3, err := st.ReviewExportJSON(ctx, run3)
		if err != nil {
			t.Fatalf("ReviewExportJSON: %v", err)
		}
		var doc3 struct {
			ModelCalls []json.RawMessage `json:"model_calls"`
		}
		if err := json.Unmarshal([]byte(out3), &doc3); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if doc3.ModelCalls == nil || len(doc3.ModelCalls) != 0 {
			t.Fatalf("第二次运行不应包含前次运行的调用: %s", out3)
		}
	})

	t.Run("missing run returns sentinel", func(t *testing.T) {
		if _, err := st.ReviewExportJSON(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrTaskNotFound) {
			t.Fatalf("不存在的运行应返回 ErrTaskNotFound: %v", err)
		}
	})
}

func ptrInt(v int) *int { return &v }
