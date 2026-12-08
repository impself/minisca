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

// SameBaseURL 判断两个服务地址在去掉首尾空白与末尾斜杠后是否相同。
// 「地址变化不得复用密钥」的判断在平台与模型网关两侧都以它为准。
func SameBaseURL(a, b string) bool {
	return strings.TrimRight(strings.TrimSpace(a), "/") == strings.TrimRight(strings.TrimSpace(b), "/")
}

// ErrAPIKeyAddressChanged 表示服务地址已变化，保留的专属密钥不能发往新地址。
var ErrAPIKeyAddressChanged = errors.New("服务地址已变化：请重新填写该地址的 API Key，或先清除密钥")

// effectiveBaseURL 返回配置的服务地址；profile 未单独配置时为服务端环境默认地址。
func (s *Service) effectiveBaseURL(profileBaseURL string) string {
	if strings.TrimSpace(profileBaseURL) != "" {
		return profileBaseURL
	}
	return s.LLMConfig.BaseURL
}

// ValidateProfileKeyBinding 校验保留的专属密钥是否仍发往其保存时的服务地址：
// 地址变化（含回落/切换环境默认地址）时必须重新提供或清除密钥。连接测试
// 与配置编辑保存共用此规则，防止旧密钥被发往更换后的地址。
func (s *Service) ValidateProfileKeyBinding(profile store.ModelProfile, newBaseURL string, keepKey bool) error {
	if !keepKey || profile.APIKey == "" {
		return nil
	}
	if !SameBaseURL(s.effectiveBaseURL(profile.BaseURL), s.effectiveBaseURL(newBaseURL)) {
		return ErrAPIKeyAddressChanged
	}
	return nil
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
	cfg.Timeout = profile.TimeoutSeconds
	if profile.APIKey != "" {
		cfg.APIKey = profile.APIKey
	} else if profile.BaseURL != "" && !SameBaseURL(profile.BaseURL, s.LLMConfig.BaseURL) {
		return nil, config.LLMConfig{}, errors.New("未填写该配置的 API Key，且 Base URL 与服务端默认地址不一致，无法复用环境密钥")
	}
	if strings.TrimSpace(cfg.BaseURL) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置 Base URL，且服务端未设置默认地址")
	}
	if err := llm.ValidateBaseURL(cfg.BaseURL); err != nil {
		return nil, config.LLMConfig{}, errors.New("Base URL 不受允许：仅支持 http/https 且禁止访问云元数据或未白名单私网地址")
	}
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置 API Key，且服务端未设置默认密钥")
	}
	if strings.TrimSpace(cfg.Model) == "" {
		return nil, config.LLMConfig{}, errors.New("未配置模型标识")
	}
	return llm.New(cfg), cfg, nil
}

// ValidateActiveProfile 校验配置被设为当前生效时是否可真实构造客户端，
// 避免页面显示切换成功，运行时却无法向该地址发起请求。
func (s *Service) ValidateActiveProfile(profile store.ModelProfile) error {
	_, _, err := s.buildClientFromProfile(profile)
	return err
}

// resolveScanLLM 优先使用当前生效的模型配置，未设置时回退到服务端默认 LLM
// 客户端。第二、三个返回值是实际使用的模型名与配置编号，供调用登记归属；
// 若生效配置无法建立客户端，返回错误且 client 为 nil，绝不静默改发默认服务。
func (s *Service) resolveScanLLM(ctx context.Context) (*llm.Client, string, string, error) {
	if s.ForceGatewayLLM {
		if s.LLM == nil {
			return nil, "", "", errors.New("worker is running in isolated no-llm mode")
		}
		meta, err := s.LLM.FetchGatewayActiveModel(ctx)
		if err != nil {
			return nil, "", "", err
		}
		return s.LLM.WithGatewayModel(meta), meta.Model, meta.ProfileID, nil
	}
	if s.Store == nil {
		return s.LLM, s.ModelName, "", nil
	}
	active, err := s.Store.ActiveModelProfile(ctx)
	return s.resolveActiveProfileClient(active, err)
}

// ScanModelAvailable 报告当前能否建立真实发送客户端：文件、环境或数据库生效配置
// 任一可用即为真，供 CLI 决定保护时限。
func (s *Service) ScanModelAvailable(ctx context.Context) bool {
	client, _, _, err := s.resolveScanLLM(ctx)
	return err == nil && client != nil
}

// resolveScanLLMForPurpose 在 resolveScanLLM 基础上按请求用途应用可选分级模型路由
// （如 plan/verify 使用轻量快模型，investigate/arbitrate 使用强推理模型）。
// 未配置对应路由或运行于受控网关强制模式时保持原模型不变。
func (s *Service) resolveScanLLMForPurpose(ctx context.Context, purpose string) (*llm.Client, string, string, error) {
	client, modelName, profileID, err := s.resolveScanLLM(ctx)
	if err != nil || client == nil || s.ForceGatewayLLM {
		return client, modelName, profileID, err
	}
	key := strings.ToLower(strings.TrimSpace(purpose))
	if key == "" || len(s.LLMConfig.ModelRoutes) == 0 {
		return client, modelName, profileID, nil
	}
	routed := strings.TrimSpace(s.LLMConfig.ModelRoutes[key])
	if routed == "" || routed == modelName {
		return client, modelName, profileID, nil
	}
	return client.WithModel(routed), routed, profileID, nil
}

func (s *Service) resolveActiveProfileClient(active *store.ModelProfile, err error) (*llm.Client, string, string, error) {
	if err != nil {
		return nil, "", "", err
	}
	if active != nil {
		client, cfg, berr := s.buildClientFromProfile(*active)
		if berr != nil {
			return nil, active.Model, active.ID, berr
		}
		return client, cfg.Model, active.ID, nil
	}
	return s.LLM, s.ModelName, "", nil
}

// connectionProbeMaxTokens 是连接探测的输出上限。探测只验证地址、密钥与模型
// 标识可用，不需要完整回复；输出被截断时供应商仍返回 2xx，判定不受影响。
const connectionProbeMaxTokens = 16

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
	// 沿用已保存密钥而地址变化时拒绝：专属密钥只对保存它的服务地址有效。
	// 必须在用表单地址覆盖之前比较，否则比较的两边都是新地址。表单提供了
	// 新密钥时不校验（新密钥发往新地址是明确意图）。测试表单是「对已保存
	// 配置的覆盖」：base_url 留空表示不改，按已保存地址比较（不同于编辑
	// 保存时留空表示清空并回落环境地址）。
	if strings.TrimSpace(in.APIKey) == "" {
		targetURL := strings.TrimSpace(in.BaseURL)
		if targetURL == "" {
			targetURL = profile.BaseURL
		}
		if err := s.ValidateProfileKeyBinding(profile, targetURL, true); err != nil {
			return TestModelConnectionResult{OK: false, Error: err.Error()}
		}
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
	}, connectionProbeMaxTokens)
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
