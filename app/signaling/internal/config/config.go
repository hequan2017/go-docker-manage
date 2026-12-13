// Package config 定义信令服务的配置结构与默认值。
package config

import (
	"errors"
	"strings"

	"github.com/zeromicro/go-zero/core/logx"
)

// Config 信令服务配置，对应 etc/signaling.yaml。
type Config struct {
	// Name 服务名，仅用于日志标识。
	Name string
	// ListenOn HTTP/WebSocket 监听地址。
	ListenOn string `json:",default=0.0.0.0:8443"`
	// Auth 令牌签发与校验相关配置。
	Auth Auth
	// AllowedOrigins 允许的浏览器来源；为空表示允许全部（开发默认，方便直连调试）。
	AllowedOrigins []string `json:",optional"`
	// IceServers 下发给 agent/player 的 STUN/TURN 列表，局域网阶段可以只配 STUN 或留空。
	IceServers []IceServer `json:"iceServers,optional"`
	// Log 日志配置，复用 go-zero logx。
	Log logx.LogConf `json:",optional"`
}

// Auth 鉴权配置。
type Auth struct {
	// Secret 令牌 HMAC-SHA256 密钥，agent/player 不持有该密钥，只持有签发后的令牌。
	// 标记 optional 以支持只通过 CG_STREAM_SECRET 环境变量注入；必填校验在 Config.Check。
	Secret string `json:",optional"`
	// ControlKey 调用 /api/token、/api/ice 时的控制面密钥（请求头 X-Control-Key）。
	// 标记 optional 以支持只通过 CG_CONTROL_KEY 环境变量注入；必填校验在 Config.Check。
	ControlKey string `json:",optional"`
	// TokenTTLSeconds 未显式指定 ttlSeconds 时的默认令牌有效期，单位秒。
	TokenTTLSeconds int64 `json:",default=600"`
}

// IceServer 单个 STUN/TURN 配置，字段名与浏览器 RTCIceServer 保持一致。
type IceServer struct {
	// URLs 形如 stun:host:3478、turn:host:3478?transport=udp。
	URLs []string `json:"urls"`
	// Username TURN 用户名，STUN 时留空。
	Username string `json:"username,optional"`
	// Credential TURN 密码，STUN 时留空。
	Credential string `json:"credential,optional"`
}

// Normalize 补齐默认值并清洗配置，不校验密钥是否为空。
// 刻意不命名为 Validate：go-zero 的 conf.MustLoad 会自动调用 Validate 接口，
// 那样只通过 CG_STREAM_SECRET/CG_CONTROL_KEY 注入密钥的部署会在覆盖前就被判为缺字段。
// 调用顺序：conf.MustLoad → Normalize → 环境变量覆盖 → Check。
func (c *Config) Normalize() {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = "signaling"
	}
	c.ListenOn = strings.TrimSpace(c.ListenOn)
	if c.ListenOn == "" {
		c.ListenOn = "0.0.0.0:8443"
	}

	c.Auth.Secret = strings.TrimSpace(c.Auth.Secret)
	c.Auth.ControlKey = strings.TrimSpace(c.Auth.ControlKey)
	if c.Auth.TokenTTLSeconds <= 0 {
		c.Auth.TokenTTLSeconds = 600
	}

	// 空配置的 IceServer 没有意义，直接丢弃，避免下发空对象让客户端解析报错。
	servers := make([]IceServer, 0, len(c.IceServers))
	for _, s := range c.IceServers {
		urls := make([]string, 0, len(s.URLs))
		for _, u := range s.URLs {
			if u = strings.TrimSpace(u); u != "" {
				urls = append(urls, u)
			}
		}
		if len(urls) == 0 {
			continue
		}
		s.URLs = urls
		servers = append(servers, s)
	}
	c.IceServers = servers
}

// Check 校验启动必需的密钥；必须在 Normalize 与环境变量覆盖之后调用。
func (c *Config) Check() error {
	if c.Auth.Secret == "" {
		return errors.New("Auth.Secret 不能为空")
	}
	if c.Auth.ControlKey == "" {
		return errors.New("Auth.ControlKey 不能为空，/api/token 需要它做鉴权")
	}
	return nil
}
