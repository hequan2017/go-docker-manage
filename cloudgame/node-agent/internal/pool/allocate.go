package pool

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/zeromicro/go-zero/core/logx"
)

// Allocation 分配结果。
type Allocation struct {
	// VM 分配的虚拟机快照。
	VM VM `json:"vm"`
	// Reused true 表示同一 sessionId 重试，直接返回已绑定的实例。
	Reused bool `json:"reused,omitempty"`
	// Queued true 表示池空、已现场创建，调用方需要轮询等待。
	Queued bool `json:"queued"`
	// EstimatedReadySeconds 排队预计等待秒数。
	EstimatedReadySeconds int `json:"estimatedReadySeconds,omitempty"`
	// GuestHost guest 地址（当前由控制面通过 agent 注册获取，node-agent 暂不填）。
	GuestHost string `json:"guestHost,omitempty"`
	// Elapsed 分配耗时。
	Elapsed time.Duration `json:"-"`
}

// ReleaseResult 释放结果。
type ReleaseResult struct {
	// VM 释放后的虚拟机快照。
	VM VM `json:"vm"`
	// Action soft_reset / hard_reset / destroy。
	Action string `json:"action"`
	// Accepted true 表示已转后台执行，需要等待状态变为 ready 或被删除。
	Accepted bool `json:"accepted"`
	// Warning 后台降级原因（例如软重置失败转硬重置）。
	Warning string `json:"warning,omitempty"`
	// Elapsed 处理耗时。
	Elapsed time.Duration `json:"-"`
}

// DeleteResult 销毁结果。
type DeleteResult struct {
	// Name 虚拟机名。
	Name string `json:"vmName"`
	// DeleteDisk 是否删除了 L2 差分盘。
	DeleteDisk bool `json:"deleteDisk"`
	// Elapsed 处理耗时。
	Elapsed time.Duration `json:"-"`
}

// ReplenishResult 手动补池结果。
type ReplenishResult struct {
	// Requested 请求创建数量（0 表示补到各池水位）。
	Requested int `json:"requested"`
	// Started 已开始创建的数量。
	Started int `json:"started"`
	// CapacityLimited 是否因为 MaxVMs 或并发创建上限而少建。
	CapacityLimited bool `json:"capacityLimited"`
}

