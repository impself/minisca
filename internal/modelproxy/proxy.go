// Package modelproxy 提供给隔离 Worker 容器使用的受控内网模型转发网关。
// Worker 留在 internal 隔离网内，仅持有内网网关令牌并通过固定路径访问受控网关；
// 真实供应商地址与 API Key 的读取和注入严格限制在网关进程内，不进入 Worker 容器或 Python 子进程。
package modelproxy

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultMaxBodyBytes = 2 << 20 // 2 MiB
)

// Upstream 描述单次转发解析出的目标模型供应商连接参数。
type Upstream struct {
	ProfileID string
	BaseURL   string
	APIKey    string
	Model     string
	Timeout   time.Duration
}

// Config 描述受控模型网关的上游目标与内网准入配置。
// 当 ResolveUpstream 为 nil 时，固定转发至 UpstreamBaseURL / UpstreamAPIKey。
type Config struct {
	UpstreamBaseURL string
	UpstreamAPIKey  string
	UpstreamModel   string
	GatewayToken    string
	Timeout         time.Duration
	MaxBodyBytes    int64
	Transport       http.RoundTripper
	ResolveUpstream func(context.Context) (Upstream, error)
	// ResolveProfile 按指定配置编号解析同一份上游配置（空串表示静态环境上游），
	// 用于将 Worker 的单次授权、实际发送与账本记录严格绑定到同一份配置。
	ResolveProfile func(ctx context.Context, profileID string) (Upstream, error)
}

type gateway struct {
	resolve        func(context.Context) (Upstream, error)
	resolveProfile func(context.Context, string) (Upstream, error)
	requireVersion bool
	gatewayToken   []byte
	defaultTimeout time.Duration
	maxBodyBytes   int64
	client         *http.Client
}

