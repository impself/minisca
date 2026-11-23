package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSampleConflictReturnsScanID 样例固定键绑定不同内容（换重点或换
// 预算）时返回 409 与已有会话编号：前端据此打开会话保留草稿，而不是
// 清空重点重试后再吃一个 409；同内容重试仍幂等复用。
func TestSampleConflictReturnsScanID(t *testing.T) {
	r, _ := newTestRouter(t)
	// 样例目录相对仓库根解析。
	t.Chdir("../..")

	post := func(payload string) (int, map[string]any) {
		req := httptest.NewRequest(http.MethodPost, "/api/scans/sample", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("解析响应失败：%v（%s）", err, w.Body.String())
		}
		return w.Code, body
	}

	code, created := post(`{"sample":"dropnote","goal":"","max_calls":3,"max_tokens":500}`)
	if code != http.StatusAccepted {
		t.Fatalf("首次样例导入应返回 202：%d（%v）", code, created)
	}
	scanID, _ := created["scan_id"].(string)
	if scanID == "" {
		t.Fatalf("创建响应缺少 scan_id：%v", created)
	}

	code, again := post(`{"sample":"dropnote","goal":"","max_calls":3,"max_tokens":500}`)
	if code != http.StatusAccepted || again["scan_id"] != scanID {
		t.Fatalf("同内容重试应幂等复用原任务：%d %v", code, again)
	}

	code, conflict := post(`{"sample":"dropnote","goal":"","max_calls":1,"max_tokens":100}`)
	if code != http.StatusConflict {
		t.Fatalf("换预算应返回 409：%d（%v）", code, conflict)
	}
	if conflict["scan_id"] != scanID {
		t.Fatalf("409 应携带已有会话编号：want=%s got=%v", scanID, conflict["scan_id"])
	}
	if errObj, ok := conflict["error"].(map[string]any); !ok || errObj["code"] != "idempotency_conflict" {
		t.Fatalf("409 应保留错误结构：%v", conflict["error"])
	}
}
