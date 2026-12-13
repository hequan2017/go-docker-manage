package pool

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/zeromicro/go-zero/core/logx"
)

const maxCreateBackoff = 60 * time.Second

// triggerFill 异步触发一次补池；fillRunning 保证同一时间只有一轮。
func (p *Pool) triggerFill() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if !p.started || p.closing {
		p.mu.Unlock()
		return
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		p.fillTargets(ctx)
	}()
}

func (p *Pool) fillLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.opts.ReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			p.fillTargets(ctx)
			cancel()
		}
	}
}

func (p *Pool) healthLoop() {
	defer p.wg.Done()
	ticker := time.NewTicker(p.opts.HealthInterval)
	defer ticker.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-ticker.C:
			ctx, cancel := p.opContext(p.opts.OpTimeout)
			p.reconcileActual(ctx)
			cancel()
		}
	}
}

// fillTargets 按活动池的水位补创建；同时实际创建数不超过 MaxConcurrentCreates。
func (p *Pool) fillTargets(ctx context.Context) int {
	if !p.fillRunning.CompareAndSwap(false, true) {
		return 0
	}
	defer p.fillRunning.Store(false)

	p.mu.Lock()
	if !p.started || p.closing {
		p.mu.Unlock()
		return 0
	}
	if p.now().Before(p.fillPauseUntil) {
		p.mu.Unlock()
		return 0
	}
	capacityLeft := p.opts.MaxVMs - len(p.vms)
	budget := p.opts.MaxConcurrentCreates - p.activeCreates
	if budget > capacityLeft {
		budget = capacityLeft
	}
	if budget <= 0 {
		p.mu.Unlock()
		return 0
	}
	keys := make([]string, 0, len(p.pools))
	for key := range p.pools {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var startNames []string
	for _, key := range keys {
		ps := p.pools[key]
		if ps.draining || ps.config.PrewarmCount <= 0 {
			continue
		}
		ready, creating := 0, 0
		for _, vm := range p.vms {
			if poolKey(vm.ImageID, vm.GameID) != key || vm.SessionID != "" {
				continue
			}
			switch vm.State {
			case StateReady:
				ready++
			case StateCreating:
				creating++
			}
		}
		deficit := ps.config.PrewarmCount - ready - creating
		for deficit > 0 && budget > 0 {
			vm, err := p.reserveVMLocked(ps.config.ImageID, ps.config.GameID, "", StateCreating)
			if err != nil {
				break
			}
			startNames = append(startNames, vm.Name)
			deficit--
			budget--
			p.activeCreates++
		}
	}
	p.mu.Unlock()

	for _, name := range startNames {
		p.launchCreate(name)
	}
	return len(startNames)
}

// reserveVMLocked 预留一条虚拟机记录并立即落盘；调用方持有 p.mu。
func (p *Pool) reserveVMLocked(imageID, gameID, sessionID, state string) (*VM, error) {
	if len(p.vms) >= p.opts.MaxVMs {
		return nil, ErrPoolFull
	}
	name := p.nextNameLocked()
	now := p.now()
	vm := &VM{
		Name:      name,
		ImageID:   imageID,
		GameID:    gameID,
		State:     state,
		DiffPath:  p.diskPath(name),
		CreatedAt: now,
		SessionID: sessionID,
		CPUs:      p.opts.CPUs,
		MemoryMB:  p.opts.MemoryMB,
	}
	p.vms[name] = vm
	if err := p.saveLocked(); err != nil {
		delete(p.vms, name)
		return nil, fmt.Errorf("持久化池状态失败：%w", err)
	}
	p.writeSessionStateLocked(vm)
	return vm, nil
}

func (p *Pool) nextNameLocked() string {
	slug := slugify(p.opts.NodeID)
	for {
		n := p.seq.Add(1)
		name := fmt.Sprintf("%s-%s-%04d", p.opts.Prefix, slug, n)
		if _, exists := p.vms[name]; !exists {
			return name
		}
	}
}

// launchCreate 为已预留的 creating 记录启动创建协程。
func (p *Pool) launchCreate(name string) {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok || vm.State != StateCreating || p.closing {
		p.releaseCreateSlotLocked()
		p.mu.Unlock()
		return
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		p.runCreate(name)
		p.triggerFill()
	}()
}

// releaseCreateSlotLocked 归还一个并发创建名额；调用方必须持有 p.mu。
// 名额在虚拟机离开 creating 状态时立即归还（而不是等协程退出），
// 否则刚创建完成的瞬间 fillTargets/Replenish 会误判没有并发额度而少补实例。
func (p *Pool) releaseCreateSlotLocked() {
	if p.activeCreates > 0 {
		p.activeCreates--
	}
}

func (p *Pool) runCreate(name string) {
	select {
	case p.createSem <- struct{}{}:
	case <-p.stopCh:
		p.mu.Lock()
		p.releaseCreateSlotLocked()
		p.mu.Unlock()
		return
	}
	defer func() { <-p.createSem }()

	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok || vm.State != StateCreating {
		p.releaseCreateSlotLocked()
		p.mu.Unlock()
		return
	}
	snapshot := *vm
	p.mu.Unlock()

	start := p.now()
	l0, l1, err := p.resolveImagePaths(snapshot.ImageID, snapshot.GameID)
	if err != nil {
		p.failCreate(name, err)
		return
	}
	ctx, cancel := p.opContext(p.opts.OpTimeout)
	defer cancel()
	spec := hyperv.VMSpec{
		Name:       snapshot.Name,
		ImageID:    snapshot.ImageID,
		GameID:     snapshot.GameID,
		L0Path:     l0,
		L1Path:     l1,
		L2Path:     snapshot.DiffPath,
		CPUs:       snapshot.CPUs,
		MemoryMB:   snapshot.MemoryMB,
		SwitchName: p.opts.SwitchName,
		EnableGPU:  p.opts.EnableGPU,
	}
	if err := p.backend.Create(ctx, spec); err != nil {
		p.failCreate(name, err)
		return
	}
	if err := p.backend.WaitBoot(ctx, name); err != nil {
		p.failCreate(name, err)
		return
	}

	p.mu.Lock()
	cur, ok := p.vms[name]
	if !ok || cur.State != StateCreating {
		p.releaseCreateSlotLocked()
		p.mu.Unlock()
		return
	}
	now := p.now()
	cur.LastError = ""
	cur.ReadyAt = &now
	if cur.SessionID != "" {
		cur.State = StateAllocated
		cur.AllocatedAt = &now
		cur.Resets = 0
	} else {
		cur.State = StateReady
	}
	p.consecutiveFailures = 0
	p.degraded = false
	p.releaseCreateSlotLocked()
	p.persistLocked()
	p.writeSessionStateLocked(cur)
	p.mu.Unlock()
	logx.Infof("虚拟机创建成功：%s（image=%s game=%s session=%q 耗时=%s）", name, snapshot.ImageID, snapshot.GameID, snapshot.SessionID, p.now().Sub(start).Round(time.Millisecond))
}

func (p *Pool) failCreate(name string, cause error) {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.releaseCreateSlotLocked()
		p.mu.Unlock()
		return
	}
	vm.State = StateFailed
	vm.Failures++
	vm.LastError = truncateError(cause)
	failures := vm.Failures
	p.consecutiveFailures++
	if p.consecutiveFailures >= 3 {
		p.degraded = true
	}
	backoff := time.Duration(p.consecutiveFailures) * 5 * time.Second
	if backoff > maxCreateBackoff {
		backoff = maxCreateBackoff
	}
	if backoff < 5*time.Second {
		backoff = 5 * time.Second
	}
	p.fillPauseUntil = p.now().Add(backoff)
	p.releaseCreateSlotLocked()
	p.persistLocked()
	p.writeSessionStateLocked(vm)
	p.mu.Unlock()
	logx.Errorf("虚拟机创建失败：%s（第 %d 次）：%v", name, failures, cause)
}

