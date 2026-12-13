// Package pool 实现 GPU-P 虚拟机预热池：
//
//	creating → ready → allocated → resetting(soft) → ready
//	                    ↘ resetting(hard) → ready
//	任意状态 → failed → 销毁重建
//
// 关键设计（对齐 cloudgame/docs/node-runtime.md）：
//   - 分配命中只做“选池 + 状态落盘”，不执行 PowerShell；
//   - 池空时先落一条 creating 记录并按需现场创建，API 返回排队信息；
//   - 释放默认走软重置；达到局数/时长阈值或软重置失败时转后台硬重置；
//   - 预热对账每 ReconcileInterval 一次，同时创建不超过 MaxConcurrentCreates 台；
//   - pool.json 由 node-agent 单写，进程内互斥 + .lock 文件。
package pool

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/zeromicro/go-zero/core/logx"
)

// 池状态机状态。
const (
	// StateCreating 正在创建/开机，尚不可分配。
	StateCreating = "creating"
	// StateReady 已开机就绪、待分配。
	StateReady = "ready"
	// StateAllocated 已分配给会话。
	StateAllocated = "allocated"
	// StateResetting 正在软重置或硬重置。
	StateResetting = "resetting"
	// StateFailed 异常，等待销毁重建。
	StateFailed = "failed"
)

var (
	// ErrPoolFull 全局虚拟机数量达到 MaxVMs。
	ErrPoolFull = errors.New("虚拟机池已满")
	// ErrVMNotFound 虚拟机不存在。
	ErrVMNotFound = errors.New("虚拟机不存在")
	// ErrVMBusy 虚拟机正在创建/重置，不能并发操作。
	ErrVMBusy = errors.New("虚拟机正在创建或重置中")
	// ErrPoolNotConfigured 请求的 image/game 没有配置为活动池。
	ErrPoolNotConfigured = errors.New("镜像/游戏池未配置")
	// ErrInvalidArgument 参数非法。
	ErrInvalidArgument = errors.New("请求参数非法")
	// ErrSessionMismatch 虚拟机当前绑定的会话与请求的会话不一致（防止延迟释放误伤新会话）。
	ErrSessionMismatch = errors.New("虚拟机已分配给其他会话")
)

// PoolConfig 一个活动预热池。
type PoolConfig struct {
	// ImageID 镜像标识。
	ImageID string
	// GameID 游戏标识。
	GameID string
	// PrewarmCount 预热水位；0 表示不预热。
	PrewarmCount int
}

// Options 构造 Pool 的参数，由 main 从 config 映射。
type Options struct {
	// NodeID 节点标识，写入 pool.json 并用于虚拟机名。
	NodeID string
	// Prefix 虚拟机名前缀。
	Prefix string
	// VMRoot 数据根目录。
	VMRoot string
	// ImagesRoot 镜像根目录。
	ImagesRoot string
	// SessionsRoot 会话盘根目录。
	SessionsRoot string
	// StatePath pool.json 路径。
	StatePath string
	// GoldenImage 兼容旧配置的 L0 兜底路径。
	GoldenImage string
	// DefaultImageID 允许使用 GoldenImage 的默认镜像标识。
	DefaultImageID string
	// Pools 活动预热池列表。
	Pools []PoolConfig
	// MaxVMs 全局虚拟机上限。
	MaxVMs int
	// CPUs 每台虚拟机 CPU 数。
	CPUs int
	// MemoryMB 每台虚拟机内存（MB）。
	MemoryMB int
	// SwitchName 虚拟交换机。
	SwitchName string
	// EnableGPU 是否启用 GPU-P。
	EnableGPU bool
	// AutoCreateGameDisk L1 不存在时是否自动创建。
	AutoCreateGameDisk bool
	// ReconcileInterval 预热补池间隔。
	ReconcileInterval time.Duration
	// HealthInterval 实际 VM 巡检间隔。
	HealthInterval time.Duration
	// OpTimeout 单次 Hyper-V 操作超时（硬重置等）。
	OpTimeout time.Duration
	// BootTimeout 等待 Integration Services Heartbeat 的超时。
	BootTimeout time.Duration
	// SoftResetTimeout 软重置命令超时。
	SoftResetTimeout time.Duration
	// SoftResetAllUserTemp 是否让 guest 脚本清理所有用户临时目录。
	SoftResetAllUserTemp bool
	// MaxConcurrentCreates 同时创建上限。
	MaxConcurrentCreates int
	// HardResetEvery 每 N 局硬重置一次。
	HardResetEvery int
	// HardResetSessionAge 单局超过该时长直接硬重置。
	HardResetSessionAge time.Duration
	// ColdStartEstimate 现场创建的预计耗时。
	ColdStartEstimate time.Duration
	// GuestUser guest 管理员账号。
	GuestUser string
	// GuestPassword guest 密码。
	GuestPassword string
	// GuestScriptPath guest 内 reset-session.ps1 路径。
	GuestScriptPath string
	// Now 时钟注入（测试用）。
	Now func() time.Time
}

