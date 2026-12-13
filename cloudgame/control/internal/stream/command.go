package stream

import (
	"fmt"
	"strings"
)

// 画质档位名，与 docs/vrtc-design.md 的档位表对应（当前控制面只开放前四档）。
const (
	Tier720p60  = "720p60"
	Tier1080p60 = "1080p60"
	Tier2K60    = "2k60"
	Tier2K144   = "2k144"
	Tier4K60    = "4k60"
	Tier4K144   = "4k144"
)

// DefaultTier 创建会话未指定画质时使用的档位。
const DefaultTier = Tier1080p60

// Tier 画质档位：分辨率、帧率与目标码率；用于校验请求并生成 agent 启动参数。
type Tier struct {
	Name        string
	Width       int
	Height      int
	FPS         int
	BitrateKbps int
}

var tiers = map[string]Tier{
	Tier720p60:  {Name: Tier720p60, Width: 1280, Height: 720, FPS: 60, BitrateKbps: 8000},
	Tier1080p60: {Name: Tier1080p60, Width: 1920, Height: 1080, FPS: 60, BitrateKbps: 15000},
	Tier2K60:    {Name: Tier2K60, Width: 2560, Height: 1440, FPS: 60, BitrateKbps: 20000},
	Tier2K144:   {Name: Tier2K144, Width: 2560, Height: 1440, FPS: 144, BitrateKbps: 30000},
	Tier4K60:    {Name: Tier4K60, Width: 3840, Height: 2160, FPS: 60, BitrateKbps: 40000},
	Tier4K144:   {Name: Tier4K144, Width: 3840, Height: 2160, FPS: 144, BitrateKbps: 80000},
}

// ResolveTier 解析画质档位名；空字符串返回默认 1080p60，未知档位返回 false。
func ResolveTier(name string) (Tier, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		key = DefaultTier
	}
	t, ok := tiers[key]
	return t, ok
}

// Tiers 返回全部可选档位，供文档/调试接口展示。
func Tiers() []Tier {
	return []Tier{tiers[Tier720p60], tiers[Tier1080p60], tiers[Tier2K60], tiers[Tier2K144], tiers[Tier4K60], tiers[Tier4K144]}
}

// AgentCommand 生成管理端在 Windows 节点上拉起实例 agent 的命令行。
// 格式固定为 docs/control-api.md 第 5 节给出的示例，参数顺序保持一致，方便复制粘贴。
func AgentCommand(signalingWS, sessionNo, token string, tier Tier) string {
	return fmt.Sprintf(
		"cg-agent.exe --signaling %s --session %s --token %s --width %d --height %d --fps %d --bitrate %d",
		signalingWS, sessionNo, token, tier.Width, tier.Height, tier.FPS, tier.BitrateKbps,
	)
}
