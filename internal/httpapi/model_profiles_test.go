package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelProfileAPIKeyActivateAndTestConnection(t *testing.T) {
	r, _ := newTestRouter(t)

	// 1. 构造本地模拟 OpenAI 兼容服务端，校验收到的是配置中的真实 API Key。
	var gotAuth string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotAuth = req.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`))
	}))
	t.Cleanup(mockLLM.Close)

	// 2. 新建配置 A（含 API Key 并设为生效），核对响应脱敏且不回传明文。
	createReq := func(payload map[string]any) (int, string, map[string]any) {
		raw, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/model-profiles", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, w.Body.String(), out
	}

	code, bodyA, profA := createReq(map[string]any{
		"name":            "主力模型 A",
		"provider":        "openai",
		"base_url":        mockLLM.URL + "/v1",
		"model":           "gpt-test-a",
		"api_key":         "sk-secret-alpha-9876",
		"timeout_seconds": 30,
		"enabled":         true,
		"is_active":       true,
	})
	if code != http.StatusCreated {
		t.Fatalf("创建配置 A 失败: %d %s", code, bodyA)
	}
	if strings.Contains(bodyA, "sk-secret-alpha-9876") {
		t.Fatalf("响应不应包含明文 API Key: %s", bodyA)
	}
	if profA["has_api_key"] != true || profA["is_active"] != true {
		t.Fatalf("配置 A 状态不符: %+v", profA)
	}
	idA := profA["id"].(string)

	// 3. 新建配置 B（不生效），再通过 activate 切换生效到 B。
	code, bodyB, profB := createReq(map[string]any{
		"name":            "备用模型 B",
		"provider":        "openai",
		"base_url":        mockLLM.URL + "/v1",
		"model":           "gpt-test-b",
		"api_key":         "sk-secret-beta-4321",
		"timeout_seconds": 30,
		"enabled":         true,
		"is_active":       false,
	})
	if code != http.StatusCreated {
		t.Fatalf("创建配置 B 失败: %d %s", code, bodyB)
	}
	idB := profB["id"].(string)

	actW := httptest.NewRecorder()
	r.ServeHTTP(actW, httptest.NewRequest(http.MethodPost, "/api/model-profiles/"+idB+"/activate", nil))
	if actW.Code != http.StatusOK {
		t.Fatalf("激活配置 B 失败: %d %s", actW.Code, actW.Body.String())
	}

	// 4. 列表核对：只有 B 生效，A 已自动取消生效。
	listW := httptest.NewRecorder()
	r.ServeHTTP(listW, httptest.NewRequest(http.MethodGet, "/api/model-profiles", nil))
	var listed struct {
		Profiles []struct {
			ID        string `json:"id"`
			IsActive  bool   `json:"is_active"`
			HasAPIKey bool   `json:"has_api_key"`
		} `json:"profiles"`
	}
	if err := json.Unmarshal(listW.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	if len(listed.Profiles) != 2 {
		t.Fatalf("期望 2 条配置，实际 %d", len(listed.Profiles))
	}
	for _, p := range listed.Profiles {
		if p.ID == idB && !p.IsActive {
			t.Fatalf("配置 B 应为生效状态")
		}
		if p.ID == idA && p.IsActive {
			t.Fatalf("配置 A 应已取消生效")
		}
	}

	// 5. 更新配置 B 名称但不传 api_key，原密钥应保留。
	updRaw, _ := json.Marshal(map[string]any{
		"name":            "备用模型 B-改名",
		"provider":        "openai",
		"base_url":        mockLLM.URL + "/v1",
		"model":           "gpt-test-b",
		"timeout_seconds": 30,
	})
	updW := httptest.NewRecorder()
	updReq := httptest.NewRequest(http.MethodPut, "/api/model-profiles/"+idB, bytes.NewReader(updRaw))
	updReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(updW, updReq)
	if updW.Code != http.StatusOK {
		t.Fatalf("更新配置 B 失败: %d %s", updW.Code, updW.Body.String())
	}

	// 6. 测试连接（按已保存的 profile_id），应使用保留的 sk-secret-beta-4321 并返回 ok=true。
	testRaw, _ := json.Marshal(map[string]any{"profile_id": idB})
	testW := httptest.NewRecorder()
	testReq := httptest.NewRequest(http.MethodPost, "/api/model-profiles/test", bytes.NewReader(testRaw))
	testReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(testW, testReq)
	if testW.Code != http.StatusOK {
		t.Fatalf("测试连接失败: %d %s", testW.Code, testW.Body.String())
	}
	var testRes struct {
		OK           bool   `json:"ok"`
		ReplyPreview string `json:"reply_preview"`
		Error        string `json:"error"`
	}
	if err := json.Unmarshal(testW.Body.Bytes(), &testRes); err != nil {
		t.Fatal(err)
	}
	if !testRes.OK || testRes.ReplyPreview != "OK" {
		t.Fatalf("测试连接结果异常: %+v", testRes)
	}
	if gotAuth != "Bearer sk-secret-beta-4321" {
		t.Fatalf("实际发送的 Authorization 不符: %q", gotAuth)
	}
}