// Allocate 分配一台虚拟机。
//
// 快路径只做“选池 + 状态落盘”，不执行任何 Hyper-V 命令；池空时先落一条 creating 记录，
// 并异步创建，返回 Queued=true 供控制面显示排队。
func (p *Pool) Allocate(ctx context.Context, sessionID, imageID, gameID string) (*Allocation, error) {
	start := p.now()
	sessionID = trimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w：sessionId 不能为空", ErrInvalidArgument)
	}
	if len(sessionID) > 128 {
		return nil, fmt.Errorf("%w：sessionId 长度不能超过 128", ErrInvalidArgument)
	}
	if !validID(imageID) || !validID(gameID) {
		return nil, fmt.Errorf("%w：imageId/gameId 非法（%q/%q）", ErrInvalidArgument, imageID, gameID)
	}

	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池尚未启动")
	}
	// 同一 sessionId 的重试必须幂等，避免控制面超时重试分配出两台实例。
	for _, existing := range p.vms {
		if existing.SessionID != sessionID {
			continue
		}
		switch existing.State {
		case StateAllocated:
			result := *existing
			p.mu.Unlock()
			return &Allocation{VM: result, Reused: true, Elapsed: p.now().Sub(start)}, nil
		case StateCreating:
			result := *existing
			p.mu.Unlock()
			return &Allocation{
				VM: result, Queued: true, Reused: true,
				EstimatedReadySeconds: int(p.opts.ColdStartEstimate.Seconds()),
				Elapsed:               p.now().Sub(start),
			}, nil
		default:
			p.mu.Unlock()
			return nil, fmt.Errorf("%w：sessionId %s 已绑定到状态为 %s 的虚拟机 %s", ErrVMBusy, sessionID, existing.State, existing.Name)
		}
	}
	if !p.isActiveLocked(imageID, gameID) {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s/%s（可能处于 draining 状态）", ErrPoolNotConfigured, imageID, gameID)
	}
	if vm := p.pickReadyLocked(imageID, gameID); vm != nil {
		previous := *vm
		now := p.now()
		vm.State = StateAllocated
		vm.SessionID = sessionID
		vm.AllocatedAt = &now
		vm.ReadyAt = nil
		vm.LastError = ""
		if err := p.saveLocked(); err != nil {
			*vm = previous
			p.mu.Unlock()
			return nil, fmt.Errorf("分配虚拟机时落盘失败：%w", err)
		}
		p.writeSessionStateLocked(vm)
		result := *vm
		p.mu.Unlock()
		p.triggerFill()
		elapsed := p.now().Sub(start)
		logx.Infof("池命中分配：%s → session=%s（耗时 %s）", result.Name, sessionID, elapsed.Round(time.Millisecond))
		return &Allocation{VM: result, Elapsed: elapsed}, nil
	}

	total := len(p.vms)
	capacityFull := total >= p.opts.MaxVMs
	queuedAhead := 0
	if !capacityFull {
		for _, vm := range p.vms {
			if vm.State == StateCreating {
				queuedAhead++
			}
		}
	}
	p.mu.Unlock()

	if capacityFull {
		return nil, fmt.Errorf("%w（当前占用 %d/%d）", ErrPoolFull, total, p.opts.MaxVMs)
	}
	if _, _, err := p.resolveImagePaths(imageID, gameID); err != nil {
		return nil, err
	}

	p.mu.Lock()
	if !p.isActiveLocked(imageID, gameID) {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s/%s", ErrPoolNotConfigured, imageID, gameID)
	}
	vm, err := p.reserveVMLocked(imageID, gameID, sessionID, StateCreating)
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.activeCreates++
	result := *vm
	p.mu.Unlock()

	p.launchCreate(vm.Name)
	elapsed := p.now().Sub(start)
	queuePos := queuedAhead/p.opts.MaxConcurrentCreates + 1
	estimated := p.opts.ColdStartEstimate * time.Duration(queuePos)
	logx.Infof("池空，已为 session=%s 现场创建虚拟机：%s（预计 %s）", sessionID, vm.Name, estimated.Round(time.Second))
	return &Allocation{
		VM:                    result,
		Queued:                true,
		EstimatedReadySeconds: int(estimated.Seconds()),
		Elapsed:               elapsed,
	}, nil
}

func (p *Pool) pickReadyLocked(imageID, gameID string) *VM {
	var best *VM
	var bestTime time.Time
	for _, vm := range p.vms {
		if vm.State != StateReady || vm.ImageID != imageID || vm.GameID != gameID {
			continue
		}
		t := vm.CreatedAt
		if vm.ReadyAt != nil {
			t = *vm.ReadyAt
		}
		if best == nil || t.Before(bestTime) || t.Equal(bestTime) && vm.Name < best.Name {
			best = vm
			bestTime = t
		}
	}
	return best
}

