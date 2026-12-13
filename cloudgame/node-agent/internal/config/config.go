// Package config 定义 Windows 节点代理（node-agent）的配置结构与默认值。
//
// 磁盘布局与字段设计对齐 cloudgame/docs/node-runtime.md：
//
//	<VMRoot>/images/<imageId>/system.vhdx          L0 系统盘（只读）
//	<VMRoot>/images/<imageId>/games/<gameId>.vhdx  L1 游戏盘（差分，只读）
//	<VMRoot>/sessions/<vmName>/disk.vhdx           L2 会话盘（差分，可写）
//	<VMRoot>/pool.json                             池状态（node-agent 单写）
//
// 配置由 go-zero 的 conf 包加载（YAML + json tag）。缺省值统一在 Normalize 中补齐；
// 必须由运维明确的路径会在校验阶段给出中文错误。
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/zeromicro/go-zero/core/logx"
)

// PoolConfig 一个预热池：按 (imageId, gameId) 维护 PrewarmCount 台 ready 虚拟机。
type PoolConfig struct {
	// ImageID 镜像标识，对应 images/<imageId> 目录。
	ImageID string `json:",optional"`
	// GameID 游戏标识，对应 images/<imageId>/games/<gameId>.vhdx。
	GameID string `json:",optional"`
	// PrewarmCount 该池的预热水位；0 表示不预热（按需现场创建）。
	PrewarmCount int `json:",optional"`
}

