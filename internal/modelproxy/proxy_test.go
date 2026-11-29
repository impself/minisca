package modelproxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewHandlerValidation(t *testing.T) {
	cases := []Config{
		{UpstreamBaseURL: "ftp://example.com", UpstreamAPIKey: "k", GatewayToken: "t"},
		{UpstreamBaseURL: "https://example.com/v1", UpstreamAPIKey: "", GatewayToken: "t"},
		{UpstreamBaseURL: "https://example.com/v1", UpstreamAPIKey: "k", GatewayToken: ""},
	}
	for _, cfg := range cases {
		if _, err := NewHandler(cfg); err == nil {
			t.Fatalf("期望非法配置报错: %+v", cfg)
		}
	}
}

func TestGatewayStrictAllowlistAndCredentialSwap(t *testing.T) {
	var gotPath, gotAuth, gotBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"ok"}`))
	}))
	t.Cleanup(upstream.Close)

	h, err := NewHandler(Config{
		UpstreamBaseURL: upstream.URL + "/api/v4/",
		UpstreamAPIKey:  "real-upstream-secret",
		GatewayToken:    "internal-worker-token",
		Timeout:         5 * time.Second,
		MaxBodyBytes:    128,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. /healthz 放行 GET，拒绝 POST。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz 期望 200，实际 %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /healthz 期望 405，实际 %d", rec.Code)
	}

	// 2. 任意非白名单路径一律 404，防止代理被滥作通用转发。
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/models", strings.NewReader(`{}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("非白名单路径期望 404，实际 %d", rec.Code)
	}

	// 3. 缺令牌或错令牌返回 401。
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误网关令牌期望 401，实际 %d", rec.Code)
	}

	// 4. 超出体积限制返回 413。
	bigReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(bytes.Repeat([]byte("a"), 256)))
	bigReq.Header.Set("Authorization", "Bearer internal-worker-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, bigReq)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("超限请求体期望 413，实际 %d", rec.Code)
	}

	// 5. 合法请求转发至预设上游 /chat/completions，并替换 Authorization 为真实上游密钥。
	okReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3"}`))
	okReq.Header.Set("Authorization", "Bearer internal-worker-token")
	okReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, okReq)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"ok"}` {
		t.Fatalf("转发结果异常: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/api/v4/chat/completions" {
		t.Fatalf("上游路径异常: %q", gotPath)
	}
	if gotAuth != "Bearer real-upstream-secret" {
		t.Fatalf("上游 Authorization 未替换为真实密钥: %q", gotAuth)
	}
	if gotBody != `{"model":"glm-5.3"}` {
		t.Fatalf("上游请求体不一致: %q", gotBody)
	}
}

func TestGatewayDynamicUpstreamResolver(t *testing.T) {
	var upstreamHits atomic.Int32
	var gotPath, gotAuth, gotBody string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"ok-dynamic"}`))
	}))
	t.Cleanup(upstream.Close)

	activeProfileID := "01a20000-0000-7000-8000-000000000001"
	profiles := map[string]Upstream{
		"01a20000-0000-7000-8000-000000000001": {
			ProfileID: "01a20000-0000-7000-8000-000000000001",
			BaseURL:   upstream.URL + "/profile-v1",
			APIKey:    "db-secret-v1",
			Model:     "glm-5.3-v1",
			Timeout:   5 * time.Second,
		},
		"01a20000-0000-7000-8000-000000000002": {
			ProfileID: "01a20000-0000-7000-8000-000000000002",
			BaseURL:   upstream.URL + "/profile-v2",
			APIKey:    "db-secret-v2",
			Model:     "glm-5.3-v2",
			Timeout:   5 * time.Second,
		},
	}

	h, err := NewHandler(Config{
		GatewayToken: "internal-worker-token",
		ResolveUpstream: func(rctx context.Context) (Upstream, error) {
			return profiles[activeProfileID], nil
		},
		ResolveProfile: func(_ context.Context, profileID string) (Upstream, error) {
			return profiles[profileID], nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. /v1/active-model 未鉴权拒绝，鉴权后只返回非敏感元信息（含 config_version，绝不含 base_url 或 api_key）。
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/active-model", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未鉴权 /v1/active-model 期望 401，实际 %d", rec.Code)
	}
	metaReq := httptest.NewRequest(http.MethodGet, "/v1/active-model", nil)
	metaReq.Header.Set("Authorization", "Bearer internal-worker-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, metaReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/active-model 期望 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	metaBody := rec.Body.String()
	if strings.Contains(metaBody, "db-secret-v1") || strings.Contains(metaBody, "profile-v1") {
		t.Fatalf("/v1/active-model 绝不能暴露上游地址或密钥: %s", metaBody)
	}
	var meta activeModelResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.Model != "glm-5.3-v1" || meta.ProfileID != activeProfileID || meta.ConfigVersion == "" {
		t.Fatalf("/v1/active-model 元信息不完整: %+v", meta)
	}

	// 2. 全局生效配置切换为另一编号 v2 时，携带原 profile_id + config_version 仍严格绑定到 v1 发送。
	activeProfileID = "01a20000-0000-7000-8000-000000000002"

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3-v1","messages":[]}`))
	req.Header.Set("Authorization", "Bearer internal-worker-token")
	req.Header.Set("X-Minisca-Profile-Id", meta.ProfileID)
	req.Header.Set("X-Minisca-Config-Version", meta.ConfigVersion)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != `{"id":"ok-dynamic"}` {
		t.Fatalf("绑定配置转发异常: code=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/profile-v1/chat/completions" || gotAuth != "Bearer db-secret-v1" || !strings.Contains(gotBody, `"model":"glm-5.3-v1"`) {
		t.Fatalf("携带原 profile_id+version 时必须发往原配置 v1，实际 path=%q auth=%q body=%s", gotPath, gotAuth, gotBody)
	}

	// 3. 同一 profile_id 原地修改内容（模型/地址/密钥变更）后，持旧 config_version 发送必须返回 409 停止转发。
	hitsBefore := upstreamHits.Load()
	updated := profiles[meta.ProfileID]
	updated.Model = "glm-5.3-v1-edited"
	updated.APIKey = "db-secret-v1-rotated"
	profiles[meta.ProfileID] = updated

	staleReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3-v1","messages":[]}`))
	staleReq.Header.Set("Authorization", "Bearer internal-worker-token")
	staleReq.Header.Set("X-Minisca-Profile-Id", meta.ProfileID)
	staleReq.Header.Set("X-Minisca-Config-Version", meta.ConfigVersion)
	staleReq.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, staleReq)
	if rec.Code != http.StatusConflict {
		t.Fatalf("同编号配置内容更新后持旧版本期望 409 Conflict，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	if upstreamHits.Load() != hitsBefore {
		t.Fatalf("版本不一致时不得转发任何上游请求，期望 %d 次实际 %d 次", hitsBefore, upstreamHits.Load())
	}

	// 4. 动态网关要求每次调用都提供配置版本。
	for _, test := range []struct {
		name      string
		profileID string
	}{
		{name: "without_version", profileID: meta.ProfileID},
		{name: "without_binding"},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"glm-5.3-v1","messages":[]}`))
			req.Header.Set("Authorization", "Bearer internal-worker-token")
			if test.profileID != "" {
				req.Header.Set("X-Minisca-Profile-Id", test.profileID)
			}
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if hits := upstreamHits.Load() - hitsBefore; rec.Code != http.StatusConflict || hits != 0 {
				t.Fatalf("缺少配置版本应返回 409 且不转发，实际 code=%d hits=%d", rec.Code, hits)
			}
		})
	}
}
