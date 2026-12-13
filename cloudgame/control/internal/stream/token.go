// Package stream 的串流令牌部分：统一委托给 pkg/streamtoken，避免与 signaling 的实现漂移。
package stream

import (
	"time"

	"github.com/hequan2017/go-docker-manage/pkg/streamtoken"
)

// 角色常量。
const (
	RoleAgent  = streamtoken.RoleAgent
	RolePlayer = streamtoken.RolePlayer
)

// 令牌错误。
var (
	ErrMalformed     = streamtoken.ErrMalformed
	ErrBadSignature  = streamtoken.ErrBadSignature
	ErrExpired       = streamtoken.ErrExpired
	ErrInvalidClaims = streamtoken.ErrInvalidClaims
)

// Claims 令牌负载。
type Claims = streamtoken.Claims

// Sign 使用 secret 签发令牌。
func Sign(secret string, c Claims) (string, error) { return streamtoken.Sign(secret, c) }

// SignWithTTL 以 now 为起点签发 ttl 有效期的令牌。
func SignWithTTL(secret, sessionID, role string, now time.Time, ttl time.Duration) (string, time.Time, error) {
	return streamtoken.SignWithTTL(secret, sessionID, role, now, ttl)
}

// Verify 校验签名与过期时间。
func Verify(secret, raw string, now time.Time) (Claims, error) {
	return streamtoken.Verify(secret, raw, now)
}