// Config node-agent 配置，对应 etc/node-agent.yaml。
type Config struct {
	// Name 服务名，仅用于日志与健康检查。
	Name string `json:",optional"`
	// ListenOn HTTP 管理接口监听地址，默认 0.0.0.0:8091。
	ListenOn string `json:",optional"`
	// NodeID 节点唯一标识，控制面用它定位节点，同时参与虚拟机名前缀。
	NodeID string `json:",optional"`
	// NodeName 节点展示名。
	NodeName string `json:",optional"`
	// VMRoot 节点数据根目录，默认 C:\cg。
	VMRoot string `json:",optional"`
	// ImagesRoot 镜像根目录，默认 <VMRoot>\images。
	ImagesRoot string `json:",optional"`
	// SessionsRoot 会话盘根目录，默认 <VMRoot>\sessions。
	SessionsRoot string `json:",optional"`
	// PoolStatePath 池状态文件，默认 <VMRoot>\pool.json；同目录会生成 .lock 文件。
	PoolStatePath string `json:",optional"`
	// GoldenImage 兼容旧配置：当默认镜像的 system.vhdx 不存在时，用它作为 L0 父盘。
	GoldenImage string `json:",optional"`
	// ImageID 默认镜像标识，默认 win11-base。
	ImageID string `json:",optional"`
	// GameID 默认游戏标识，默认 default。
	GameID string `json:",optional"`
	// Pools 预热池列表；为空时用 (ImageID, GameID, PrewarmCount) 生成一个默认池。
	Pools []PoolConfig `json:",optional"`
	// PrewarmCount 默认预热水位，默认 2；显式 0 表示不预热（配合 Pools 使用）。
	PrewarmCount *int `json:",optional"`
	// MaxVMs 本机虚拟机上限（含预热、占用、重置、异常实例），默认 8。
	MaxVMs int `json:",optional"`
	// SwitchName 虚拟机接入的 Hyper-V 虚拟交换机，默认 Default Switch。
	SwitchName string `json:",optional"`
	// CPUs 每台虚拟机的虚拟处理器数量，默认 8。
	CPUs int `json:",optional"`
	// MemoryMB 每台虚拟机固定内存（MB），默认 16384；GPU-P 必须关闭动态内存。
	MemoryMB int `json:",optional"`
	// EnableGpuPartition 是否挂载 GPU-P 分区适配器；缺省 true（本 agent 的主场景是 GPU-P）。
	EnableGpuPartition *bool `json:",optional"`
	// AutoCreateGameDisk L1 不存在时是否自动 New-VHD 差分创建，默认 true。
	AutoCreateGameDisk *bool `json:",optional"`
	// ReconcileSeconds 预热补池对账间隔，默认 2 秒。
	ReconcileSeconds int `json:",optional"`
	// HealthCheckSeconds 实际 VM 心跳巡检间隔，默认 15 秒。
	HealthCheckSeconds int `json:",optional"`
	// MaxConcurrentCreates 同时创建（含开机等待）的虚拟机数量上限，默认 2。
	MaxConcurrentCreates int `json:",optional"`
	// BootTimeoutSeconds 开机等待 Integration Services Heartbeat 的超时，默认 120 秒。
	BootTimeoutSeconds int `json:",optional"`
	// SoftResetTimeoutSeconds 软重置命令超时，默认 30 秒（目标 <3s）。
	SoftResetTimeoutSeconds int `json:",optional"`
	// SoftResetAllUserTemp 软重置时是否给 guest 脚本加 -AllUserTemp（清理所有用户临时目录），默认 true。
	SoftResetAllUserTemp *bool `json:",optional"`
	// HardResetEvery 每 N 局做一次硬重置，默认 20（建议 10-20）。
	HardResetEvery int `json:",optional"`
	// HardResetSessionSeconds 单局超过该秒数时释放直接走硬重置，默认 7200。
	HardResetSessionSeconds int `json:",optional"`
	// ColdStartEstimateSeconds 现场创建时返回给控制面的预计等待秒数，默认 40。
	ColdStartEstimateSeconds int `json:",optional"`
	// GuestUser PowerShell Direct 使用的 guest 管理员账号；未配置时释放自动退化为硬重置。
	GuestUser string `json:",optional"`
	// GuestPassword guest 密码；生产建议用 GuestCredentialFile 或环境变量展开。
	GuestPassword string `json:",optional"`
	// GuestCredentialFile guest 凭据 JSON 文件（{"username":"...","password":"..."}），优先于 GuestUser/GuestPassword。
	GuestCredentialFile string `json:",optional"`
	// ResetScriptPath guest 内软重置脚本路径，默认 C:\cg\reset-session.ps1。
	ResetScriptPath string `json:",optional"`
	// AgentExe guest 内 cg-agent 可执行文件路径，默认 C:\cg\agent\cg-agent.exe。
	// 这是 guest 侧路径，不做本机路径规整，避免交叉编译/测试时被转成宿主路径。
	AgentExe string `json:",optional"`
	// LaunchTimeoutSeconds 通过 PowerShell Direct 在 guest 内启动 cg-agent 的超时，默认 15 秒。
	LaunchTimeoutSeconds int `json:",optional"`
	// ControlURL 控制面地址，例如 http://10.0.0.5:8090；为空则关闭心跳上报。
	ControlURL string `json:",optional"`
	// Token 该节点独立令牌：调控制面心跳接口时携带 Bearer，每台节点必须不同，
	// 并与管理端节点 agentToken 一致；为空关闭心跳鉴权会失败。
	Token string `json:",optional"`
	// TaskEnabled 是否轮询控制面部署任务（reset/reinstall/update），默认 true。
	// 只有 ControlURL 与 Token 都非空时才真正启动轮询，否则记录日志后关闭。
	TaskEnabled *bool `json:",optional"`
	// TaskPollSeconds 部署任务空闲轮询间隔秒数，默认 5；领取失败时按 5s→30s 退避。
	TaskPollSeconds int `json:",optional"`
	// APIToken 入站管理接口共享令牌（控制面调用时携带，对应 control 的 NodeAgent.Token）；
	// 非空时 /api/* 需要 Authorization: Bearer <token>。与节点 Token 是两枚不同的令牌。
	APIToken string `json:",optional"`
	// PowerShellPath PowerShell 可执行文件路径，默认 powershell.exe。
	PowerShellPath string `json:",optional"`
	// HeartbeatSeconds 向控制面上报心跳的间隔，默认 10 秒。
	HeartbeatSeconds int `json:",optional"`
	// CommandTimeoutSeconds 单条 PowerShell 命令的超时时间，默认 300 秒。
	CommandTimeoutSeconds int `json:",optional"`
	// VMPrefix 虚拟机名前缀，默认 cg；同一宿主机上必须唯一。
	VMPrefix string `json:",optional"`
	// Log 日志配置，复用 go-zero logx。
	Log logx.LogConf `json:",optional"`
}

