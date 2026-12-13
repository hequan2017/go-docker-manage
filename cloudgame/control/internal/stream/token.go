// Package stream 实现串流会话相关的纯逻辑：agent/player 令牌签发与 agent 启动命令。
//
// 令牌线格式与 cloudgame/docs/protocol.md 第 2 节、app/signaling/internal/token 完全一致：
//
//	base64url(payload_json) + "." + base64url(HMAC-SHA256(secret, base64url(payload_json)))
//
// payload 为 {"sid":"会话号","role":"agent|player","exp":Unix 秒}。signaling 是独立进程，
// 控制面不能 import 其 internal 包，因此这里保留一份同格式实现，两侧必须同步修改。
package stream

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

// 角色常量。
const (
	RoleAgent  = "agent"
	RolePlayer = "player"
)

// 令牌错误。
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

// Sign 使用 secret 签发令牌；secret 为空或负载不合法时返回错误。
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
	return seg + "." + sign(secret, seg), nil
}

// SignWithTTL 以 now 为起点签发 ttl 有效期的令牌，便于调用方统一时间基准。
func SignWithTTL(secret, sessionID, role string, now time.Time, ttl time.Duration) (string, time.Time, error) {
	exp := now.Add(ttl)
	tok, err := Sign(secret, Claims{SessionID: sessionID, Role: role, Exp: exp.Unix()})
	return tok, exp, err
}

// Verify 校验签名与过期时间，成功时返回负载；签名比较使用 hmac.Equal 常量时间比较。
func Verify(secret, raw string, now time.Time) (Claims, error) {
	var claims Claims
	if secret == "" {
		return claims, errors.New("令牌密钥为空")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Count(raw, ".") != 1 {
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
	if now.Unix() >= claims.Exp {
		return claims, ErrExpired
	}
	return claims, nil
}

func sign(secret, seg string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(seg))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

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
