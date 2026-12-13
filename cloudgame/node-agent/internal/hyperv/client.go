package hyperv

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ClientOptions 构造 PowerShell 后端客户端。
type ClientOptions struct {
	// PowerShellPath powershell.exe 路径，默认 powershell.exe。
	PowerShellPath string
	// CommandTimeout 单条 PowerShell 命令超时，默认 300 秒。
	CommandTimeout time.Duration
	// BootTimeout 等待 Integration Services Heartbeat 的超时，默认 120 秒。
	BootTimeout time.Duration
	// BootPollInterval 开机心跳轮询间隔，默认 2 秒。
	BootPollInterval time.Duration
}

// Client 通过 Runner 执行 PowerShell，实现 Backend。
type Client struct {
	runner      Runner
	timeout     time.Duration
	bootTimeout time.Duration
	bootPoll    time.Duration
}

// New 构造使用真实 powershell.exe 的客户端。
func New(opts ClientOptions) *Client {
	if strings.TrimSpace(opts.PowerShellPath) == "" {
		opts.PowerShellPath = "powershell.exe"
	}
	return NewWithRunner(&PowerShell{Path: opts.PowerShellPath}, opts)
}

// NewWithRunner 使用自定义 Runner 构造客户端（测试注入假 Runner 用）。
func NewWithRunner(runner Runner, opts ClientOptions) *Client {
	if opts.CommandTimeout <= 0 {
		opts.CommandTimeout = 300 * time.Second
	}
	if opts.BootTimeout <= 0 {
		opts.BootTimeout = 120 * time.Second
	}
	if opts.BootPollInterval <= 0 {
		opts.BootPollInterval = 2 * time.Second
	}
	return &Client{runner: runner, timeout: opts.CommandTimeout, bootTimeout: opts.BootTimeout, bootPoll: opts.BootPollInterval}
}

// EnsureDifferencingDisk 确保差分盘存在且父盘一致。
func (c *Client) EnsureDifferencingDisk(ctx context.Context, parentPath, diskPath string) error {
	if strings.TrimSpace(parentPath) == "" || strings.TrimSpace(diskPath) == "" {
		return errors.New("父盘路径与差分盘路径不能为空")
	}
	_, err := c.run(ctx, "准备差分盘 "+diskPath, scriptEnsureDiff(parentPath, diskPath))
	return err
}

// Create 创建虚拟机并启动，不等待 guest 开机就绪。
func (c *Client) Create(ctx context.Context, spec VMSpec) error {
	if spec.Name == "" || spec.L0Path == "" || spec.L1Path == "" || spec.L2Path == "" {
		return errors.New("创建虚拟机参数不完整：名称、L0/L1/L2 路径不能为空")
	}
	if spec.CPUs <= 0 || spec.MemoryMB <= 0 {
		return fmt.Errorf("创建虚拟机 %s 的 CPU/内存参数非法（CPU=%d，内存=%dMB）", spec.Name, spec.CPUs, spec.MemoryMB)
	}
	if strings.TrimSpace(spec.SwitchName) == "" {
		return errors.New("创建虚拟机缺少虚拟交换机名称")
	}
	_, err := c.run(ctx, "创建虚拟机 "+spec.Name, scriptCreate(spec))
	return err
}

// Start 启动虚拟机；已运行视为成功。
func (c *Client) Start(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("启动虚拟机时名称不能为空")
	}
	_, err := c.run(ctx, "启动虚拟机 "+name, scriptStart(name))
	return err
}

// WaitBoot 轮询 Integration Services Heartbeat，直到 guest 就绪或超时。
func (c *Client) WaitBoot(ctx context.Context, name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("等待开机就绪时虚拟机名称不能为空")
	}
	deadline := time.Now().Add(c.bootTimeout)
	var lastErr error
	for {
		ok, err := c.Heartbeat(ctx, name)
		if err != nil {
			lastErr = err
		}
		if ok {
			return nil
		}
		if !time.Now().Add(c.bootPoll).Before(deadline) {
			if lastErr != nil {
				return fmt.Errorf("虚拟机 %s 开机就绪超时（%s）：Integration Services Heartbeat 未就绪（最近错误：%v）", name, c.bootTimeout, lastErr)
			}
			return fmt.Errorf("虚拟机 %s 开机就绪超时（%s）：Integration Services Heartbeat 未就绪", name, c.bootTimeout)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("等待虚拟机 %s 开机就绪被取消：%w", name, ctx.Err())
		case <-time.After(c.bootPoll):
		}
	}
}