// Normalize 补齐默认值并做基本校验；由 main 在加载配置后调用。
func (c *Config) Normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		c.Name = "cloudgame-node-agent"
	}
	c.ListenOn = firstNonEmpty(c.ListenOn, "127.0.0.1:8091")
	if err := validateListenOn(c.ListenOn); err != nil {
		return err
	}
	c.NodeID = firstNonEmpty(c.NodeID, "node-1")
	c.NodeName = firstNonEmpty(c.NodeName, c.NodeID)

	var err error
	c.VMRoot, err = normalizeAbsPath("VMRoot", c.VMRoot, `C:\cg`)
	if err != nil {
		return err
	}
	c.ImagesRoot, err = normalizeAbsPath("ImagesRoot", c.ImagesRoot, filepath.Join(c.VMRoot, "images"))
	if err != nil {
		return err
	}
	c.SessionsRoot, err = normalizeAbsPath("SessionsRoot", c.SessionsRoot, filepath.Join(c.VMRoot, "sessions"))
	if err != nil {
		return err
	}
	c.PoolStatePath, err = normalizeAbsPath("PoolStatePath", c.PoolStatePath, filepath.Join(c.VMRoot, "pool.json"))
	if err != nil {
		return err
	}
	if c.GoldenImage != "" {
		c.GoldenImage, err = normalizeAbsPath("GoldenImage", c.GoldenImage, "")
		if err != nil {
			return err
		}
	}

	c.ImageID = firstNonEmpty(c.ImageID, "win11-base")
	if !validID(c.ImageID) {
		return fmt.Errorf("配置项 ImageID 只能包含字母、数字、点、下划线和连字符，且不能是 . 或 ..，当前为 %q", c.ImageID)
	}
	c.GameID = firstNonEmpty(c.GameID, "default")
	if !validID(c.GameID) {
		return fmt.Errorf("配置项 GameID 只能包含字母、数字、点、下划线和连字符，且不能是 . 或 ..，当前为 %q", c.GameID)
	}

	if c.MaxVMs == 0 {
		c.MaxVMs = 8
	}
	if c.MaxVMs < 1 || c.MaxVMs > 128 {
		return fmt.Errorf("配置项 MaxVMs 必须在 1-128 之间，当前为 %d", c.MaxVMs)
	}
	if c.PrewarmCount == nil {
		v := 2
		c.PrewarmCount = &v
	}
	if *c.PrewarmCount < 0 {
		return fmt.Errorf("配置项 PrewarmCount 不能为负数，当前为 %d", *c.PrewarmCount)
	}
	if *c.PrewarmCount > c.MaxVMs {
		return fmt.Errorf("配置项 PrewarmCount（%d）不能大于 MaxVMs（%d）", *c.PrewarmCount, c.MaxVMs)
	}

	switch {
	case len(c.Pools) == 0:
		c.Pools = []PoolConfig{{ImageID: c.ImageID, GameID: c.GameID, PrewarmCount: *c.PrewarmCount}}
	default:
		seen := make(map[string]struct{}, len(c.Pools))
		totalPrewarm := 0
		for i := range c.Pools {
			p := &c.Pools[i]
			p.ImageID = firstNonEmpty(p.ImageID, c.ImageID)
			p.GameID = firstNonEmpty(p.GameID, c.GameID)
			if !validID(p.ImageID) {
				return fmt.Errorf("Pools[%d].ImageID 非法：%q", i, p.ImageID)
			}
			if !validID(p.GameID) {
				return fmt.Errorf("Pools[%d].GameID 非法：%q", i, p.GameID)
			}
			if p.PrewarmCount < 0 {
				return fmt.Errorf("Pools[%d].PrewarmCount 不能为负数", i)
			}
			key := p.ImageID + "\x00" + p.GameID
			if _, ok := seen[key]; ok {
				return fmt.Errorf("Pools 中存在重复的 image/game：%s/%s", p.ImageID, p.GameID)
			}
			seen[key] = struct{}{}
			totalPrewarm += p.PrewarmCount
		}
		if totalPrewarm > c.MaxVMs {
			return fmt.Errorf("所有预热池 PrewarmCount 之和（%d）不能大于 MaxVMs（%d）", totalPrewarm, c.MaxVMs)
		}
	}

	// PowerShell 与 Hyper-V 相关默认值。
	c.PowerShellPath = firstNonEmpty(c.PowerShellPath, "powershell.exe")
	c.SwitchName = firstNonEmpty(c.SwitchName, "Default Switch")
	c.VMPrefix = firstNonEmpty(c.VMPrefix, "cg")
	if !validID(c.VMPrefix) {
		return fmt.Errorf("配置项 VMPrefix 只能包含字母、数字、点、下划线和连字符，且不能是 . 或 ..，当前为 %q", c.VMPrefix)
	}
	if c.CPUs == 0 {
		c.CPUs = 8
	}
	if c.CPUs < 1 || c.CPUs > 128 {
		return fmt.Errorf("配置项 CPUs 必须在 1-128 之间，当前为 %d", c.CPUs)
	}
	if c.MemoryMB == 0 {
		c.MemoryMB = 16384
	}
	if c.MemoryMB < 512 {
		return fmt.Errorf("配置项 MemoryMB 不能小于 512，当前为 %d", c.MemoryMB)
	}
	if c.EnableGpuPartition == nil {
		v := true
		c.EnableGpuPartition = &v
	}
	if c.AutoCreateGameDisk == nil {
		v := true
		c.AutoCreateGameDisk = &v
	}

	if c.ReconcileSeconds == 0 {
		c.ReconcileSeconds = 2
	}
	if c.ReconcileSeconds < 1 || c.ReconcileSeconds > 60 {
		return fmt.Errorf("配置项 ReconcileSeconds 必须在 1-60 之间，当前为 %d", c.ReconcileSeconds)
	}
	if c.HealthCheckSeconds == 0 {
		c.HealthCheckSeconds = 15
	}
	if c.HealthCheckSeconds < 5 || c.HealthCheckSeconds > 300 {
		return fmt.Errorf("配置项 HealthCheckSeconds 必须在 5-300 之间，当前为 %d", c.HealthCheckSeconds)
	}
	if c.MaxConcurrentCreates == 0 {
		c.MaxConcurrentCreates = 2
	}
	if c.MaxConcurrentCreates < 1 || c.MaxConcurrentCreates > 4 {
		return fmt.Errorf("配置项 MaxConcurrentCreates 必须在 1-4 之间，当前为 %d", c.MaxConcurrentCreates)
	}
	if c.BootTimeoutSeconds == 0 {
		c.BootTimeoutSeconds = 120
	}
	if c.BootTimeoutSeconds < 30 || c.BootTimeoutSeconds > 600 {
		return fmt.Errorf("配置项 BootTimeoutSeconds 必须在 30-600 之间，当前为 %d", c.BootTimeoutSeconds)
	}
	if c.CommandTimeoutSeconds == 0 {
		c.CommandTimeoutSeconds = 300
	}
	if c.CommandTimeoutSeconds < 10 || c.CommandTimeoutSeconds > 3600 {
		return fmt.Errorf("配置项 CommandTimeoutSeconds 必须在 10-3600 之间，当前为 %d", c.CommandTimeoutSeconds)
	}
	if c.SoftResetTimeoutSeconds == 0 {
		c.SoftResetTimeoutSeconds = 30
	}
	if c.SoftResetTimeoutSeconds < 5 || c.SoftResetTimeoutSeconds > 300 {
		return fmt.Errorf("配置项 SoftResetTimeoutSeconds 必须在 5-300 之间，当前为 %d", c.SoftResetTimeoutSeconds)
	}
	if c.SoftResetAllUserTemp == nil {
		v := true
		c.SoftResetAllUserTemp = &v
	}
	if c.HardResetEvery == 0 {
		c.HardResetEvery = 20
	}
	if c.HardResetEvery < 1 || c.HardResetEvery > 1000 {
		return fmt.Errorf("配置项 HardResetEvery 必须在 1-1000 之间，当前为 %d", c.HardResetEvery)
	}
	if c.HardResetSessionSeconds == 0 {
		c.HardResetSessionSeconds = 7200
	}
	if c.HardResetSessionSeconds < 600 {
		return fmt.Errorf("配置项 HardResetSessionSeconds 不能小于 600，当前为 %d", c.HardResetSessionSeconds)
	}
	if c.ColdStartEstimateSeconds == 0 {
		c.ColdStartEstimateSeconds = 40
	}
	if c.ColdStartEstimateSeconds < 10 || c.ColdStartEstimateSeconds > 300 {
		return fmt.Errorf("配置项 ColdStartEstimateSeconds 必须在 10-300 之间，当前为 %d", c.ColdStartEstimateSeconds)
	}
	if c.HeartbeatSeconds == 0 {
		c.HeartbeatSeconds = 10
	}
	if c.HeartbeatSeconds < 5 || c.HeartbeatSeconds > 300 {
		return fmt.Errorf("配置项 HeartbeatSeconds 必须在 5-300 之间，当前为 %d", c.HeartbeatSeconds)
	}
	if c.TaskEnabled == nil {
		v := true
		c.TaskEnabled = &v
	}
	if c.TaskPollSeconds == 0 {
		c.TaskPollSeconds = 5
	}
	if c.TaskPollSeconds < 1 || c.TaskPollSeconds > 300 {
		return fmt.Errorf("配置项 TaskPollSeconds 必须在 1-300 之间，当前为 %d", c.TaskPollSeconds)
	}

	c.ControlURL = strings.TrimSpace(c.ControlURL)
	if c.ControlURL != "" {
		u, parseErr := url.Parse(c.ControlURL)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("配置项 ControlURL 必须是 http(s)://host:port 形式，当前为 %q", c.ControlURL)
		}
		c.ControlURL = strings.TrimRight(c.ControlURL, "/")
	}
	c.Token = strings.TrimSpace(c.Token)
	c.APIToken = strings.TrimSpace(c.APIToken)
	// 安全默认：监听非回环地址时必须显式设置 APIToken，避免管理接口裸奔。
	if c.APIToken == "" && !isLoopbackListen(c.ListenOn) {
		return fmt.Errorf("ListenOn=%q 不是回环地址，必须设置 APIToken 才能启动", c.ListenOn)
	}

	c.ResetScriptPath = firstNonEmpty(c.ResetScriptPath, `C:\cg\reset-session.ps1`)
	c.AgentExe = firstNonEmpty(c.AgentExe, `C:\cg\agent\cg-agent.exe`)
	if strings.ContainsAny(c.AgentExe, "\r\n\x00") {
		return fmt.Errorf("配置项 AgentExe 不能包含换行或空字符，当前为 %q", c.AgentExe)
	}
	if !strings.HasSuffix(strings.ToLower(c.AgentExe), ".exe") {
		return fmt.Errorf("配置项 AgentExe 必须是 .exe 路径（guest 内路径），当前为 %q", c.AgentExe)
	}
	if !isGuestAbsPath(c.AgentExe) {
		return fmt.Errorf("配置项 AgentExe 必须是 guest 内绝对路径（例如 C:\\cg\\agent\\cg-agent.exe），当前为 %q", c.AgentExe)
	}
	if c.LaunchTimeoutSeconds == 0 {
		c.LaunchTimeoutSeconds = 15
	}
	if c.LaunchTimeoutSeconds < 5 || c.LaunchTimeoutSeconds > 300 {
		return fmt.Errorf("配置项 LaunchTimeoutSeconds 必须在 5-300 之间，当前为 %d", c.LaunchTimeoutSeconds)
	}
	c.GuestUser = strings.TrimSpace(c.GuestUser)
	if c.GuestCredentialFile != "" {
		c.GuestCredentialFile, err = normalizeAbsPath("GuestCredentialFile", c.GuestCredentialFile, "")
		if err != nil {
			return err
		}
	} else if (c.GuestUser == "") != (c.GuestPassword == "") {
		return errors.New("GuestUser 与 GuestPassword 必须同时配置；也可以改用 GuestCredentialFile")
	}
	return nil
}

