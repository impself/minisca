package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

// TestModelConnectionInput 是测试模型连接接口的输入参数。
// 若提供 ProfileID，则以该已保存配置为基础，表单中非空字段可覆盖本次测试；
// APIKey 留空时沿用已保存配置的密钥或（地址一致时的）服务端环境密钥。
type TestModelConnectionInput struct {
	ProfileID      string
	Provider       string
	BaseURL        string
	Model          string
	APIKey         string
	TimeoutSeconds int
}

// TestModelConnectionResult 是模型连通性测试的结构化返回。
type TestModelConnectionResult struct {
	OK           bool   `json:"ok"`
	LatencyMS    int64  `json:"latency_ms"`
	Model        string `json:"model,omitempty"`
	ReplyPreview string `json:"reply_preview,omitempty"`
	Error        string `json:"error,omitempty"`
}

func sameBaseURL(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

// buildClientFromProfile 按 profile 与基础环境配置构造 LLM 客户端。
// 若 profile 未单独配置 APIKey，只有在 BaseURL 留空或与基础环境一致时才允许复用基础环境密钥，
// 防止将环境密钥误发往其他第三方地址。
func (s *Service) buildClientFromProfile(profile store.ModelProfile) (*llm.Client, config.LLMConfig, error) {
	cfg := s.LLMConfig
	if profile.BaseURL != "" {
		cfg.BaseURL = profile.BaseURL
	}
	if profile.Model != "" {
		cfg.Model = profile.Model
	}
	if profile.TimeoutSeconds > 0 {
		cfg.Timeout = profile.TimeoutSeconds
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60
	}
	if profile.APIKey != "" {
		cfg.APIKey = profile.APIKey
	} else if profile.BaseURL != "" && !sameBaseURL(profile.BaseURL, s.LLMConfig.BaseURL) {
		return nil, config.LLMConfig{}, errors.New("未填写该配置的 API Key，且 Base URL 与服务端默认地址不一致，无法复用环境密钥")
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置 Base URL，且服务端未设置默认地址")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置 API Key，且服务端未设置默认密钥")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置模型标识")
	}
	return llm.New(cfg), cfg, nil
}

// resolveScanLLM 优先使用当前生效的模型配置，未设置时回退到服务端默认 LLM 客户端。
func (s *Service) resolveScanLLM(ctx context.Context) (*llm.Client, string) {
	if s.Store != nil {
		if active, err := s.Store.ActiveModelProfile(ctx); err == nil && active != nil {
			if client, cfg, berr := s.buildClientFromProfile(*active); berr == nil {
				return client, cfg.Model
			}
		}
	}
	return s.LLM, s.ModelName
}

// TestModelConnection 发起一次真实最小对话探测，验证模型地址、密钥与模型标识是否可用。
func (s *Service) TestModelConnection(ctx context.Context, in TestModelConnectionInput) TestModelConnectionResult {
	var profile store.ModelProfile
	if in.ProfileID != "" && s.Store != nil {
		loaded, err := s.Store.GetModelProfile(ctx, in.ProfileID)
		if err != nil {
			return TestModelConnectionResult{OK: false, Error: "模型配置不存在或读取失败"}
		}
		profile = loaded
	}
	if strings.TrimSpace(in.Provider) != "" {
		profile.Provider = strings.TrimSpace(in.Provider)
	}
	if strings.TrimSpace(in.BaseURL) != "" {
		profile.BaseURL = strings.TrimSpace(in.BaseURL)
	}
	if strings.TrimSpace(in.Model) != "" {
		profile.Model = strings.TrimSpace(in.Model)
	}
	if strings.TrimSpace(in.APIKey) != "" {
		profile.APIKey = strings.TrimSpace(in.APIKey)
	}
	if in.TimeoutSeconds > 0 {
		profile.TimeoutSeconds = in.TimeoutSeconds
	}

	client, cfg, err := s.buildClientFromProfile(profile)
	if err != nil {
		return TestModelConnectionResult{OK: false, Error: err.Error()}
	}

	timeout := time.Duration(cfg.Timeout) * time.Second
	if timeout <= 0 || timeout > 20*time.Second {
		timeout = 20 * time.Second
	}
	testCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	reply, err := client.ChatTurns(testCtx, []llm.Turn{
		{Role: "user", Content: "Reply with OK."},
	})
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return TestModelConnectionResult{
			OK:        false,
			LatencyMS: latency,
			Model:     cfg.Model,
			Error:     err.Error(),
		}
	}
	preview := strings.TrimSpace(reply.Content)
	if len([]rune(preview)) > 80 {
		preview = string([]rune(preview)[:80]) + "…"
	}
	return TestModelConnectionResult{
		OK:           true,
		LatencyMS:    latency,
		Model:        cfg.Model,
		ReplyPreview: preview,
	}
}