// reconcileActual 对照 Hyper-V 实际状态，处理异常 VM、draining 池和孤儿 VM。
func (p *Pool) reconcileActual(ctx context.Context) {
	p.reconcileMu.Lock()
	defer p.reconcileMu.Unlock()
	infos, err := p.backend.List(ctx, p.vmPrefix())
	if err != nil {
		logx.Errorf("巡检 Hyper-V 虚拟机失败，跳过本轮：%v", err)
		return
	}
	states := make(map[string]string, len(infos))
	for _, info := range infos {
		states[info.Name] = info.State
	}

	p.mu.Lock()
	var cleanupNames []string
	var verifyNames []string
	var orphans []string
	for name, vm := range p.vms {
		if _, exists := states[name]; !exists {
			switch vm.State {
			case StateReady, StateAllocated, StateFailed:
				p.markFailedLocked(vm, "Hyper-V 中已找不到该虚拟机")
				cleanupNames = append(cleanupNames, name)
			case StateCreating, StateResetting:
				if p.now().Sub(p.stateEnteredAtLocked(vm)) > p.opts.OpTimeout {
					p.markFailedLocked(vm, "创建/重置超时，Hyper-V 中找不到虚拟机")
					cleanupNames = append(cleanupNames, name)
				}
			}
			continue
		}
		st := states[name]
		draining := p.isDrainingLocked(vm.ImageID, vm.GameID)
		switch vm.State {
		case StateReady:
			if st != hyperv.VMStateRunning {
				p.markFailedLocked(vm, "ready 虚拟机未运行（状态 "+st+"）")
				cleanupNames = append(cleanupNames, name)
				continue
			}
			if draining {
				p.markDiscardedLocked(vm, "预热池已 draining，回收旧镜像实例")
				cleanupNames = append(cleanupNames, name)
				continue
			}
			verifyNames = append(verifyNames, name)
		case StateAllocated:
			if st != hyperv.VMStateRunning {
				p.markFailedLocked(vm, "allocated 虚拟机未运行（状态 "+st+"）")
				cleanupNames = append(cleanupNames, name)
			}
		case StateCreating, StateResetting:
			if p.now().Sub(p.stateEnteredAtLocked(vm)) > p.opts.OpTimeout {
				p.markFailedLocked(vm, "创建/重置超时")
				cleanupNames = append(cleanupNames, name)
			}
		case StateFailed:
			cleanupNames = append(cleanupNames, name)
		}
	}
	for name := range states {
		if _, known := p.vms[name]; !known {
			orphans = append(orphans, name)
		}
	}
	p.persistLocked()
	p.mu.Unlock()

	// ready 虚拟机额外做一次 Integration Services Heartbeat 校验。
	for _, name := range verifyNames {
		if ctx.Err() != nil {
			break
		}
		ok, hbErr := p.backend.Heartbeat(ctx, name)
		if hbErr != nil {
			logx.Errorf("探测虚拟机 %s 心跳失败：%v", name, hbErr)
			continue
		}
		if ok {
			continue
		}
		p.mu.Lock()
		if vm, exists := p.vms[name]; exists && vm.State == StateReady {
			p.markFailedLocked(vm, "ready 虚拟机 Integration Services Heartbeat 未就绪")
			p.persistLocked()
		}
		p.mu.Unlock()
		cleanupNames = append(cleanupNames, name)
	}

	for _, name := range dedupe(cleanupNames) {
		p.cleanupVM(name)
	}
	for _, name := range orphans {
		p.cleanupOrphan(ctx, name)
	}
	p.triggerFill()
}