// VM 一台虚拟机的状态，同时是 pool.json 的记录结构。
type VM struct {
	// Name 虚拟机名。
	Name string `json:"vmName"`
	// ImageID 镜像标识。
	ImageID string `json:"imageId"`
	// GameID 游戏标识。
	GameID string `json:"gameId"`
	// State 状态机状态。
	State string `json:"state"`
	// DiffPath L2 会话盘路径。
	DiffPath string `json:"diffPath"`
	// CreatedAt 创建时间。
	CreatedAt time.Time `json:"createdAt"`
	// AllocatedAt 最近一次分配时间。
	AllocatedAt *time.Time `json:"allocatedAt,omitempty"`
	// ReadyAt 最近一次回到 ready 的时间（用于最久空闲优先）。
	ReadyAt *time.Time `json:"readyAt,omitempty"`
	// ResetAt 最近一次进入 resetting 的时间；巡检判定“重置超时”必须以它为基准，
	// 不能用 CreatedAt（复用实例的 CreatedAt 可能是几小时前，会把正常硬重置误判为超时并销毁）。
	ResetAt *time.Time `json:"resetAt,omitempty"`
	// SessionID 当前会话标识。
	SessionID string `json:"sessionId,omitempty"`
	// Draining 部署任务（reinstall/update）标记：本次会话结束后销毁，不再回到池中复用。
	// 只对 allocated 实例有意义；ready 实例由 RecycleReady 直接销毁。
	Draining bool `json:"draining,omitempty"`
	// Resets 自上次硬重置以来的软重置次数。
	Resets int `json:"resets"`
	// Failures 累计失败次数。
	Failures int `json:"failures"`
	// LastError 最近一次错误。
	LastError string `json:"lastError,omitempty"`
	// CPUs 虚拟 CPU 数。
	CPUs int `json:"cpus,omitempty"`
	// MemoryMB 内存（MB）。
	MemoryMB int `json:"memoryMB,omitempty"`
}

// PoolSummary 单个 image/game 池的概要。
type PoolSummary struct {
	ImageID      string `json:"imageId"`
	GameID       string `json:"gameId"`
	PrewarmCount int    `json:"prewarmCount"`
	Ready        int    `json:"ready"`
	Allocated    int    `json:"allocated"`
	Creating     int    `json:"creating"`
	Resetting    int    `json:"resetting"`
	Failed       int    `json:"failed"`
	Draining     bool   `json:"draining"`
}

// Stats 池汇总。
type Stats struct {
	NodeID              string        `json:"nodeId"`
	Ready               int           `json:"ready"`
	Allocated           int           `json:"allocated"`
	Creating            int           `json:"creating"`
	Resetting           int           `json:"resetting"`
	Failed              int           `json:"failed"`
	Total               int           `json:"total"`
	Capacity            int           `json:"capacity"`
	PrewarmTarget       int           `json:"prewarmTarget"`
	DrainingPools       int           `json:"drainingPools"`
	Degraded            bool          `json:"degraded"`
	ConsecutiveFailures int           `json:"consecutiveFailures"`
	PoolStatePath       string        `json:"poolStatePath"`
	Pools               []PoolSummary `json:"pools"`
}

type poolState struct {
	config   PoolConfig
	draining bool
}