// Release 释放会话。
//
// reset=true（默认）：优先软重置回池；达到局数/时长阈值、未配置 guest 凭据或软重置失败时转后台硬重置。
// reset=false：跳过重置，直接丢弃 L2 并销毁重建（用于异常会话/换游戏）。
func (p *Pool) Release(ctx context.Context, name string, reset bool) (*ReleaseResult, error) {
	start := p.now()
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s", ErrVMNotFound, name)
	}
	switch vm.State {
	case StateCreating, StateResetting:
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s（当前状态 %s）", ErrVMBusy, name, vm.State)
	case StateFailed:
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s 已处于 failed，请调用 DELETE 销毁重建", ErrVMBusy, name)
	}
	sessionID := vm.SessionID
	draining := p.isDrainingLocked(vm.ImageID, vm.GameID)
	if !reset || draining {
		p.markDiscardedLocked(vm, "会话释放：跳过重置，直接丢弃会话盘并重建")
		if draining {
			vm.LastError = "预热池已 draining，释放后删除"
		}
		p.persistLocked()
		result := *vm
		p.mu.Unlock()
		p.spawnCleanup(name)
		return &ReleaseResult{VM: result, Action: "destroy", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	if p.shouldHardResetLocked(vm) {
		vm.State = StateResetting
		vm.LastError = ""
		p.persistLocked()
		result := *vm
		p.mu.Unlock()
		p.hardResetAsync(name)
		return &ReleaseResult{VM: result, Action: "hard_reset", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	vm.State = StateResetting
	vm.LastError = ""
	p.persistLocked()
	p.mu.Unlock()

	if err := p.softReset(name, sessionID); err != nil {
		p.mu.Lock()
		if cur, exists := p.vms[name]; exists && cur.State == StateResetting {
			cur.LastError = truncateError(err)
			p.persistLocked()
			result := *cur
			p.mu.Unlock()
			p.hardResetAsync(name)
			return &ReleaseResult{
				VM: result, Action: "hard_reset", Accepted: true,
				Warning: "软重置失败，已转后台硬重置：" + truncateError(err),
				Elapsed: p.now().Sub(start),
			}, nil
		}
		p.mu.Unlock()
		return nil, fmt.Errorf("软重置虚拟机 %s 失败：%w", name, err)
	}
	vm = p.finishSoftReset(name, true)
	if vm == nil {
		return nil, fmt.Errorf("软重置后虚拟机 %s 状态已被其他操作改变", name)
	}
	return &ReleaseResult{VM: *vm, Action: "soft_reset", Elapsed: p.now().Sub(start)}, nil
}

// Reset 重置一台虚拟机（管理端/排障用）：hard=true 必须硬重置；否则优先软重置。
func (p *Pool) Reset(ctx context.Context, name string, hard bool) (*ReleaseResult, error) {
	start := p.now()
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s", ErrVMNotFound, name)
	}
	if vm.State == StateCreating || vm.State == StateResetting {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s（当前状态 %s）", ErrVMBusy, name, vm.State)
	}
	if vm.State == StateFailed {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s 已处于 failed，请调用 DELETE 销毁重建", ErrVMBusy, name)
	}
	sessionID := vm.SessionID
	hard = hard || p.shouldHardResetLocked(vm)
	vm.State = StateResetting
	vm.LastError = ""
	p.persistLocked()
	result := *vm
	p.mu.Unlock()

	if hard {
		p.hardResetAsync(name)
		return &ReleaseResult{VM: result, Action: "hard_reset", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	if err := p.softReset(name, sessionID); err != nil {
		p.mu.Lock()
		if cur, exists := p.vms[name]; exists && cur.State == StateResetting {
			cur.LastError = truncateError(err)
			p.persistLocked()
			snapshot := *cur
			p.mu.Unlock()
			p.hardResetAsync(name)
			return &ReleaseResult{VM: snapshot, Action: "hard_reset", Accepted: true, Warning: "软重置失败，已转后台硬重置：" + truncateError(err), Elapsed: p.now().Sub(start)}, nil
		}
		p.mu.Unlock()
		return nil, fmt.Errorf("软重置虚拟机 %s 失败：%w", name, err)
	}
	vm = p.finishSoftReset(name, false)
	if vm == nil {
		return nil, fmt.Errorf("软重置后虚拟机 %s 状态已被其他操作改变", name)
	}
	return &ReleaseResult{VM: *vm, Action: "soft_reset", Elapsed: p.now().Sub(start)}, nil
}

func (p *Pool) shouldHardResetLocked(vm *VM) bool {
	if p.opts.GuestUser == "" || p.opts.GuestPassword == "" {
		return true
	}
	if p.opts.HardResetEvery > 0 && vm.Resets+1 >= p.opts.HardResetEvery {
		return true
	}
	if vm.AllocatedAt != nil && p.now().Sub(*vm.AllocatedAt) >= p.opts.HardResetSessionAge {
		return true
	}
	return false
}

func (p *Pool) softReset(name, sessionID string) error {
	if trimSpace(sessionID) == "" {
		// 管理端对 ready 实例执行重置时没有会话 ID，guest 脚本仍需要一个日志标识。
		sessionID = "manual-" + name
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.opts.SoftResetTimeout)
	defer cancel()
	start := p.now()
	err := p.backend.SoftReset(ctx, hyperv.SoftResetRequest{
		VMName:        name,
		SessionID:     sessionID,
		ScriptPath:    p.opts.GuestScriptPath,
		GuestUser:     p.opts.GuestUser,
		GuestPassword: p.opts.GuestPassword,
		AllUserTemp:   p.opts.SoftResetAllUserTemp,
	})
	if err != nil {
		return err
	}
	logx.Infof("软重置完成：%s（耗时 %s）", name, p.now().Sub(start).Round(time.Millisecond))
	return nil
}

// finishSoftReset 软重置成功后把 VM 置回 ready；countReset=false 用于管理端重置（不累计局数）。
func (p *Pool) finishSoftReset(name string, countReset bool) *VM {
	p.mu.Lock()
	defer p.mu.Unlock()
	vm, ok := p.vms[name]
	if !ok || vm.State != StateResetting {
		return nil
	}
	now := p.now()
	vm.State = StateReady
	vm.SessionID = ""
	vm.AllocatedAt = nil
	vm.ReadyAt = &now
	vm.LastError = ""
	if countReset {
		vm.Resets++
	}
	p.consecutiveFailures = 0
	p.degraded = false
	p.persistLocked()
	p.writeSessionStateLocked(vm)
	copyVM := *vm
	return &copyVM
}

// Delete 销毁虚拟机；deleteDisk=true 同时删除 L2 差分盘。
func (p *Pool) Delete(ctx context.Context, name string, deleteDisk bool) (*DeleteResult, error) {
	start := p.now()
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s", ErrVMNotFound, name)
	}
	if vm.State == StateCreating || vm.State == StateResetting {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s（当前状态 %s）", ErrVMBusy, name, vm.State)
	}
	if _, busy := p.cleaning[name]; busy {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s 正在销毁", ErrVMBusy, name)
	}
	p.cleaning[name] = struct{}{}
	vm.State = StateFailed
	vm.LastError = "手动销毁"
	vm.SessionID = ""
	diskPath := vm.DiffPath
	p.persistLocked()
	p.mu.Unlock()

	destroyCtx, cancel := context.WithTimeout(context.Background(), p.opts.OpTimeout)
	err := p.backend.Destroy(destroyCtx, name, diskPath, deleteDisk)
	cancel()

	p.mu.Lock()
	delete(p.cleaning, name)
	if err != nil {
		if cur, exists := p.vms[name]; exists {
			cur.LastError = truncateError(err)
			cur.Failures++
			p.consecutiveFailures++
			if p.consecutiveFailures >= 3 {
				p.degraded = true
			}
		}
		p.persistLocked()
		p.mu.Unlock()
		return nil, fmt.Errorf("销毁虚拟机 %s 失败：%w", name, err)
	}
	delete(p.vms, name)
	p.persistLocked()
	p.mu.Unlock()
	if deleteDisk {
		p.removeSessionDir(name)
	}
	p.triggerFill()
	logx.Infof("已删除虚拟机：%s（deleteDisk=%v，耗时 %s）", name, deleteDisk, p.now().Sub(start).Round(time.Millisecond))
	return &DeleteResult{Name: name, DeleteDisk: deleteDisk, Elapsed: p.now().Sub(start)}, nil
}

// Replenish 手动补池：count<=0 表示补到各活动池水位；count>0 表示最多启动 count 台。
func (p *Pool) Replenish(ctx context.Context, count int) (*ReplenishResult, error) {
	if count < 0 {
		return nil, fmt.Errorf("%w：count 不能为负数", ErrInvalidArgument)
	}
	if count == 0 {
		started := p.fillTargets(ctx)
		return &ReplenishResult{Requested: 0, Started: started}, nil
	}
	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池尚未启动")
	}
	capacity := p.opts.MaxVMs - len(p.vms)
	budget := p.opts.MaxConcurrentCreates - p.activeCreates
	if budget > capacity {
		budget = capacity
	}
	if count < budget {
		budget = count
	}
	if budget < 0 {
		budget = 0
	}
	keys := make([]string, 0, len(p.pools))
	for key, ps := range p.pools {
		if !ps.draining {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var names []string
	for i := 0; i < budget && len(keys) > 0; i++ {
		ps := p.pools[keys[i%len(keys)]]
		vm, err := p.reserveVMLocked(ps.config.ImageID, ps.config.GameID, "", StateCreating)
		if err != nil {
			break
		}
		names = append(names, vm.Name)
		p.activeCreates++
	}
	p.mu.Unlock()
	for _, name := range names {
		p.launchCreate(name)
	}
	result := &ReplenishResult{Requested: count, Started: len(names), CapacityLimited: len(names) < count}
	return result, nil
}

func trimSpace(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\n' || s[0] == '\r') {
		s = s[1:]
	}
	for len(s) > 0 && (s[len(s)-1] == ' ' || s[len(s)-1] == '\t' || s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