// spawn 在池未关闭时启动一个受 wg 跟踪的后台任务。
func (p *Pool) spawn(fn func()) bool {
	p.mu.Lock()
	if !p.started || p.closing {
		p.mu.Unlock()
		return false
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		fn()
	}()
	return true
}

func (p *Pool) spawnCleanup(name string) {
	p.spawn(func() { p.cleanupVM(name) })
}

func (p *Pool) markFailedLocked(vm *VM, reason string) {
	if vm.State == StateFailed {
		vm.LastError = reason
		return
	}
	vm.State = StateFailed
	vm.Failures++
	vm.LastError = reason
	p.consecutiveFailures++
	if p.consecutiveFailures >= 3 {
		p.degraded = true
	}
	// 会话已不可用；保留 sessionId 便于控制面排查，记录稍后由巡检清理。
	logx.Errorf("虚拟机 %s 标记为 failed：%s", vm.Name, reason)
}

// markDiscardedLocked 把实例标记为待销毁，但不计入失败/降级（正常丢弃、draining 等）。
func (p *Pool) markDiscardedLocked(vm *VM, reason string) {
	vm.State = StateFailed
	vm.LastError = reason
	logx.Infof("虚拟机 %s 进入待销毁：%s", vm.Name, reason)
}

// cleanupVM 销毁 failed 记录并删除会话盘，成功后移除记录；失败保留给下一轮巡检重试。
func (p *Pool) cleanupVM(name string) {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		delete(p.cleaning, name)
		p.mu.Unlock()
		return
	}
	if vm.State != StateFailed && vm.State != StateCreating && vm.State != StateResetting {
		delete(p.cleaning, name)
		p.mu.Unlock()
		return
	}
	if _, busy := p.cleaning[name]; busy {
		p.mu.Unlock()
		return
	}
	p.cleaning[name] = struct{}{}
	diskPath := vm.DiffPath
	p.mu.Unlock()

	start := p.now()
	ctx, cancel := p.opContext(p.opts.OpTimeout)
	err := p.backend.Destroy(ctx, name, diskPath, true)
	cancel()

	p.mu.Lock()
	delete(p.cleaning, name)
	cur, exists := p.vms[name]
	if err != nil {
		if exists {
			cur.Failures++
			cur.LastError = truncateError(err)
			p.consecutiveFailures++
			if p.consecutiveFailures >= 3 {
				p.degraded = true
			}
		}
		p.persistLocked()
		p.mu.Unlock()
		logx.Errorf("销毁虚拟机 %s 失败（将在下轮巡检重试）：%v", name, err)
		return
	}
	delete(p.vms, name)
	p.persistLocked()
	p.mu.Unlock()
	p.removeSessionDir(name)
	logx.Infof("已销毁异常虚拟机：%s（耗时 %s）", name, p.now().Sub(start).Round(time.Millisecond))
	p.triggerFill()
}