// Pool 管理本节点所有 image/game 预热池。
type Pool struct {
	opts    Options
	backend hyperv.Backend
	now     func() time.Time

	mu    sync.Mutex
	pools map[string]*poolState
	vms   map[string]*VM
	seq   atomic.Uint64

	started bool
	closing bool
	stopCh  chan struct{}
	wg      sync.WaitGroup

	reconcileMu sync.Mutex
	createSem   chan struct{}
	fillRunning atomic.Bool

	activeCreates       int
	fillPauseUntil      time.Time
	consecutiveFailures int
	degraded            bool
	cleaning            map[string]struct{}

	lockPath  string
	lockOwned bool

	// ctx 池级上下文：Close 时取消，用于中断创建/重置/销毁等后台 PowerShell 操作，
	// 避免服务停止时被 300 秒的命令超时拖住（Windows 服务会被 SCM 强杀，遗留 pool.json.lock）。
	ctx    context.Context
	cancel context.CancelFunc
}

// New 校验参数并构造 Pool；不执行任何 PowerShell 或文件 IO。
func New(opts Options, backend hyperv.Backend) (*Pool, error) {
	if backend == nil {
		return nil, errors.New("构造虚拟机池失败：Hyper-V 后端不能为空")
	}
	if strings.TrimSpace(opts.VMRoot) == "" || strings.TrimSpace(opts.ImagesRoot) == "" ||
		strings.TrimSpace(opts.SessionsRoot) == "" || strings.TrimSpace(opts.StatePath) == "" {
		return nil, errors.New("构造虚拟机池失败：VMRoot/ImagesRoot/SessionsRoot/StatePath 不能为空")
	}
	if opts.MaxVMs <= 0 {
		return nil, fmt.Errorf("构造虚拟机池失败：MaxVMs 必须大于 0（当前 %d）", opts.MaxVMs)
	}
	if len(opts.Pools) == 0 {
		return nil, errors.New("构造虚拟机池失败：至少需要配置一个预热池")
	}
	if opts.Prefix == "" {
		opts.Prefix = "cg"
	}
	if opts.CPUs <= 0 {
		opts.CPUs = 8
	}
	if opts.MemoryMB <= 0 {
		opts.MemoryMB = 16384
	}
	if opts.ReconcileInterval <= 0 {
		opts.ReconcileInterval = 2 * time.Second
	}
	if opts.HealthInterval <= 0 {
		opts.HealthInterval = 15 * time.Second
	}
	if opts.OpTimeout <= 0 {
		opts.OpTimeout = 300 * time.Second
	}
	if opts.BootTimeout <= 0 {
		opts.BootTimeout = 120 * time.Second
	}
	if opts.SoftResetTimeout <= 0 {
		opts.SoftResetTimeout = 30 * time.Second
	}
	if opts.MaxConcurrentCreates <= 0 {
		opts.MaxConcurrentCreates = 2
	}
	if opts.HardResetEvery <= 0 {
		opts.HardResetEvery = 20
	}
	if opts.HardResetSessionAge <= 0 {
		opts.HardResetSessionAge = 2 * time.Hour
	}
	if opts.ColdStartEstimate <= 0 {
		opts.ColdStartEstimate = 40 * time.Second
	}
	if strings.TrimSpace(opts.GuestScriptPath) == "" {
		opts.GuestScriptPath = `C:\cg\reset-session.ps1`
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	poolCtx, poolCancel := context.WithCancel(context.Background())
	p := &Pool{
		opts: opts, backend: backend, now: now,
		pools:     make(map[string]*poolState, len(opts.Pools)),
		vms:       make(map[string]*VM),
		cleaning:  make(map[string]struct{}),
		stopCh:    make(chan struct{}),
		createSem: make(chan struct{}, opts.MaxConcurrentCreates),
		lockPath:  opts.StatePath + ".lock",
		ctx:       poolCtx,
		cancel:    poolCancel,
	}
	totalPrewarm := 0
	for _, cfg := range opts.Pools {
		if !validID(cfg.ImageID) || !validID(cfg.GameID) {
			return nil, fmt.Errorf("预热池 imageId/gameId 非法：%q/%q", cfg.ImageID, cfg.GameID)
		}
		if cfg.PrewarmCount < 0 {
			return nil, fmt.Errorf("预热池 %s/%s 的 PrewarmCount 不能为负数", cfg.ImageID, cfg.GameID)
		}
		key := poolKey(cfg.ImageID, cfg.GameID)
		if _, ok := p.pools[key]; ok {
			return nil, fmt.Errorf("预热池重复：%s/%s", cfg.ImageID, cfg.GameID)
		}
		p.pools[key] = &poolState{config: cfg}
		totalPrewarm += cfg.PrewarmCount
	}
	if totalPrewarm > opts.MaxVMs {
		return nil, fmt.Errorf("所有预热池 PrewarmCount 之和（%d）不能大于 MaxVMs（%d）", totalPrewarm, opts.MaxVMs)
	}
	return p, nil
}

// Start 获取文件锁、加载 pool.json、校验镜像盘、对照实际 VM，然后启动补池/巡检协程。
func (p *Pool) Start(ctx context.Context) error {
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return errors.New("虚拟机池已经启动")
	}
	if p.closing {
		p.mu.Unlock()
		return errors.New("虚拟机池正在关闭")
	}
	p.mu.Unlock()

	if err := p.acquireLock(); err != nil {
		return err
	}
	for _, dir := range []string{p.opts.VMRoot, p.opts.ImagesRoot, p.opts.SessionsRoot, filepath.Join(p.opts.VMRoot, "logs"), filepath.Dir(p.opts.StatePath)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			p.releaseLock()
			return fmt.Errorf("创建目录失败（%s）：%w", dir, err)
		}
	}
	if err := p.loadState(); err != nil {
		p.releaseLock()
		return err
	}
	if err := p.ensureImageDisks(ctx); err != nil {
		p.releaseLock()
		return err
	}

	p.mu.Lock()
	p.started = true
	p.mu.Unlock()

	// 启动时做一次实际状态对照：把上次崩溃遗留的 creating/resetting 清掉，
	// 并校验 ready 是否仍有 guest 心跳。失败只记日志，后续巡检继续修正。
	reconcileCtx, cancel := context.WithTimeout(ctx, p.opts.OpTimeout)
	p.reconcileActual(reconcileCtx)
	cancel()
	p.mu.Lock()
	loaded, poolCount := len(p.vms), len(p.pools)
	p.mu.Unlock()

	p.wg.Add(2)
	go p.fillLoop()
	go p.healthLoop()
	p.triggerFill()
	logx.Infof("node-agent 虚拟机池已启动：node=%s 上限=%d 池数=%d 已加载=%d", p.opts.NodeID, p.opts.MaxVMs, poolCount, loaded)
	return nil
}