// GuestCredential 返回 PowerShell Direct 使用的 guest 凭据；未配置时返回空字符串。
// 凭据文件优先于配置项，便于用 ACL 限制明文文件访问权限。
func (c *Config) GuestCredential() (username, password string, err error) {
	if c.GuestCredentialFile == "" {
		return c.GuestUser, c.GuestPassword, nil
	}
	data, readErr := os.ReadFile(c.GuestCredentialFile)
	if readErr != nil {
		return "", "", fmt.Errorf("读取 guest 凭据文件失败（%s）：%w", c.GuestCredentialFile, readErr)
	}
	var f struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if jsonErr := json.Unmarshal(data, &f); jsonErr != nil {
		return "", "", fmt.Errorf("guest 凭据文件不是合法 JSON（%s）：%w", c.GuestCredentialFile, jsonErr)
	}
	f.Username = strings.TrimSpace(f.Username)
	if f.Username == "" || f.Password == "" {
		return "", "", fmt.Errorf("guest 凭据文件缺少 username 或 password：%s", c.GuestCredentialFile)
	}
	return f.Username, f.Password, nil
}

// GuestCredentialConfigured 是否配置了 soft reset 所需的 guest 凭据。
func (c *Config) GuestCredentialConfigured() bool {
	return c.GuestCredentialFile != "" || (c.GuestUser != "" && c.GuestPassword != "")
}