// cleanupOrphan 销毁不在 pool.json 中的同前缀虚拟机（上一次异常退出遗留）。
func (p *Pool) cleanupOrphan(ctx context.Context, name string) {
	diskPath := p.diskPath(name)
	if err := p.backend.Destroy(ctx, name, diskPath, true); err != nil {
		logx.Errorf("清理孤儿虚拟机 %s 失败：%v", name, err)
		return
	}
	p.removeSessionDir(name)
	logx.Infof("已清理孤儿虚拟机：%s", name)
}

// hardResetAsync 后台执行硬重置，把 resetting 的虚拟机恢复为 ready。
func (p *Pool) hardResetAsync(name string) {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok || vm.State != StateResetting {
		p.mu.Unlock()
		return
	}
	snapshot := *vm
	if p.closing {
		p.mu.Unlock()
		return
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		_, l1, err := p.resolveImagePaths(snapshot.ImageID, snapshot.GameID)
		if err != nil {
			p.failReset(name, err)
			return
		}
		ctx, cancel := p.opContext(p.opts.OpTimeout)
		defer cancel()
		start := p.now()
		if err := p.backend.HardReset(ctx, hyperv.HardResetRequest{VMName: name, L1Path: l1, L2Path: snapshot.DiffPath}); err != nil {
			p.failReset(name, err)
			return
		}
		p.mu.Lock()
		cur, exists := p.vms[name]
		if !exists || cur.State != StateResetting {
			p.mu.Unlock()
			return
		}
		now := p.now()
		cur.State = StateReady
		cur.SessionID = ""
		cur.AllocatedAt = nil
		cur.ReadyAt = &now
		cur.ResetAt = nil
		cur.Resets = 0
		cur.LastError = ""
		p.consecutiveFailures = 0
		p.degraded = false
		p.persistLocked()
		p.writeSessionStateLocked(cur)
		p.mu.Unlock()
		logx.Infof("硬重置完成：%s（耗时 %s）", name, p.now().Sub(start).Round(time.Millisecond))
		p.triggerFill()
	}()
}

func (p *Pool) failReset(name string, cause error) {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok {
		p.mu.Unlock()
		return
	}
	vm.State = StateFailed
	vm.Failures++
	vm.LastError = truncateError(cause)
	p.consecutiveFailures++
	if p.consecutiveFailures >= 3 {
		p.degraded = true
	}
	p.persistLocked()
	p.writeSessionStateLocked(vm)
	p.mu.Unlock()
	logx.Errorf("硬重置失败：%s：%v（将在巡检中销毁重建）", name, cause)
	p.triggerFill()
}

// stateEnteredAtLocked 返回虚拟机进入当前状态的起始时间。
// creating 用 CreatedAt（预留记录时写入）；resetting 必须用 ResetAt，
// 否则复用实例的 CreatedAt 可能在几小时前，正常硬重置会被巡检误判为超时并销毁。
// 调用方必须持有 p.mu。
func (p *Pool) stateEnteredAtLocked(vm *VM) time.Time {
	if vm.State == StateResetting && vm.ResetAt != nil {
		return *vm.ResetAt
	}
	return vm.CreatedAt
}

func (p *Pool) vmPrefix() string {
	return p.opts.Prefix + "-"
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "node"
	}
	return out
}

func truncateError(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	runes := []rune(s)
	if len(runes) > 500 {
		return string(runes[:500]) + "…"
	}
	return s
}

func dedupe(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out
}
