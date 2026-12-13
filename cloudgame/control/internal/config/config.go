// Package config 定义云游戏控制面的配置结构与默认值。
//
// 配置文件由 go-zero 的 conf 包加载（YAML + json tag），因此所有字段都标注了
// optional / default，避免缺省字段导致启动失败；真正的补全与校验在 Normalize 中完成。
package config

import (
	"errors"
	"fmt"
	"strings"

	"github.com/zeromicro/go-zero/core/logx"
)

// Config 控制面配置，对应 etc/control.yaml。
type Config struct {
	// Name 服务名，仅用于日志标识。
	Name string `json:",optional"`
	// ListenOn HTTP 监听地址。
	ListenOn string `json:",optional"`
	// DB SQLite 配置。
	DB DBConfig `json:",optional"`
	// Auth JWT 配置（管理端与客户端共用）。
	Auth AuthConfig `json:",optional"`
	// Signaling 信令服务地址，仅用于拼装下发给客户端的 ws 地址，不参与令牌签发。
	Signaling SignalingConfig `json:",optional"`
	// Stream 串流令牌（agent / player）签发配置。
	Stream StreamConfig `json:",optional"`
	// NodeAgent 节点代理（Windows 服务）共享令牌配置。
	NodeAgent NodeAgentConfig `json:",optional"`
	// WebPlayer 静态播放页目录。
	WebPlayer WebPlayerConfig `json:",optional"`
	// CORS 允许跨域的前端来源（管理后台开发服务器）。
	CORS CORSConfig `json:",optional"`
	// IceServers 下发给播放端的 STUN/TURN 列表。
	IceServers []IceServer `json:"iceServers,optional"`
	// BootstrapAdmin 启动时确保存在的管理员账号。
	BootstrapAdmin BootstrapAdminConfig `json:",optional"`
	// Seed 演示数据。
	Seed SeedConfig `json:",optional"`
	// Log 日志配置，复用 go-zero logx。
	Log logx.LogConf `json:",optional"`
}

// DBConfig SQLite 配置。
type DBConfig struct {
	// Path 数据库文件路径，默认 data/control.db（相对进程工作目录）。
	Path string `json:",optional"`
}

// AuthConfig JWT 配置。
type AuthConfig struct {
	// Secret HS256 签名密钥。
	Secret string `json:",optional"`
	// ExpireSeconds 令牌有效期，默认 7 天。
	ExpireSeconds int64 `json:",optional"`
}

// SignalingConfig 信令服务配置。
type SignalingConfig struct {
	// BaseURL 信令 WebSocket 地址，例如 ws://127.0.0.1:8443/ws。
	BaseURL string `json:",optional"`
}

// StreamConfig 串流令牌与预授权配置。
type StreamConfig struct {
	// Secret 与 signaling 的 Auth.Secret 保持一致，用于 HMAC-SHA256 签发 agent/player 令牌。
	Secret string `json:",optional"`
	// PreAuthorizeMinutes 预授权窗口（分钟），默认 30。
	PreAuthorizeMinutes int `json:",optional"`
	// TokenTTLSeconds agent/player 令牌有效期，默认 2 小时。
	TokenTTLSeconds int64 `json:",optional"`
}

// NodeAgentConfig 节点代理配置。
type NodeAgentConfig struct {
	// Token 节点代理轮询任务/回报结果时携带的共享令牌（请求头 X-Node-Token），
	// 默认 dev-node-token，生产环境必须替换。
	Token string `json:",optional"`
	// Enabled 是否在创建会话时向节点 node-agent 申请预热虚拟机。
	// 默认 false，保持“创建即 running”的旧行为（便于本地 e2e 与无节点环境）。
	Enabled bool `json:",optional"`
	// ImageID 申请虚拟机时使用的系统镜像标识，默认 win11-base。
	ImageID string `json:",optional"`
	// TimeoutMs 调用 node-agent 分配/释放/查询接口的超时时间（毫秒），默认 5000。
	TimeoutMs int64 `json:",optional"`
	// PollIntervalMs 池空返回 202 后轮询虚拟机状态的间隔（毫秒），默认 2000。
	PollIntervalMs int64 `json:",optional"`
	// ReadyTimeoutSeconds 池空排队时等待虚拟机就绪的最长时间（秒），默认 90。
	ReadyTimeoutSeconds int `json:",optional"`
}

// WebPlayerConfig 静态播放页配置。
type WebPlayerConfig struct {
	// Dir 播放页目录，默认 cloudgame/web-player。
	Dir string `json:",optional"`
}

// CORSConfig 跨域配置。
type CORSConfig struct {
	// AllowedOrigins 允许的来源，默认放行管理后台开发服务器。
	AllowedOrigins []string `json:",optional"`
}

// IceServer 单个 STUN/TURN 配置，字段名与浏览器 RTCIceServer 一致。
type IceServer struct {
	// URLs 形如 stun:host:3478。
	URLs []string `json:"urls"`
	// Username TURN 用户名，STUN 时留空。
	Username string `json:"username,optional"`
	// Credential TURN 密码，STUN 时留空。
	Credential string `json:"credential,optional"`
}

// BootstrapAdminConfig 启动管理员配置。
type BootstrapAdminConfig struct {
	Username string `json:",optional"`
	Password string `json:",optional"`
}

// SeedConfig 演示账号配置。
type SeedConfig struct {
	// EnableDemo 是否创建/保留演示账号，默认 true。
	EnableDemo   bool   `json:",default=true"`
	DemoUsername string `json:",optional"`
	DemoPassword string `json:",optional"`
	// DemoBalanceCents 演示账号初始余额（分），默认 20000（¥200）。
	DemoBalanceCents int64 `json:",optional"`
}

