// Package hyperv 用 PowerShell 封装 Hyper-V 与 GPU-P 操作。
//
// 设计约束：
//   - 只依赖标准库；所有命令带超时，并捕获退出码与错误输出；
//   - 命令边界按 node-runtime.md 的操作划分：Create / Start / SoftReset / HardReset / Destroy；
//   - 每条命令通过 -EncodedCommand（UTF-16LE + Base64）传入，避免中文路径、引号和换行转义问题；
//   - 本包在 macOS/Linux 上也能编译，但只有 Windows + Hyper-V 才能实际执行。
package hyperv

import "context"

// Hyper-V 虚拟机状态名（PowerShell 的 VMState 枚举字符串）。
const (
	// VMStateRunning 运行中。
	VMStateRunning = "Running"
	// VMStateOff 已关机。
	VMStateOff = "Off"
	// VMStateNotExist 虚拟机不存在。
	VMStateNotExist = "NotExist"
)

// VMSpec 创建一台 GPU-P 游戏虚拟机所需的全部参数。
type VMSpec struct {
	// Name 虚拟机名。
	Name string
	// ImageID 镜像标识，仅用于日志。
	ImageID string
	// GameID 游戏标识，仅用于日志。
	GameID string
	// L0Path 系统盘（黄金 VHDX），只读。
	L0Path string
	// L1Path 游戏盘（差分盘，父盘 L0），只读。
	L1Path string
	// L2Path 会话盘（差分盘，父盘 L1），可写、会话结束丢弃。
	L2Path string
	// CPUs 虚拟处理器数量。
	CPUs int
	// MemoryMB 固定内存（MB）。
	MemoryMB int
	// SwitchName 虚拟交换机名称。
	SwitchName string
	// EnableGPU 是否挂载 GPU-P 分区适配器。
	EnableGPU bool
}

// SoftResetRequest 软重置参数，走 PowerShell Direct 在 guest 内执行 reset-session.ps1。
type SoftResetRequest struct {
	// VMName 虚拟机名。
	VMName string
	// SessionID 会话标识，传给 guest 脚本做日志/标记。
	SessionID string
	// ScriptPath guest 内脚本路径，例如 C:\\cg\\reset-session.ps1。
	ScriptPath string
	// GuestUser guest 管理员账号。
	GuestUser string
	// GuestPassword guest 密码；只出现在 EncodedCommand 中，不出现在进程命令行。
	GuestPassword string
	// AllUserTemp 是否让 guest 脚本清理所有用户临时目录（-AllUserTemp）。
	AllUserTemp bool
}

// HardResetRequest 硬重置参数：关机、删 L2、重建 L2、开机、等心跳。
type HardResetRequest struct {
	// VMName 虚拟机名。
	VMName string
	// L1Path 游戏盘（L0 的差分盘）。
	L1Path string
	// L2Path 会话盘路径，重建后仍挂回同一路径。
	L2Path string
}

// VMInfo List 返回的虚拟机概要。
type VMInfo struct {
	// Name 虚拟机名。
	Name string
	// State Hyper-V 状态，例如 Running/Off。
	State string
}

// Backend Hyper-V 后端接口；测试用假实现替换，进程内不执行真实 Hyper-V。
type Backend interface {
	// EnsureDifferencingDisk 确保差分盘存在且父盘正确；父盘不存在时返回中文错误。
	EnsureDifferencingDisk(ctx context.Context, parentPath, diskPath string) error
	// Create 创建 L2 差分盘、虚拟机、规格与 GPU-P 适配器，并启动虚拟机（不等待开机就绪）。
	Create(ctx context.Context, spec VMSpec) error
	// Start 启动虚拟机；已运行视为成功。
	Start(ctx context.Context, name string) error
	// WaitBoot 轮询 Integration Services Heartbeat，直到 guest 就绪或超时。
	WaitBoot(ctx context.Context, name string) error
	// Heartbeat 快速探测 guest 心跳是否正常。
	Heartbeat(ctx context.Context, name string) (bool, error)
	// SoftReset 通过 PowerShell Direct 执行 guest 内 reset-session.ps1。
	SoftReset(ctx context.Context, req SoftResetRequest) error
	// HardReset 关机、删 L2、重建 L2、开机并等待心跳。
	HardReset(ctx context.Context, req HardResetRequest) error
	// Destroy 停止并删除虚拟机；deleteDisk 为 true 时同时删除 L2 差分盘。
	Destroy(ctx context.Context, name, diskPath string, deleteDisk bool) error
	// State 返回 Hyper-V 状态，不存在时返回 VMStateNotExist。
	State(ctx context.Context, name string) (string, error)
	// List 列出指定名前缀的虚拟机。
	List(ctx context.Context, prefix string) ([]VMInfo, error)
}
