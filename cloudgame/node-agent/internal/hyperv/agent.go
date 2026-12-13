package hyperv

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// LaunchRequest 通过 PowerShell Direct 在 guest 内启动 cg-agent 的参数。
// 字段与控制面 docs/integration.md §2 的 launch 请求体一一对应。
type LaunchRequest struct {
	// VMName 虚拟机名。
	VMName string
	// AgentExe guest 内 cg-agent 可执行文件路径，例如 C:\cg\agent\cg-agent.exe。
	AgentExe string
	// SessionNo 会话号，作为 --session 传入并用于幂等判断。
	SessionNo string
	// SignalingURL 信令地址，ws:// 或 wss://。
	SignalingURL string
	// Token 会话级 agent 令牌。
	Token string
	// Width / Height 编码分辨率。
	Width  int
	Height int
	// FPS 目标帧率。
	FPS int
	// BitrateKbps 目标码率（kbps）。
	BitrateKbps int
	// Force true 表示先结束 guest 内已有的 cg-agent 进程再启动。
	Force bool
	// GuestUser / GuestPassword PowerShell Direct 凭据。
	GuestUser     string
	GuestPassword string
}

// LaunchResult 启动结果；Already=true 表示同一个 sessionNo 的进程已在运行。
type LaunchResult struct {
	// SessionNo 会话号。
	SessionNo string
	// PID guest 内 cg-agent 进程号。
	PID int
	// Already true 表示未重复拉起，返回的是已有进程。
	Already bool
}

// AgentLauncher 在 guest 内启动 cg-agent；*Client 实现该接口，测试可注入假实现。
type AgentLauncher interface {
	LaunchAgent(ctx context.Context, req LaunchRequest) (LaunchResult, error)
}

// LaunchAgent 通过 PowerShell Direct 在 guest 内启动 cg-agent。
// 幂等：guest 内已有命令行含相同 --session 的 cg-agent 时返回 Already=true；
// force=true 时先 Stop-Process 结束已有进程再启动。
func (c *Client) LaunchAgent(ctx context.Context, req LaunchRequest) (LaunchResult, error) {
	if err := validateLaunchRequest(req); err != nil {
		return LaunchResult{}, err
	}
	out, err := c.run(ctx, "在虚拟机 "+req.VMName+" 内启动 cg-agent", scriptLaunchAgent(req))
	if err != nil {
		return LaunchResult{}, err
	}
	result, err := parseLaunchOutput(out)
	if err != nil {
		return LaunchResult{}, err
	}
	result.SessionNo = req.SessionNo
	return result, nil
}

// validateLaunchRequest 做防御性校验；用户输入的业务校验在 API 层完成并返回 400。
func validateLaunchRequest(req LaunchRequest) error {
	if strings.TrimSpace(req.VMName) == "" {
		return errors.New("启动 cg-agent 时虚拟机名称不能为空")
	}
	if strings.TrimSpace(req.AgentExe) == "" {
		return errors.New("启动 cg-agent 时 guest 内可执行文件路径不能为空")
	}
	if strings.TrimSpace(req.SessionNo) == "" || strings.TrimSpace(req.SignalingURL) == "" || strings.TrimSpace(req.Token) == "" {
		return errors.New("启动 cg-agent 缺少 sessionNo/signalingUrl/token")
	}
	if strings.TrimSpace(req.GuestUser) == "" || req.GuestPassword == "" {
		return errors.New("未配置 guest 凭据，无法通过 PowerShell Direct 启动 cg-agent")
	}
	return nil
}

// parseLaunchOutput 解析 guest 返回的 started|<pid> / already|<pid> 行。
func parseLaunchOutput(out string) (LaunchResult, error) {
	var result LaunchResult
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		kind, pidText, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		kind = strings.TrimSpace(kind)
		if kind != "started" && kind != "already" {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(pidText))
		if err != nil || pid <= 0 {
			return LaunchResult{}, fmt.Errorf("无法解析 cg-agent 进程号：%q", strings.TrimSpace(pidText))
		}
		result.PID = pid
		result.Already = kind == "already"
	}
	if result.PID == 0 {
		return LaunchResult{}, fmt.Errorf("无法识别 cg-agent 启动结果：%q", out)
	}
	return result, nil
}