// Normalize 补齐默认值并做基本校验；由 main 在加载配置后调用。
func (c *Config) Normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = "cloudgame-control"
	}
	c.ListenOn = strings.TrimSpace(c.ListenOn)
	if c.ListenOn == "" {
		c.ListenOn = "0.0.0.0:8090"
	}

	c.DB.Path = strings.TrimSpace(c.DB.Path)
	if c.DB.Path == "" {
		c.DB.Path = "data/control.db"
	}

	c.Auth.Secret = strings.TrimSpace(c.Auth.Secret)
	if c.Auth.Secret == "" {
		// 开发默认值，便于开箱即用；生产环境必须在配置里替换。
		c.Auth.Secret = "dev-control-jwt-secret"
	}
	if c.Auth.ExpireSeconds <= 0 {
		c.Auth.ExpireSeconds = 7 * 24 * 3600
	}

	c.Signaling.BaseURL = strings.TrimSpace(c.Signaling.BaseURL)
	if c.Signaling.BaseURL == "" {
		c.Signaling.BaseURL = "ws://127.0.0.1:8443/ws"
	}
	if !strings.HasPrefix(c.Signaling.BaseURL, "ws://") && !strings.HasPrefix(c.Signaling.BaseURL, "wss://") {
		return fmt.Errorf("Signaling.BaseURL 必须以 ws:// 或 wss:// 开头，当前为 %q", c.Signaling.BaseURL)
	}

	c.Stream.Secret = strings.TrimSpace(c.Stream.Secret)
	if c.Stream.Secret == "" {
		c.Stream.Secret = "dev-stream-secret"
	}
	if c.Stream.PreAuthorizeMinutes <= 0 {
		c.Stream.PreAuthorizeMinutes = 30
	}
	if c.Stream.PreAuthorizeMinutes < 5 {
		return errors.New("Stream.PreAuthorizeMinutes 不能小于 5 分钟")
	}
	if c.Stream.TokenTTLSeconds <= 0 {
		c.Stream.TokenTTLSeconds = 2 * 3600
	}
	if c.Stream.TokenTTLSeconds < 600 {
		return errors.New("Stream.TokenTTLSeconds 不能小于 600 秒")
	}

	// 节点代理令牌默认值同样只用于开发，生产环境必须替换。
	c.NodeAgent.Token = strings.TrimSpace(c.NodeAgent.Token)
	if c.NodeAgent.Token == "" {
		c.NodeAgent.Token = "dev-node-token"
	}
	c.NodeAgent.ImageID = strings.TrimSpace(c.NodeAgent.ImageID)
	if c.NodeAgent.ImageID == "" {
		c.NodeAgent.ImageID = "win11-base"
	}
	if c.NodeAgent.TimeoutMs <= 0 {
		c.NodeAgent.TimeoutMs = 5000
	}
	if c.NodeAgent.PollIntervalMs <= 0 {
		c.NodeAgent.PollIntervalMs = 2000
	}
	// 轮询间隔过小会把节点打满，这里兜底 200ms。
	if c.NodeAgent.PollIntervalMs < 200 {
		c.NodeAgent.PollIntervalMs = 200
	}
	if c.NodeAgent.ReadyTimeoutSeconds <= 0 {
		c.NodeAgent.ReadyTimeoutSeconds = 90
	}

	c.WebPlayer.Dir = strings.TrimSpace(c.WebPlayer.Dir)
	if c.WebPlayer.Dir == "" {
		c.WebPlayer.Dir = "cloudgame/web-player"
	}

	// 管理后台开发服务器默认端口，空列表时兜底。
	origins := make([]string, 0, len(c.CORS.AllowedOrigins))
	for _, o := range c.CORS.AllowedOrigins {
		if o = strings.TrimSpace(o); o != "" {
			origins = append(origins, o)
		}
	}
	if len(origins) == 0 {
		origins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}
	}
	c.CORS.AllowedOrigins = origins

	// 空 IceServer 没有意义，直接丢弃，避免下发空对象让播放端解析失败。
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
	if len(servers) == 0 {
		servers = []IceServer{{URLs: []string{"stun:stun.l.google.com:19302"}}}
	}
	c.IceServers = servers

	c.BootstrapAdmin.Username = strings.TrimSpace(c.BootstrapAdmin.Username)
	if c.BootstrapAdmin.Username == "" {
		c.BootstrapAdmin.Username = "admin"
	}
	if strings.TrimSpace(c.BootstrapAdmin.Password) == "" {
		c.BootstrapAdmin.Password = "admin123"
	}

	if strings.TrimSpace(c.Seed.DemoUsername) == "" {
		c.Seed.DemoUsername = "demo"
	}
	if strings.TrimSpace(c.Seed.DemoPassword) == "" {
		c.Seed.DemoPassword = "demo123"
	}
	if c.Seed.DemoBalanceCents <= 0 {
		c.Seed.DemoBalanceCents = 20000
	}

	if strings.TrimSpace(c.Log.Mode) == "" {
		c.Log.Mode = "console"
	}
	return nil
}

// AllowedOriginSet 返回允许跨域来源的集合，便于中间件 O(1) 判断。
func (c Config) AllowedOriginSet() map[string]struct{} {
	set := make(map[string]struct{}, len(c.CORS.AllowedOrigins))
	for _, o := range c.CORS.AllowedOrigins {
		set[o] = struct{}{}
	}
	return set
}
