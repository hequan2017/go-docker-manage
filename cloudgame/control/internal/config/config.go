// Package config 定义云游戏控制面的配置结构与默认值。
//
// 配置文件由 go-zero 的 conf 包加载（YAML + json tag），因此所有字段都标注了
// optional / default，避免缺省字段导致启动失败；真正的补全与校验在 Normalize 中完成。
package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/zeromicro/go-zero/core/logx"
)

// 仓库内置的开发默认密钥；CG_ENV=production 时出现任意一个都拒绝启动（P0-1/P0-2）。
const (
	DefaultJWTSecret    = "dev-control-jwt-secret"
	DefaultStreamSecret = "dev-stream-secret"
	DefaultNodeToken    = "dev-node-token"
)

// 密钥注入与运行环境相关环境变量；生产部署用它们覆盖配置文件里的默认值。
const (
	EnvJWTSecret    = "CG_JWT_SECRET"
	EnvStreamSecret = "CG_STREAM_SECRET"
	EnvNodeToken    = "CG_NODE_TOKEN"
	EnvName         = "CG_ENV"
	EnvProduction   = "production"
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
	// Wallet 钱包相关开关。
	Wallet WalletConfig `json:",optional"`
	// MaxSessionsPerUser 单个用户同时可存在的未结算会话上限（creating/running/arrears），默认 2。
	MaxSessionsPerUser int `json:",optional"`
	// NodeAgent 节点代理配置（全局兜底令牌 + 虚拟机池调用参数）。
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

// WalletConfig 钱包配置。
type WalletConfig struct {
	// DemoRecharge 是否开放演示充值接口 POST /api/wallet/recharge。
	// 默认 false（生产必须关闭），本地开发在 control.yaml 里显式置 true。
	DemoRecharge bool `json:",optional"`
}

// NodeAgentConfig 节点代理配置。
type NodeAgentConfig struct {
	// Token 控制面调用 node-agent 管理接口时携带的共享令牌（请求头 X-Node-Token），
	// 同时是节点未配置独立 agentToken 时的开发兜底。默认 dev-node-token，生产必须替换。
	// 每节点独立令牌存 Node.AgentTokenHash，不保存在配置里。
	Token string `json:",optional"`
	// Enabled 是否在创建会话时向节点 node-agent 申请预热虚拟机。
	// 默认 false，保持“创建即 running”的旧行为（便于本地 e2e 与无节点环境）。
	Enabled bool `json:",optional"`
	// LaunchAgent 分配虚拟机成功后是否自动调用 node-agent，在 guest 内拉起 cg-agent。
	// 默认 true，但仅在 Enabled=true 时生效；关闭后保持管理端手动复制 agent 命令的方式。
	// 用指针区分“未配置”（默认 true）与显式 false。
	LaunchAgent *bool `json:",optional"`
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
		c.Auth.Secret = DefaultJWTSecret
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
		c.Stream.Secret = DefaultStreamSecret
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
		c.NodeAgent.Token = DefaultNodeToken
	}
	c.NodeAgent.ImageID = strings.TrimSpace(c.NodeAgent.ImageID)
	if c.NodeAgent.ImageID == "" {
		c.NodeAgent.ImageID = "win11-base"
	}
	if c.NodeAgent.LaunchAgent == nil {
		on := true
		c.NodeAgent.LaunchAgent = &on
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

	// 每用户未结算会话上限，默认 2；上限过小会挡住正常用户，过大等于没有限制。
	if c.MaxSessionsPerUser <= 0 {
		c.MaxSessionsPerUser = 2
	}
	if c.MaxSessionsPerUser > 100 {
		c.MaxSessionsPerUser = 100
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

// ApplyEnvOverrides 用环境变量覆盖共享密钥与 ICE 列表（配置结构不变，只做注入与校验）：
//
//   - CG_JWT_SECRET / CG_STREAM_SECRET / CG_NODE_TOKEN 非空时覆盖配置文件里的同名密钥；
//   - CG_ICE_SERVERS 非空时按 JSON 数组解析并覆盖 IceServers（urls 非空，scheme 只允许
//     stun/turn/turns），空字符串保留 YAML 默认值；非法值返回错误，调用方应直接退出；
//   - CG_ENV=production 时，任意一处仍是仓库默认值即返回错误，调用方应直接退出；
//   - 非生产环境仍在使用默认值时返回告警文案，由 main 打成 WARN。
//
// 该函数必须在 Normalize 之后调用，保证配置文件缺省时也能识别出默认值。
func (c *Config) ApplyEnvOverrides() ([]string, error) {
	if v := strings.TrimSpace(os.Getenv(EnvJWTSecret)); v != "" {
		c.Auth.Secret = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvStreamSecret)); v != "" {
		c.Stream.Secret = v
	}
	if v := strings.TrimSpace(os.Getenv(EnvNodeToken)); v != "" {
		c.NodeAgent.Token = v
	}
	// ICE 列表用 JSON 数组注入，覆盖后创建会话、ticket 与 stream 响应都读取 cfg.IceServers。
	if raw := strings.TrimSpace(os.Getenv(EnvIceServers)); raw != "" {
		servers, err := ParseIceServersEnv(raw)
		if err != nil {
			return nil, err
		}
		c.IceServers = servers
	}

	defaulted := make([]string, 0, 3)
	if c.Auth.Secret == DefaultJWTSecret {
		defaulted = append(defaulted, "Auth.Secret（JWT）")
	}
	if c.Stream.Secret == DefaultStreamSecret {
		defaulted = append(defaulted, "Stream.Secret（串流令牌）")
	}
	if c.NodeAgent.Token == DefaultNodeToken {
		defaulted = append(defaulted, "NodeAgent.Token（节点共享令牌）")
	}
	if len(defaulted) == 0 {
		return nil, nil
	}

	if isProductionEnv(os.Getenv(EnvName)) {
		return nil, fmt.Errorf("生产环境（CG_ENV=production）禁止使用仓库默认密钥：%s；请通过环境变量 %s/%s/%s 或配置文件注入随机密钥后重启",
			strings.Join(defaulted, "、"), EnvJWTSecret, EnvStreamSecret, EnvNodeToken)
	}
	warnings := make([]string, 0, len(defaulted))
	for _, item := range defaulted {
		warnings = append(warnings, fmt.Sprintf("%s 仍在使用仓库默认值，仅限开发环境；生产请设置 CG_ENV=production 并注入随机密钥", item))
	}
	return warnings, nil
}

// isProductionEnv 判断 CG_ENV 是否表示生产环境，兼容 production / prod。
func isProductionEnv(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case EnvProduction, "prod":
		return true
	default:
		return false
	}
}

// LaunchAgentEnabled 是否在分配虚拟机后自动拉起 guest agent；未配置时按默认 true 处理。
func (c NodeAgentConfig) LaunchAgentEnabled() bool {
	return c.LaunchAgent == nil || *c.LaunchAgent
}

// AllowedOriginSet 返回允许跨域来源的集合，便于中间件 O(1) 判断。
func (c Config) AllowedOriginSet() map[string]struct{} {
	set := make(map[string]struct{}, len(c.CORS.AllowedOrigins))
	for _, o := range c.CORS.AllowedOrigins {
		set[o] = struct{}{}
	}
	return set
}
