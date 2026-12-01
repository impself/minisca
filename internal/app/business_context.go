package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/impself/minisca/internal/store"
)

var ErrBusinessParentRequired = errors.New("business review requires a completed technical review")

func ParseBusinessContext(raw []byte) (*store.BusinessContext, error) {
	var input struct {
		Rules []string `json:"rules"`
	}
	if err := json.Unmarshal(raw, &input, json.RejectUnknownMembers(true)); err != nil {
		return nil, errors.New("业务规则须为包含字符串数组 rules 的 JSON 对象")
	}
	if len(input.Rules) == 0 {
		return nil, errors.New("请填写至少一条业务规则")
	}
	rules := make([]store.BusinessRule, 0, len(input.Rules))
	total := 0
	for i, rule := range input.Rules {
		if strings.TrimSpace(rule) == "" || strings.ContainsRune(rule, 0) {
			return nil, fmt.Errorf("业务规则 R%d 不能为空或包含空字符", i+1)
		}
		total += utf8.RuneCountInString(rule)
		if total > 4000 {
			return nil, errors.New("业务规则合计不能超过 4,000 个 Unicode 字符")
		}
		rules = append(rules, store.BusinessRule{ID: fmt.Sprintf("R%d", i+1), Text: rule})
	}
	canonical, err := json.Marshal(input.Rules)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(canonical)
	return &store.BusinessContext{Rules: rules, SHA256: hex.EncodeToString(digest[:])}, nil
}