// Close 停止后台协程、落盘并释放文件锁；已预热的 VM 保留给下次启动接管。
func (p *Pool) Close() {
	p.mu.Lock()
	if p.closing {
		p.mu.Unlock()
		return
	}
	p.closing = true
	if p.started {
		close(p.stopCh)
	}
	// 先取消池级上下文，让正在等待开机/重置/销毁的后台操作尽快返回，再等待协程退出。
	p.cancel()
	p.mu.Unlock()
	p.wg.Wait()
	p.mu.Lock()
	if p.started {
		if err := p.saveLocked(); err != nil {
			logx.Errorf("关闭时写入池状态失败：%v", err)
		}
	}
	p.mu.Unlock()
	p.releaseLock()
}

// Stats 返回池汇总（只读快照）。
func (p *Pool) Stats() Stats {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statsLocked()
}

func (p *Pool) statsLocked() Stats {
	s := Stats{
		NodeID:              p.opts.NodeID,
		Capacity:            p.opts.MaxVMs,
		Degraded:            p.degraded,
		ConsecutiveFailures: p.consecutiveFailures,
		PoolStatePath:       p.opts.StatePath,
	}
	summaries := make(map[string]*PoolSummary, len(p.pools))
	for key, ps := range p.pools {
		summaries[key] = &PoolSummary{
			ImageID:      ps.config.ImageID,
			GameID:       ps.config.GameID,
			PrewarmCount: ps.config.PrewarmCount,
			Draining:     ps.draining,
		}
		// draining 池不再补池，不应计入预热水位。
		if !ps.draining {
			s.PrewarmTarget += ps.config.PrewarmCount
		}
	}
	for _, vm := range p.vms {
		key := poolKey(vm.ImageID, vm.GameID)
		summary, ok := summaries[key]
		if !ok {
			summary = &PoolSummary{ImageID: vm.ImageID, GameID: vm.GameID, Draining: true}
			summaries[key] = summary
		}
		s.Total++
		switch vm.State {
		case StateReady:
			s.Ready++
			summary.Ready++
		case StateAllocated:
			s.Allocated++
			summary.Allocated++
		case StateCreating:
			s.Creating++
			summary.Creating++
		case StateResetting:
			s.Resetting++
			summary.Resetting++
		case StateFailed:
			s.Failed++
			summary.Failed++
		}
	}
	keys := make([]string, 0, len(summaries))
	for key := range summaries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		summary := summaries[key]
		if summary.Draining {
			s.DrainingPools++
		}
		s.Pools = append(s.Pools, *summary)
	}
	return s
}