type activeModelResponse struct {
	Model          string `json:"model"`
	ProfileID      string `json:"profile_id"`
	ConfigVersion  string `json:"config_version"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// NewHandler 校验配置并返回受控转发处理器。
// 仅开放 GET /healthz、GET /v1/active-model 与 POST /v1/chat/completions，其余路径与方法一律拒绝。
func NewHandler(cfg Config) (http.Handler, error) {
	token := strings.TrimSpace(cfg.GatewayToken)
	if token == "" {
		return nil, errors.New("modelproxy: gateway token is required")
	}
	timeout := cfg.Timeout
	if timeout < 0 {
		timeout = 0
	}
	resolve := cfg.ResolveUpstream
	resolveProfile := cfg.ResolveProfile
	if resolve == nil {
		staticUp := Upstream{
			BaseURL: strings.TrimSpace(cfg.UpstreamBaseURL),
			APIKey:  strings.TrimSpace(cfg.UpstreamAPIKey),
			Model:   strings.TrimSpace(cfg.UpstreamModel),
			Timeout: timeout,
		}
		if err := validateUpstream(staticUp); err != nil {
			return nil, err
		}
		resolve = func(context.Context) (Upstream, error) { return staticUp, nil }
		if resolveProfile == nil {
			resolveProfile = func(_ context.Context, profileID string) (Upstream, error) {
				if strings.TrimSpace(profileID) != "" {
					return Upstream{}, errors.New("modelproxy: dynamic profile lookup not enabled")
				}
				return staticUp, nil
			}
		}
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBodyBytes
	}
	transport := cfg.Transport
	if transport == nil {
		if base, ok := http.DefaultTransport.(*http.Transport); ok {
			cloned := base.Clone()
			cloned.MaxIdleConns = 100
			cloned.MaxIdleConnsPerHost = 32
			cloned.IdleConnTimeout = 90 * time.Second
			cloned.TLSHandshakeTimeout = 30 * time.Second
			cloned.ResponseHeaderTimeout = 60 * time.Second
			transport = cloned
		}
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return &gateway{
		resolve:        resolve,
		resolveProfile: resolveProfile,
		requireVersion: cfg.ResolveUpstream != nil,
		gatewayToken:   []byte(token),
		defaultTimeout: timeout,
		maxBodyBytes:   maxBody,
		client:         client,
	}, nil
}

func validateUpstream(up Upstream) error {
	parsed, err := url.Parse(strings.TrimSpace(up.BaseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("modelproxy: upstream base_url must be a valid http(s) URL")
	}
	if strings.TrimSpace(up.APIKey) == "" {
		return errors.New("modelproxy: upstream api_key is required")
	}
	return nil
}

// requireUpstream 校验解析出的上游配置；无效时记日志并回 502（what 用于区分
// 日志场景，如 "active model config"），返回是否可以继续处理。
func requireUpstream(w http.ResponseWriter, up Upstream, what string) bool {
	if err := validateUpstream(up); err != nil {
		log.Printf("modelproxy: invalid %s: %v", what, err)
		writeJSONError(w, http.StatusBadGateway, "invalid upstream configuration")
		return false
	}
	return true
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/healthz":
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	case "/v1/active-model":
		if r.Method != http.MethodGet {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.handleActiveModel(w, r)
	case "/v1/chat/completions":
		if r.Method != http.MethodPost {
			writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		g.forwardChatCompletions(w, r)
	default:
		writeJSONError(w, http.StatusNotFound, "not found")
	}
}

// handleActiveModel 仅向已鉴权内网 Worker 返回非敏感模型元信息（model、profile_id、timeout_seconds），
// 绝不暴露 base_url 或 api_key。
func (g *gateway) handleActiveModel(w http.ResponseWriter, r *http.Request) {
	if !g.authorized(r.Header.Get("Authorization")) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	up, err := g.resolve(r.Context())
	if err != nil {
		log.Printf("modelproxy: resolve active model failed: %v", err)
		writeJSONError(w, http.StatusBadGateway, "upstream configuration unavailable")
		return
	}
	if !requireUpstream(w, up, "active model config") {
		return
	}
	model := strings.TrimSpace(up.Model)
	if model == "" {
		writeJSONError(w, http.StatusBadGateway, "active model name is not configured")
		return
	}
	timeout := up.Timeout
	if timeout <= 0 {
		timeout = g.defaultTimeout
	}
	// 指纹输入与响应的超时口径保持一致：upstreamVersion 不再做回退。
	up.Timeout = timeout
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(activeModelResponse{
		Model:          model,
		ProfileID:      strings.TrimSpace(up.ProfileID),
		ConfigVersion:  g.upstreamVersion(up),
		TimeoutSeconds: int(timeout.Seconds()),
	})
}

func (g *gateway) forwardChatCompletions(w http.ResponseWriter, r *http.Request) {
	if !g.authorized(r.Header.Get("Authorization")) {
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, g.maxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		writeJSONError(w, http.StatusBadRequest, "empty request body")
		return
	}

	up, err := g.resolveForRequest(r)
	if err != nil {
		log.Printf("modelproxy: resolve upstream failed: %v", err)
		writeJSONError(w, http.StatusBadGateway, "upstream configuration unavailable")
		return
	}
	if !requireUpstream(w, up, "upstream config") {
		return
	}
	if !g.verifyConfigVersion(r, up) {
		log.Printf("modelproxy: rejected request due to config version mismatch (profile_id=%q)", strings.TrimSpace(up.ProfileID))
		writeJSONError(w, http.StatusConflict, "model profile version mismatch")
		return
	}
	if model := strings.TrimSpace(up.Model); model != "" {
		rewritten, rerr := overrideModelField(body, model)
		if rerr != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json request body")
			return
		}
		body = rewritten
	}

	// up 来自 resolveForRequest，Timeout 已规范化。
	timeout := up.Timeout
	reqCtx := r.Context()
	if timeout > 0 {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(reqCtx, timeout)
		defer cancel()
	}

	endpoint := strings.TrimRight(strings.TrimSpace(up.BaseURL), "/") + "/chat/completions"
	upstreamReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "failed to create upstream request")
		return
	}
	contentType := r.Header.Get("Content-Type")
	if strings.TrimSpace(contentType) == "" {
		contentType = "application/json"
	}
	upstreamReq.Header.Set("Content-Type", contentType)
	if accept := strings.TrimSpace(r.Header.Get("Accept")); accept != "" {
		upstreamReq.Header.Set("Accept", accept)
	}
	upstreamReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(up.APIKey))

	resp, err := g.client.Do(upstreamReq)
	if err != nil {
		log.Printf("modelproxy: upstream transport error: %v", err)
		writeJSONError(w, http.StatusBadGateway, "upstream request failed")
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("modelproxy: upstream returned HTTP %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.WriteHeader(resp.StatusCode)
	copyFlush(w, resp.Body)
}

// resolveForRequest 按请求头选择上游：profile 绑定优先，其次静态上游声明，
// 都没有时取当前生效配置。返回前把 Timeout 统一规范化为 defaultTimeout。
func (g *gateway) resolveForRequest(r *http.Request) (Upstream, error) {
	reqProfileID := strings.TrimSpace(r.Header.Get("X-Minisca-Profile-Id"))
	var (
		up  Upstream
		err error
	)
	switch {
	case reqProfileID != "":
		if g.resolveProfile == nil {
			return Upstream{}, errors.New("modelproxy: profile binding requested without ResolveProfile")
		}
		up, err = g.resolveProfile(r.Context(), reqProfileID)
	case strings.TrimSpace(r.Header.Get("X-Minisca-Static-Upstream")) == "1":
		if g.resolveProfile == nil {
			up, err = g.resolve(r.Context())
		} else {
			up, err = g.resolveProfile(r.Context(), "")
		}
	default:
		up, err = g.resolve(r.Context())
	}
	if err != nil {
		return Upstream{}, err
	}
	if up.Timeout <= 0 {
		up.Timeout = g.defaultTimeout
	}
	return up, nil
}

// upstreamVersion 对上游配置的全部关键字段计算单向 HMAC-SHA256 版本指纹：
// 同一 profile_id 下的模型、地址、密钥或超时任一变更都会使版本指纹变化，且绝不泄露密钥。
// 调用方须传入已经规范化的 Timeout（见 resolveForRequest 与 handleActiveModel）。
func (g *gateway) upstreamVersion(up Upstream) string {
	mac := hmac.New(sha256.New, g.gatewayToken)
	writeField := func(v string) {
		_, _ = fmt.Fprintf(mac, "%d:%s|", len(v), v)
	}
	writeField(strings.TrimSpace(up.ProfileID))
	writeField(strings.TrimRight(strings.TrimSpace(up.BaseURL), "/"))
	writeField(strings.TrimSpace(up.APIKey))
	writeField(strings.TrimSpace(up.Model))
	writeField(fmt.Sprintf("%d", int(up.Timeout.Seconds())))
	return hex.EncodeToString(mac.Sum(nil))
}

func (g *gateway) verifyConfigVersion(r *http.Request, up Upstream) bool {
	gotVersion := strings.TrimSpace(r.Header.Get("X-Minisca-Config-Version"))
	boundCall := strings.TrimSpace(r.Header.Get("X-Minisca-Profile-Id")) != "" ||
		strings.TrimSpace(r.Header.Get("X-Minisca-Static-Upstream")) == "1"
	if gotVersion == "" {
		return !g.requireVersion && !boundCall
	}
	wantVersion := g.upstreamVersion(up)
	return subtle.ConstantTimeCompare([]byte(gotVersion), []byte(wantVersion)) == 1
}

func overrideModelField(body []byte, model string) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	encodedModel, err := json.Marshal(model)
	if err != nil {
		return nil, err
	}
	payload["model"] = encodedModel
	return json.Marshal(payload)
}

func (g *gateway) authorized(header string) bool {
	token, ok := strings.CutPrefix(strings.TrimSpace(header), "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(token)), g.gatewayToken) == 1
}

func copyFlush(w http.ResponseWriter, src io.Reader) {
	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":{"message":"` + msg + `"}}`))
}
