// Package token 是 signaling 的串流令牌入口：统一委托给 pkg/streamtoken，与控制面共用一份实现。
package token

import (
	"time"

	"github.com/hequan2017/go-docker-manage/pkg/streamtoken"
)

// 角色常量。
const (
	RoleAgent  = streamtoken.RoleAgent
	RolePlayer = streamtoken.RolePlayer
)

// 令牌校验错误。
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

// Verify 校验签名与过期时间。
func Verify(secret, raw string, now time.Time) (Claims, error) {
	return streamtoken.Verify(secret, raw, now)
}
