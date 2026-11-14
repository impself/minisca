// Package access 签发与校验分享的编辑令牌。
// 令牌与分享 ID 绑定，保存于进程内存；重启后旧令牌全部失效。
package access

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"sync"
)

type TokenService struct {
	mu     sync.RWMutex
	tokens map[string]string // share id -> token
}

func NewTokenService() *TokenService {
	return &TokenService{tokens: map[string]string{}}
}

// Issue 为分享生成一个新令牌；重复调用会覆盖旧令牌。
func (t *TokenService) Issue(shareID string) string {
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		// rand 失败没有可用兜底，直接 panic 让进程退出。
		panic(err)
	}
	token := base64.RawURLEncoding.EncodeToString(b[:])
	t.mu.Lock()
	t.tokens[shareID] = token
	t.mu.Unlock()
	return token
}

// Valid 校验令牌是否与分享匹配。
func (t *TokenService) Valid(shareID, token string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	want := t.tokens[shareID]
	if want == "" || token == "" {
		return false
	}
	return hash(token) == hash(want)
}

// hash 把令牌映射为定长摘要再比较，避免直接比较原始串。
func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return string(sum[:])
}
