// Package token 实现云游戏信令令牌的签发与校验。
//
// 线格式（与 cloudgame/docs/protocol.md 第 2 节一致）：
//
//	base64url(payload_json) + "." + base64url(HMAC-SHA256(secret, base64url(payload_json)))
//
// payload 形如 {"sid":"s1","role":"agent","exp":1730000000}。
// base64url 使用无填充（RFC 4648 §5）形式，避免 URL 中出现 "="。
package token

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 角色常量，与 cloudgame/protocol/wire.h 的 kRoleAgent / kRolePlayer 保持一致。
const (
	RoleAgent  = "agent"
	RolePlayer = "player"
)

// 令牌校验错误，调用方可据此返回不同错误码。
var (
	ErrMalformed     = errors.New("令牌格式错误")
	ErrBadSignature  = errors.New("令牌签名无效")
	ErrExpired       = errors.New("令牌已过期")
	ErrInvalidClaims = errors.New("令牌内容无效")
)

// Claims 令牌负载，字段名遵循协议约定的短名。
type Claims struct {
	// SessionID 会话标识，必须与 hello 消息里的 sessionId 一致。
	SessionID string `json:"sid"`
	// Role 角色，只能是 agent 或 player。
	Role string `json:"role"`
	// Exp 过期时间，Unix 秒。
	Exp int64 `json:"exp"`
}

// Sign 使用 secret 签发令牌；secret 为空或 payload 不合法时返回错误。
func Sign(secret string, c Claims) (string, error) {
	if secret == "" {
		return "", errors.New("令牌密钥为空")
	}
	if err := c.valid(); err != nil {
		return "", err
	}

	payload, err := json.Marshal(c)
	if err != nil {
		return "", fmt.Errorf("序列化令牌负载失败: %w", err)
	}

	seg := base64.RawURLEncoding.EncodeToString(payload)
	signature := sign(secret, seg)
	return seg + "." + signature, nil
}

// Verify 校验令牌签名与过期时间，成功时返回负载。
// 签名使用 hmac.Equal 做常量时间比较，避免时序侧信道。
func Verify(secret, raw string, now time.Time) (Claims, error) {
	var claims Claims

	if secret == "" {
		return claims, errors.New("令牌密钥为空")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return claims, ErrMalformed
	}
	if strings.Count(raw, ".") != 1 {
		return claims, ErrMalformed
	}

	seg, sigText, _ := strings.Cut(raw, ".")
	if seg == "" || sigText == "" {
		return claims, ErrMalformed
	}

	got, err := base64.RawURLEncoding.DecodeString(sigText)
	if err != nil {
		return claims, ErrMalformed
	}
	want, err := base64.RawURLEncoding.DecodeString(sign(secret, seg))
	if err != nil {
		return claims, ErrMalformed
	}
	if !hmac.Equal(got, want) {
		return claims, ErrBadSignature
	}

	payload, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return claims, ErrMalformed
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return claims, ErrMalformed
	}
	if err := claims.valid(); err != nil {
		return claims, err
	}
	// 过期判定：exp 小于等于当前时间即失效（与客户端时钟误差无关，只信任服务端时间）。
	if now.Unix() >= claims.Exp {
		return claims, ErrExpired
	}

	return claims, nil
}

// sign 计算 base64url(HMAC-SHA256(secret, seg))。
func sign(secret, seg string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(seg))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// valid 校验负载字段取值范围。
func (c Claims) valid() error {
	if strings.TrimSpace(c.SessionID) == "" {
		return fmt.Errorf("%w: sid 不能为空", ErrInvalidClaims)
	}
	if c.Role != RoleAgent && c.Role != RolePlayer {
		return fmt.Errorf("%w: role 必须是 agent 或 player", ErrInvalidClaims)
	}
	if c.Exp <= 0 {
		return fmt.Errorf("%w: exp 必须为正数", ErrInvalidClaims)
	}
	return nil
}