// Heartbeat 快速探测 guest 心跳。
func (c *Client) Heartbeat(ctx context.Context, name string) (bool, error) {
	if strings.TrimSpace(name) == "" {
		return false, errors.New("探测心跳时虚拟机名称不能为空")
	}
	out, err := c.run(ctx, "探测虚拟机 "+name+" 心跳", scriptHeartbeat(name))
	if err != nil {
		return false, err
	}
	switch {
	case out == "OK":
		return true, nil
	case out == "NotExist", out == "NotOK", strings.HasPrefix(out, "NotOK:"):
		return false, nil
	default:
		return false, fmt.Errorf("无法识别虚拟机 %s 的心跳输出：%q", name, out)
	}
}

// SoftReset 通过 PowerShell Direct 执行 guest 内 reset-session.ps1。
func (c *Client) SoftReset(ctx context.Context, req SoftResetRequest) error {
	if strings.TrimSpace(req.VMName) == "" {
		return errors.New("软重置时虚拟机名称不能为空")
	}
	if strings.TrimSpace(req.ScriptPath) == "" {
		return errors.New("软重置时 guest 脚本路径不能为空")
	}
	if strings.TrimSpace(req.GuestUser) == "" || req.GuestPassword == "" {
		return errors.New("未配置 guest 凭据，无法执行 PowerShell Direct 软重置")
	}
	_, err := c.run(ctx, "软重置虚拟机 "+req.VMName, scriptSoftReset(req))
	return err
}

// HardReset 关机 → 删 L2 → 重建 L2 → 开机 → 等心跳。
func (c *Client) HardReset(ctx context.Context, req HardResetRequest) error {
	if strings.TrimSpace(req.VMName) == "" || req.L1Path == "" || req.L2Path == "" {
		return errors.New("硬重置参数不完整：虚拟机名、L1/L2 路径不能为空")
	}
	if err := c.stop(ctx, req.VMName); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（关机）：%w", req.VMName, err)
	}
	if _, err := c.run(ctx, "等待虚拟机 "+req.VMName+" 关机", scriptWaitOff(req.VMName, 30)); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（等待关机）：%w", req.VMName, err)
	}
	parentPath := req.L1Path
	if out, err := c.run(ctx, "校验会话盘 "+req.L2Path, scriptValidateSessionDisk(req.L2Path)); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（校验会话盘）：%w", req.VMName, err)
	} else if actual, ok := strings.CutPrefix(out, "ok|"); ok && strings.TrimSpace(actual) != "" {
		// 用磁盘实际父盘重建，避免配置路径大小写/短路径差异导致误判；同时保证不会删基础镜像。
		parentPath = strings.TrimSpace(actual)
	} else {
		return fmt.Errorf("硬重置虚拟机 %s 失败（校验会话盘）：无法识别校验结果 %q", req.VMName, out)
	}
	if err := c.removeDisk(ctx, req.L2Path); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（删除会话盘）：%w", req.VMName, err)
	}
	if err := c.EnsureDifferencingDisk(ctx, parentPath, req.L2Path); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（重建会话盘）：%w", req.VMName, err)
	}
	if err := c.Start(ctx, req.VMName); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（开机）：%w", req.VMName, err)
	}
	if err := c.WaitBoot(ctx, req.VMName); err != nil {
		return fmt.Errorf("硬重置虚拟机 %s 失败（等待开机就绪）：%w", req.VMName, err)
	}
	return nil
}

