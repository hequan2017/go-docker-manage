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
	if p.closing {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池正在关闭，拒绝分配")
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
		// draining 实例即将销毁，绝不能再分配给新会话。
		if vm.State != StateReady || vm.Draining || vm.ImageID != imageID || vm.GameID != gameID {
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
//
// 幂等与异常路径（控制面重试/延迟请求都依赖这些语义）：
//   - 已回到 ready 的实例重复释放返回 action=noop，不会再次重置（实例可能已被下一个会话复用）；
//   - creating 中的实例释放只解除会话绑定，创建完成后回到 ready，避免池被已放弃的会话永久占用；
//   - resetting 中的实例重复释放返回 action=reset_in_progress，不触发第二次重置。
func (p *Pool) Release(ctx context.Context, name string, reset bool) (*ReleaseResult, error) {
	return p.release(ctx, name, reset, "")
}

// ReleaseSession 带期望会话标识的释放：sessionID 非空时校验虚拟机归属，
// 避免控制面延迟到达的释放请求误伤已经复用同一实例的新会话。
func (p *Pool) ReleaseSession(ctx context.Context, name string, reset bool, sessionID string) (*ReleaseResult, error) {
	return p.release(ctx, name, reset, sessionID)
}

// ReleaseBySession 按会话号查找并释放虚拟机，供控制面在分配超时/502 拿不到 vmName 时兜底回收。
//
// 背景：控制面 POST /api/vms 在网络超时或网关 5xx 时无法得知节点是否已完成分配，
// 节点侧可能已经把实例置为 allocated 且绑定了 sessionId，但控制面没有 vmName 可以调用
// POST /api/vms/{name}/release，实例就会一直停在 allocated 无人释放。
//
// 幂等语义：
//   - 找不到绑定该会话的虚拟机返回 ErrVMNotFound（HTTP 404）；说明已释放或从未分配；
//   - 已回到 ready 返回 action=noop；
//   - 正在重置返回 reset_in_progress，不会触发第二次重置；
//   - reset=false 时丢弃会话盘并销毁重建，与其他释放接口一致。
func (p *Pool) ReleaseBySession(ctx context.Context, sessionID string, reset bool) (*ReleaseResult, error) {
	start := p.now()
	sessionID = trimSpace(sessionID)
	if sessionID == "" {
		return nil, fmt.Errorf("%w：sessionId 不能为空", ErrInvalidArgument)
	}
	if len(sessionID) > 128 {
		return nil, fmt.Errorf("%w：sessionId 长度不能超过 128", ErrInvalidArgument)
	}

	p.mu.Lock()
	name := ""
	for _, vm := range p.vms {
		if vm.SessionID == sessionID {
			name = vm.Name
			break
		}
	}
	p.mu.Unlock()
	if name == "" {
		return nil, fmt.Errorf("%w：没有绑定会话 %s 的虚拟机", ErrVMNotFound, sessionID)
	}

	// 查找与释放之间实例可能已被释放并复用给新会话：带期望会话标识调用，
	// 归属不一致时按“该会话的虚拟机已不存在”处理，绝不误伤新会话。
	result, err := p.release(ctx, name, reset, sessionID)
	if errors.Is(err, ErrSessionMismatch) {
		return nil, fmt.Errorf("%w：会话 %s 的虚拟机已释放", ErrVMNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	if result != nil {
		result.Elapsed = p.now().Sub(start)
	}
	return result, nil
}

func (p *Pool) release(ctx context.Context, name string, reset bool, expectSessionID string) (*ReleaseResult, error) {
	start := p.now()
	name = trimSpace(name)
	expectSessionID = trimSpace(expectSessionID)
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s", ErrVMNotFound, name)
	}
	if expectSessionID != "" && vm.SessionID != "" && vm.SessionID != expectSessionID {
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s 当前属于会话 %s，请求的是 %s", ErrSessionMismatch, name, vm.SessionID, expectSessionID)
	}
	switch vm.State {
	case StateFailed:
		p.mu.Unlock()
		return nil, fmt.Errorf("%w：%s 已处于 failed，请调用 DELETE 销毁重建", ErrVMBusy, name)
	case StateCreating:
		if vm.SessionID == "" {
			// 预热创建中的实例没有会话绑定，释放视为空操作。
			result := *vm
			p.mu.Unlock()
			return &ReleaseResult{VM: result, Action: "noop", Elapsed: p.now().Sub(start)}, nil
		}
		// 冷启动排队期间控制面可能已放弃会话：解除绑定，创建完成后回到 ready。
		vm.SessionID = ""
		vm.LastError = ""
		p.persistLocked()
		p.writeSessionStateLocked(vm)
		result := *vm
		p.mu.Unlock()
		logx.Infof("释放创建中的虚拟机 %s：已解除会话绑定，创建完成后回到池中", name)
		return &ReleaseResult{VM: result, Action: "cancel_create", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	case StateResetting:
		// 重置已在进行（重复释放/并发释放）：直接返回，不触发第二次重置。
		result := *vm
		p.mu.Unlock()
		return &ReleaseResult{VM: result, Action: "reset_in_progress", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	draining := p.isDrainingLocked(vm.ImageID, vm.GameID) || vm.Draining
	if vm.State == StateReady && !draining {
		// 重复释放：实例已经回到池中（也可能刚被下一个会话复用），不能再重置或销毁。
		result := *vm
		p.mu.Unlock()
		return &ReleaseResult{VM: result, Action: "noop", Elapsed: p.now().Sub(start)}, nil
	}
	sessionID := vm.SessionID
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
		now := p.now()
		vm.State = StateResetting
		vm.ResetAt = &now
		vm.LastError = ""
		p.persistLocked()
		result := *vm
		p.mu.Unlock()
		p.hardResetAsync(name)
		return &ReleaseResult{VM: result, Action: "hard_reset", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	now := p.now()
	vm.State = StateResetting
	vm.ResetAt = &now
	vm.LastError = ""
	p.persistLocked()
	p.mu.Unlock()

	if err := p.softReset(ctx, name, sessionID); err != nil {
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
	name = trimSpace(name)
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
	now := p.now()
	vm.State = StateResetting
	vm.ResetAt = &now
	vm.LastError = ""
	p.persistLocked()
	result := *vm
	p.mu.Unlock()

	if hard {
		p.hardResetAsync(name)
		return &ReleaseResult{VM: result, Action: "hard_reset", Accepted: true, Elapsed: p.now().Sub(start)}, nil
	}
	if err := p.softReset(ctx, name, sessionID); err != nil {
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

func (p *Pool) softReset(ctx context.Context, name, sessionID string) error {
	if trimSpace(sessionID) == "" {
		// 管理端对 ready 实例执行重置时没有会话 ID，guest 脚本仍需要一个日志标识。
		sessionID = "manual-" + name
	}
	if ctx == nil {
		ctx = p.ctx
	}
	// 同时受调用方超时、软重置超时与池关闭信号约束。
	ctx, cancel := context.WithTimeout(ctx, p.opts.SoftResetTimeout)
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
	vm.ResetAt = nil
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

	destroyCtx, cancel := p.opContext(p.opts.OpTimeout)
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
	if !p.started || p.closing {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池尚未启动或正在关闭")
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