// List 返回全部虚拟机快照，按名称排序。
func (p *Pool) List() []VM {
	p.mu.Lock()
	defer p.mu.Unlock()
	list := make([]VM, 0, len(p.vms))
	for _, vm := range p.vms {
		list = append(list, *vm)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// Get 返回单台虚拟机快照；不存在时 ok=false。
func (p *Pool) Get(name string) (VM, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return VM{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	vm, ok := p.vms[name]
	if !ok {
		return VM{}, false
	}
	return *vm, true
}

// Status 供控制面心跳使用的节点状态。
func (p *Pool) Status() (activeSessions, capacity int, status string) {
	s := p.Stats()
	status = "online"
	if s.Degraded {
		status = "degraded"
	}
	return s.Allocated, s.Capacity, status
}

func (p *Pool) isActiveLocked(imageID, gameID string) bool {
	ps, ok := p.pools[poolKey(imageID, gameID)]
	return ok && !ps.draining
}

func (p *Pool) isDrainingLocked(imageID, gameID string) bool {
	ps, ok := p.pools[poolKey(imageID, gameID)]
	return !ok || ps.draining
}

func poolKey(imageID, gameID string) string {
	return imageID + "\x00" + gameID
}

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

func (p *Pool) diskPath(vmName string) string {
	return filepath.Join(p.opts.SessionsRoot, vmName, "disk.vhdx")
}

func (p *Pool) sessionDir(vmName string) string {
	return filepath.Join(p.opts.SessionsRoot, vmName)
}

func (p *Pool) resolveImagePaths(imageID, gameID string) (l0, l1 string, err error) {
	if !validID(imageID) {
		return "", "", fmt.Errorf("%w：imageId 非法（%q）", ErrInvalidArgument, imageID)
	}
	if !validID(gameID) {
		return "", "", fmt.Errorf("%w：gameId 非法（%q）", ErrInvalidArgument, gameID)
	}
	l0 = filepath.Join(p.opts.ImagesRoot, imageID, "system.vhdx")
	if _, statErr := os.Stat(l0); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) && p.opts.GoldenImage != "" && imageID == p.opts.DefaultImageID {
			l0 = p.opts.GoldenImage
		} else {
			return "", "", fmt.Errorf("镜像 %s 的 L0 系统盘不存在：%s", imageID, l0)
		}
	}
	l1 = filepath.Join(p.opts.ImagesRoot, imageID, "games", gameID+".vhdx")
	if _, statErr := os.Stat(l1); errors.Is(statErr, os.ErrNotExist) && !p.opts.AutoCreateGameDisk {
		return "", "", fmt.Errorf("游戏 %s 的 L1 差分盘不存在：%s（AutoCreateGameDisk=false）", gameID, l1)
	}
	return l0, l1, nil
}

func (p *Pool) ensureImageDisks(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, p.opts.OpTimeout)
	defer cancel()
	for _, ps := range p.pools {
		l0, l1, err := p.resolveImagePaths(ps.config.ImageID, ps.config.GameID)
		if err != nil {
			return err
		}
		if err := p.backend.EnsureDifferencingDisk(cctx, l0, l1); err != nil {
			return fmt.Errorf("准备 L1 游戏盘失败（image=%s game=%s）：%w", ps.config.ImageID, ps.config.GameID, err)
		}
	}
	return nil
}

// opContext 派生一个受池级上下文约束的超时上下文。
// 后台操作必须挂在这里，Close 取消池上下文时才能及时中断 PowerShell 进程。
func (p *Pool) opContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(p.ctx, timeout)
}

// opContextWith 在池级上下文之上叠加调用方上下文与超时。
// 部署任务执行需要同时响应“节点代理退出（调用方 ctx 取消）”和“虚拟机池关闭（p.ctx 取消）”，
// 任一发生都立即中断底层 PowerShell，避免优雅退出被 300 秒命令超时拖住。
func (p *Pool) opContextWith(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(p.ctx, timeout)
	if parent == nil || parent == p.ctx {
		return ctx, cancel
	}
	stop := context.AfterFunc(parent, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}