// Destroy 停止并删除虚拟机；deleteDisk=true 时同时删除 L2 会话盘。
func (c *Client) Destroy(ctx context.Context, name, diskPath string, deleteDisk bool) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("销毁虚拟机时名称不能为空")
	}
	var errs []error
	if err := c.stop(ctx, name); err != nil {
		errs = append(errs, fmt.Errorf("停止虚拟机 %s：%w", name, err))
	}
	if _, err := c.run(ctx, "等待虚拟机 "+name+" 关机", scriptWaitOff(name, 30)); err != nil {
		errs = append(errs, fmt.Errorf("等待虚拟机 %s 关机：%w", name, err))
	}
	if err := c.removeVM(ctx, name); err != nil {
		errs = append(errs, fmt.Errorf("删除虚拟机 %s：%w", name, err))
	}
	if deleteDisk && strings.TrimSpace(diskPath) != "" {
		if err := c.removeDisk(ctx, diskPath); err != nil {
			errs = append(errs, fmt.Errorf("删除会话盘 %s：%w", diskPath, err))
		}
	}
	return errors.Join(errs...)
}

// State 返回 Hyper-V 状态，不存在时返回 VMStateNotExist。
func (c *Client) State(ctx context.Context, name string) (string, error) {
	if strings.TrimSpace(name) == "" {
		return "", errors.New("查询虚拟机状态时名称不能为空")
	}
	out, err := c.run(ctx, "查询虚拟机 "+name+" 状态", scriptState(name))
	if err != nil {
		return "", err
	}
	if out == "" {
		return "", fmt.Errorf("查询虚拟机 %s 状态返回空结果", name)
	}
	return strings.SplitN(out, "\n", 2)[0], nil
}

// List 列出指定名前缀的虚拟机。
func (c *Client) List(ctx context.Context, prefix string) ([]VMInfo, error) {
	out, err := c.run(ctx, "列出虚拟机（前缀 "+prefix+"）", scriptList(prefix))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(out) == "" {
		return nil, nil
	}
	var infos []VMInfo
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("无法解析虚拟机列表行：%q", line)
		}
		infos = append(infos, VMInfo{Name: strings.TrimSpace(parts[0]), State: strings.TrimSpace(parts[1])})
	}
	return infos, nil
}

// stop 停止虚拟机。
func (c *Client) stop(ctx context.Context, name string) error {
	_, err := c.run(ctx, "停止虚拟机 "+name, scriptStop(name))
	return err
}

// removeVM 删除虚拟机。
func (c *Client) removeVM(ctx context.Context, name string) error {
	_, err := c.run(ctx, "删除虚拟机 "+name, scriptRemoveVM(name))
	return err
}

// removeDisk 删除 VHDX 文件。
func (c *Client) removeDisk(ctx context.Context, diskPath string) error {
	if strings.TrimSpace(diskPath) == "" {
		return errors.New("删除差分盘时路径不能为空")
	}
	_, err := c.run(ctx, "删除差分盘 "+diskPath, scriptRemoveDisk(diskPath))
	return err
}

// run 统一加超时并包装中文错误；ctx 已有更短 deadline 时以更短的为准。
func (c *Client) run(ctx context.Context, op, script string) (string, error) {
	if c.runner == nil {
		return "", fmt.Errorf("Hyper-V 操作失败（%s）：未初始化 PowerShell Runner", op)
	}
	effective := c.timeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < effective {
			effective = remaining
		}
	}
	cctx := ctx
	var cancel context.CancelFunc
	if c.timeout > 0 {
		cctx, cancel = context.WithTimeout(ctx, c.timeout)
	}
	defer func() {
		if cancel != nil {
			cancel()
		}
	}()
	out, err := c.runner.Run(cctx, op, script)
	if err != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("Hyper-V 操作超时（%s）：%s", effective.Round(time.Second), op)
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return "", fmt.Errorf("Hyper-V 操作已取消：%s", op)
		}
		return "", fmt.Errorf("Hyper-V 操作失败（%s）：%w", op, err)
	}
	return strings.TrimSpace(out), nil
}
