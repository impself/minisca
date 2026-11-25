package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

// TestModelConnectionRefusesSavedKeyForNewAddress 固定「测试连接沿用已保存
// 密钥但更换地址」的入口行为：地址变化且未提供新密钥时，必须在发送前
// 拒绝——已保存的密钥不得到达新地址；提供新密钥或地址不变时正常发送。
func TestModelConnectionRefusesSavedKeyForNewAddress(t *testing.T) {
	r, _ := newTestRouter(t)

	// savedLLM 是配置保存时的地址；newLLM 模拟更换后的第三方地址。
	// 每个探针记录命中数与最近一次收到的 Authorization，用来证明哪个
	// 密钥被送达了哪里。
	type probeLog struct {
		mu    sync.Mutex
		hits  int
		auths []string
	}
	spy := func(log *probeLog) http.HandlerFunc {
		return func(w http.ResponseWriter, req *http.Request) {
			log.mu.Lock()
			log.hits++
			log.auths = append(log.auths, req.Header.Get("Authorization"))
			log.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}],"usage":{"prompt_tokens":4,"completion_tokens":1}}`))
		}
	}
	snapshot := func(log *probeLog) (int, []string) {
		log.mu.Lock()
		defer log.mu.Unlock()
		return log.hits, append([]string(nil), log.auths...)
	}
	var newLog, savedLog probeLog
	newLLM := httptest.NewServer(spy(&newLog))
	t.Cleanup(newLLM.Close)
	savedLLM := httptest.NewServer(spy(&savedLog))
	t.Cleanup(savedLLM.Close)

	create := func(baseURL string) string {
		raw, _ := json.Marshal(map[string]any{
			"name": "密钥绑定测试", "provider": "openai", "base_url": baseURL, "model": "gpt-test",
			"api_key": "sk-saved-secret-0001", "timeout_seconds": 10, "enabled": true,
		})
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/model-profiles", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		if w.Code != http.StatusCreated {
			t.Fatalf("创建配置失败: %d %s", w.Code, w.Body.String())
		}
		return out["id"].(string)
	}
	test := func(payload map[string]any) (bool, string) {
		raw, _ := json.Marshal(payload)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/model-profiles/test", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		var res struct {
			OK    bool   `json:"ok"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.OK, res.Error
	}

	profileID := create(savedLLM.URL + "/v1")

	// 1. 换地址、不提供新密钥：拒绝，且请求没有发往任何地址。
	newHitsBefore, _ := snapshot(&newLog)
	savedHitsBefore, _ := snapshot(&savedLog)
	ok, errMsg := test(map[string]any{"profile_id": profileID, "base_url": newLLM.URL + "/v1"})
	if ok {
		t.Fatalf("换地址沿用已保存密钥不应测试成功")
	}
	if !strings.Contains(errMsg, "服务地址已变化") {
		t.Fatalf("应明确提示地址变化需重填密钥: %q", errMsg)
	}
	if newHits, _ := snapshot(&newLog); newHits != newHitsBefore {
		t.Fatalf("拒绝的探测不得发往新地址：命中数 %d → %d", newHitsBefore, newHits)
	}
	if savedHits, _ := snapshot(&savedLog); savedHits != savedHitsBefore {
		t.Fatalf("拒绝的探测不得发往原地址：命中数 %d → %d", savedHitsBefore, savedHits)
	}

	// 2. 换地址并提供新密钥：明确意图，正常发往新地址且使用新密钥。
	if ok, errMsg := test(map[string]any{
		"profile_id": profileID, "base_url": newLLM.URL + "/v1", "api_key": "sk-new-secret-9999",
	}); !ok {
		t.Fatalf("提供新密钥后应可测试新地址: %s", errMsg)
	}
	if hits, auths := snapshot(&newLog); hits != 1 || auths[0] != "Bearer sk-new-secret-9999" {
		t.Fatalf("应使用新密钥发往新地址：hits=%d auths=%q", hits, auths)
	}

	// 3. 地址不变（仅改模型名）：沿用已保存密钥，正常发往原地址。
	if ok, errMsg := test(map[string]any{"profile_id": profileID, "model": "gpt-other"}); !ok {
		t.Fatalf("地址不变时应可沿用已保存密钥: %s", errMsg)
	}
	if hits, auths := snapshot(&savedLog); hits != 1 || auths[0] != "Bearer sk-saved-secret-0001" {
		t.Fatalf("地址不变时应沿用已保存密钥发往原地址：hits=%d auths=%q", hits, auths)
	}
	// 已保存的密钥自始至终没有出现在新地址。
	_, newAuths := snapshot(&newLog)
	for _, auth := range newAuths {
		if strings.Contains(auth, "sk-saved-secret-0001") {
			t.Fatalf("已保存的密钥不得发往新地址: %q", auth)
		}
	}
}

func TestActivateRejectsUnusableActiveProfile(t *testing.T) {
	r, _ := newTestRouter(t)

	// 1. 保存一套填了不同 BaseURL 但未填 APIKey 的备用配置：保存本身允许，激活必须拒绝。
	raw, _ := json.Marshal(map[string]any{
		"name":            "缺密钥第三方配置",
		"provider":        "openai",
		"base_url":        "https://third-party.invalid/v1",
		"model":           "gpt-4o-mini",
		"timeout_seconds": 30,
		"enabled":         true,
		"is_active":       false,
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/model-profiles", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建备用配置失败: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	actW := httptest.NewRecorder()
	r.ServeHTTP(actW, httptest.NewRequest(http.MethodPost, "/api/model-profiles/"+created.ID+"/activate", nil))
	if actW.Code != http.StatusConflict || !strings.Contains(actW.Body.String(), "invalid_active_profile") {
		t.Fatalf("无法构造客户端的配置不得切换为生效: %d %s", actW.Code, actW.Body.String())
	}

	// 2. 新建时直接勾选立即生效但缺少密钥同样应被拒绝。
	raw2, _ := json.Marshal(map[string]any{
		"name":            "直接生效缺密钥",
		"provider":        "openai",
		"base_url":        "https://third-party.invalid/v1",
		"model":           "gpt-4o-mini",
		"timeout_seconds": 30,
		"enabled":         true,
		"is_active":       true,
	})
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/model-profiles", bytes.NewReader(raw2))
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict || !strings.Contains(w2.Body.String(), "invalid_active_profile") {
		t.Fatalf("直接创建不可用的生效配置应被拒绝: %d %s", w2.Code, w2.Body.String())
	}
}