// normalizeAbsPath 去空白并转成绝对路径；defaultValue 非空时作为缺省值。
// Windows 服务的当前目录是 System32，统一转绝对路径避免“配置在哪、文件在哪”不一致。
func normalizeAbsPath(name, value, defaultValue string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		value = defaultValue
	}
	if value == "" {
		return "", nil
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return "", fmt.Errorf("配置项 %s 不是合法路径（%q）：%w", name, value, err)
	}
	return filepath.Clean(abs), nil
}

func firstNonEmpty(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value != "" {
		return value
	}
	return fallback
}

// validID 校验镜像/游戏/前缀标识，禁止路径分隔符与 ..，避免越出根目录。
func validID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

// isGuestAbsPath 判断 guest 内路径是否为绝对路径（盘符或 UNC）。
// 这里不能用 filepath.IsAbs：它是宿主平台语义，交叉编译/测试时会把 C:\ 当成相对路径。
func isGuestAbsPath(p string) bool {
	if strings.HasPrefix(p, `\\`) {
		return true
	}
	if len(p) < 3 || p[1] != ':' {
		return false
	}
	drive := p[0]
	if !(drive >= 'a' && drive <= 'z') && !(drive >= 'A' && drive <= 'Z') {
		return false
	}
	return p[2] == '\\' || p[2] == '/'
}

// isLoopbackListen 判断监听地址是否只绑定本机回环，用于决定是否允许空 APIToken。
func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// validateListenOn 校验监听地址必须是 host:port 且端口合法。
// 提前失败好于 ListenAndServe 时才报 "missing port in address"。
func validateListenOn(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("配置项 ListenOn 必须是 host:port 形式（例如 0.0.0.0:8091），当前为 %q", addr)
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || portNum < 1 || portNum > 65535 {
		return fmt.Errorf("配置项 ListenOn 端口必须在 1-65535 之间，当前为 %q", addr)
	}
	if strings.ContainsAny(host, " \t\r\n") {
		return fmt.Errorf("配置项 ListenOn 主机非法，当前为 %q", addr)
	}
	return nil
}
