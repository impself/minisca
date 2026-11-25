package app

import (
	"errors"
	"testing"

	"github.com/impself/minisca/internal/config"
	"github.com/impself/minisca/internal/llm"
	"github.com/impself/minisca/internal/store"
)

// TestValidateProfileKeyBinding 固定密钥与地址绑定规则：连接测试与配置
// 编辑保存共用此函数。
func TestValidateProfileKeyBinding(t *testing.T) {
	s := &Service{LLMConfig: config.LLMConfig{BaseURL: "https://env.example.com"}}
	saved := store.ModelProfile{BaseURL: "https://old.example.com", APIKey: "sk-old"}

	if err := s.ValidateProfileKeyBinding(saved, "https://new.example.com", true); !errors.Is(err, ErrAPIKeyAddressChanged) {
		t.Fatalf("换地址保留密钥应拒绝: %v", err)
	}
	// 地址不变（含尾斜杠差异）时保留密钥可用。
	if err := s.ValidateProfileKeyBinding(saved, "https://old.example.com/", true); err != nil {
		t.Fatalf("地址未变应通过: %v", err)
	}
	// 不保留密钥时换地址不受此规则约束（新密钥或清除后由构建规则兜底）。
	if err := s.ValidateProfileKeyBinding(saved, "https://new.example.com", false); err != nil {
		t.Fatalf("不保留密钥应通过: %v", err)
	}
	// 无专属密钥可保留时同样不受约束。
	if err := s.ValidateProfileKeyBinding(store.ModelProfile{BaseURL: "https://old.example.com"}, "https://new.example.com", true); err != nil {
		t.Fatalf("没有专属密钥应通过: %v", err)
	}

	// 保存时未单独配置地址（密钥实际发往环境地址）：换到其他地址拒绝，
	// 回落环境地址（新地址为空）可用。
	envKey := store.ModelProfile{APIKey: "sk-env"}
	if err := s.ValidateProfileKeyBinding(envKey, "https://other.example.com", true); !errors.Is(err, ErrAPIKeyAddressChanged) {
		t.Fatalf("从环境地址换到其他地址应拒绝: %v", err)
	}
	if err := s.ValidateProfileKeyBinding(envKey, "", true); err != nil {
		t.Fatalf("保持环境地址应通过: %v", err)
	}
}

// TestResolveActiveProfileNeverFallsBackToDefault 验证存在生效配置但无法构造
// 客户端时，绝不静默回退到服务端默认 LLM 客户端，防止把源码发往默认服务。
func TestResolveActiveProfileNeverFallsBackToDefault(t *testing.T) {
	defaultCfg := config.LLMConfig{
		BaseURL: "https://default.example.com/v1",
		APIKey:  "sk-default",
		Model:   "default-model",
		Timeout: 10,
	}
	defaultClient := llm.New(defaultCfg)
	s := &Service{
		LLMConfig: defaultCfg,
		LLM:       defaultClient,
		ModelName: defaultCfg.Model,
	}

	// 1. 生效配置指定了第三方地址却缺少密钥：必须报错且 client 为 nil。
	badActive := &store.ModelProfile{
		ID:       "prof-1",
		Name:     "第三方缺密钥",
		BaseURL:  "https://other.example.com/v1",
		Model:    "other-model",
		Enabled:  true,
		IsActive: true,
	}
	client, modelName, profileID, err := s.resolveActiveProfileClient(badActive, nil)
	if err == nil || client != nil {
		t.Fatalf("生效配置无法构造客户端时不得回退默认客户端: client=%v err=%v", client, err)
	}
	if modelName != "other-model" || profileID != "prof-1" {
		t.Fatalf("应保留生效配置归属以便记账拒绝: model=%q profileID=%q", modelName, profileID)
	}

	// 2. 读取生效配置出错时同样不得静默回退。
	client, _, _, err = s.resolveActiveProfileClient(nil, errors.New("db unavailable"))
	if err == nil || client != nil {
		t.Fatalf("读取生效配置失败时不得回退默认客户端: client=%v err=%v", client, err)
	}

	// 3. 确实没有生效配置时才回退到服务端默认客户端。
	client, modelName, profileID, err = s.resolveActiveProfileClient(nil, nil)
	if err != nil || client != defaultClient || modelName != "default-model" || profileID != "" {
		t.Fatalf("无生效配置时应回退默认客户端: client=%v model=%q profileID=%q err=%v", client, modelName, profileID, err)
	}
}
