package pool

// 部署任务（reset / reinstall / update）对预热池的操作：
//
//	SoftResetReady   对任务开始时的 ready 实例执行 guest 软重置，软重置失败转硬重置；
//	RecycleReady     销毁 ready 实例并按当前池配置触发重建；
//	DrainAllocated   把 allocated 实例标记为 draining：本次会话结束后销毁，不再复用。
//
// 设计要点：
//   - 只处理“任务开始时”的快照集合；执行期间不持池锁，避免几十秒的 PowerShell
//     操作阻塞分配/释放，状态迁移都在 p.mu 内完成；
//   - reset 跳过 allocated 实例，避免打断正在游戏的会话；
//   - reinstall/update 先把 allocated 实例标记 draining，会话释放后走销毁路径；
//   - 单台实例失败不阻断其余实例，汇总到结果的 Failed/FailedVMs 由调用方决定任务终态。

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/zeromicro/go-zero/core/logx"
)

// SoftResetResult 软重置 ready 实例的汇总。
type SoftResetResult struct {
	// ImageID 目标镜像；空表示所有活动池。
	ImageID string `json:"imageId"`
	// SoftReset 软重置成功的实例数。
	SoftReset int `json:"softReset"`
	// HardReset 软重置失败后同步硬重置成功的实例数。
	HardReset int `json:"hardReset"`
	// Failed 软重置与硬重置都失败的实例数。
	Failed int `json:"failed"`
	// FailedVMs 失败实例名，便于任务回报中文原因。
	FailedVMs []string `json:"failedVms,omitempty"`
	// SkippedAllocated 因 allocated 而跳过的实例数。
	SkippedAllocated int `json:"skippedAllocated"`
	// Elapsed 总耗时。
	Elapsed time.Duration `json:"-"`
}

// RecycleResult 销毁 ready 实例并触发重建的汇总。
type RecycleResult struct {
	// ImageID 目标镜像；空表示所有活动池。
	ImageID string `json:"imageId"`
	// Destroyed 已成功销毁的实例数。
	Destroyed int `json:"destroyed"`
	// Failed 销毁失败的实例数（记录留在 failed，由巡检重试）。
	Failed int `json:"failed"`
	// FailedVMs 销毁失败的实例名。
	FailedVMs []string `json:"failedVMs,omitempty"`
	// Rebuilding 本次同步触发的补池创建数；实际开机预热在后台完成。
	Rebuilding int `json:"rebuilding"`
	// SkippedAllocated 未销毁、需要等会话释放的 allocated 实例数。
	SkippedAllocated int `json:"skippedAllocated"`
	// Elapsed 总耗时。
	Elapsed time.Duration `json:"-"`
}

// DrainResult allocated 实例的 drain 标记结果。
type DrainResult struct {
	// ImageID 目标镜像；空表示所有活动池。
	ImageID string `json:"imageId"`
	// Marked 处于 draining 的实例数（含此前已标记的）。
	Marked int `json:"marked"`
	// VMs 本次新标记的实例名。
	VMs []string `json:"vms,omitempty"`
}

// SoftResetReady 对 ready 实例执行软重置，allocated 跳过。
//
// imageID 非空时只处理该镜像的实例（reset 任务当前传空，即所有 ready 实例）。
// 软重置失败的实例立即同步硬重置：硬重置成功计入 HardReset，仍失败计入 Failed
// 并把实例置为 failed 交给巡检销毁重建。整体错误只表示池未启动/正在关闭。
func (p *Pool) SoftResetReady(ctx context.Context, imageID string) (*SoftResetResult, error) {
	start := p.now()
	imageID = trimSpace(imageID)
	res := &SoftResetResult{ImageID: imageID}

	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池尚未启动")
	}
	if p.closing {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池正在关闭，拒绝部署任务")
	}
	names := make([]string, 0, len(p.vms))
	for name, vm := range p.vms {
		if imageID != "" && vm.ImageID != imageID {
			continue
		}
		switch vm.State {
		case StateAllocated:
			res.SkippedAllocated++
		case StateReady:
			now := p.now()
			vm.State = StateResetting
			vm.ResetAt = &now
			vm.LastError = ""
			names = append(names, name)
		}
	}
	sort.Strings(names)
	p.persistLocked()
	p.mu.Unlock()

	for i, name := range names {
		if ctxErr := ctx.Err(); ctxErr != nil {
			// 尚未开始的实例只是被置为 resetting，没有执行任何操作，恢复为 ready，
			// 避免池被任务退出卡在 resetting 等巡检超时。
			p.restoreReady(names[i:], "部署任务被取消")
			logx.Infof("部署 reset 任务被取消：%d 台尚未开始的重置已恢复为 ready", len(names)-i)
			break
		}
		if err := p.softReset(ctx, name, "deploy-"+name); err != nil {
			if ctx.Err() != nil {
				// 软重置被取消：实例保持 resetting，交给巡检按超时销毁重建。
				res.Failed++
				res.FailedVMs = append(res.FailedVMs, name)
				continue
			}
			logx.Errorf("部署 reset：实例 %s 软重置失败，转硬重置：%v", name, err)
			if hardErr := p.hardResetNow(ctx, name); hardErr != nil {
				res.Failed++
				res.FailedVMs = append(res.FailedVMs, name)
				logx.Errorf("部署 reset：实例 %s 硬重置失败：%v", name, hardErr)
				continue
			}
			res.HardReset++
			continue
		}
		if p.finishSoftReset(name, true) == nil {
			res.Failed++
			res.FailedVMs = append(res.FailedVMs, name)
			logx.Errorf("部署 reset：实例 %s 软重置后状态已变化，按失败处理", name)
			continue
		}
		res.SoftReset++
	}
	res.Elapsed = p.now().Sub(start)
	logx.Infof("部署 reset 完成：image=%q 软重置=%d 硬重置=%d 失败=%d 跳过 allocated=%d（耗时 %s）",
		imageID, res.SoftReset, res.HardReset, res.Failed, res.SkippedAllocated, res.Elapsed.Round(time.Millisecond))
	return res, nil
}

// RecycleReady 销毁 ready 实例，并按当前池配置触发补池重建。
//
// imageID 非空时只处理该镜像的实例（update）。allocated 实例不销毁，只计入
// SkippedAllocated；调用方应在此之前调用 DrainAllocated，让它们释放后销毁。
// 单台销毁失败只记录到 Failed/FailedVMs，记录保留为 failed 由巡检重试。
func (p *Pool) RecycleReady(ctx context.Context, imageID string) (*RecycleResult, error) {
	start := p.now()
	imageID = trimSpace(imageID)
	res := &RecycleResult{ImageID: imageID}

	p.mu.Lock()
	if !p.started {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池尚未启动")
	}
	if p.closing {
		p.mu.Unlock()
		return nil, errors.New("虚拟机池正在关闭，拒绝部署任务")
	}
	names := make([]string, 0, len(p.vms))
	for name, vm := range p.vms {
		if imageID != "" && vm.ImageID != imageID {
			continue
		}
		switch vm.State {
		case StateAllocated:
			res.SkippedAllocated++
		case StateReady:
			names = append(names, name)
		}
	}
	sort.Strings(names)
	p.mu.Unlock()

	for _, name := range names {
		if ctx.Err() != nil {
			break
		}
		p.mu.Lock()
		vm, ok := p.vms[name]
		if !ok || vm.State != StateReady {
			// 任务开始后已被分配/销毁，跳过即可（不能误删正在服务的实例）。
			p.mu.Unlock()
			continue
		}
		p.markDiscardedLocked(vm, "部署任务：销毁 ready 实例并重建")
		p.cleaning[name] = struct{}{}
		diffPath := vm.DiffPath
		p.persistLocked()
		p.mu.Unlock()

		destroyCtx, cancel := p.opContextWith(ctx, p.opts.OpTimeout)
		err := p.backend.Destroy(destroyCtx, name, diffPath, true)
		cancel()

		p.mu.Lock()
		delete(p.cleaning, name)
		if err != nil {
			if cur, exists := p.vms[name]; exists {
				cur.Failures++
				cur.LastError = truncateError(err)
				p.consecutiveFailures++
				if p.consecutiveFailures >= 3 {
					p.degraded = true
				}
			}
			p.persistLocked()
			p.mu.Unlock()
			res.Failed++
			res.FailedVMs = append(res.FailedVMs, name)
			logx.Errorf("部署重建：销毁实例 %s 失败（留给巡检重试）：%v", name, err)
			continue
		}
		delete(p.vms, name)
		p.persistLocked()
		p.mu.Unlock()
		p.removeSessionDir(name)
		res.Destroyed++
	}

	// 按当前池配置重建：fillTargets 只负责预占 creating 并异步开机，
	// 真正的开机预热在后台完成，可由 /api/pool 观察。
	// 即使没有销毁到 ready 实例也要触发一次：池可能本来就空缺或全部处于 failed。
	if ctx.Err() == nil {
		res.Rebuilding = p.fillTargets(ctx)
		p.triggerFill()
	}
	res.Elapsed = p.now().Sub(start)
	logx.Infof("部署重建完成：image=%q 销毁=%d 失败=%d 触发创建=%d 跳过 allocated=%d（耗时 %s）",
		imageID, res.Destroyed, res.Failed, res.Rebuilding, res.SkippedAllocated, res.Elapsed.Round(time.Millisecond))
	return res, nil
}

// DrainAllocated 把 allocated 实例标记为 draining：会话释放时销毁，不再回到池中复用。
// imageID 非空时只标记该镜像的实例（update）。可重复调用。
func (p *Pool) DrainAllocated(imageID string) (*DrainResult, error) {
	imageID = trimSpace(imageID)
	res := &DrainResult{ImageID: imageID}

	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started {
		return nil, errors.New("虚拟机池尚未启动")
	}
	if p.closing {
		return nil, errors.New("虚拟机池正在关闭，拒绝部署任务")
	}
	changed := false
	for name, vm := range p.vms {
		if vm.State != StateAllocated {
			continue
		}
		if imageID != "" && vm.ImageID != imageID {
			continue
		}
		res.Marked++
		if vm.Draining {
			continue
		}
		vm.Draining = true
		res.VMs = append(res.VMs, name)
		changed = true
	}
	sort.Strings(res.VMs)
	if changed {
		p.persistLocked()
	}
	logx.Infof("部署 drain：image=%q 已标记 allocated=%d（本次新增 %d）", imageID, res.Marked, len(res.VMs))
	return res, nil
}

// hardResetNow 同步硬重置一台 resetting 实例（部署 reset 的降级路径）。
// 与 hardResetAsync 的区别：等待硬重置完成后才返回，便于把真实结果回报给控制面。
func (p *Pool) hardResetNow(ctx context.Context, name string) error {
	p.mu.Lock()
	vm, ok := p.vms[name]
	if !ok || vm.State != StateResetting {
		p.mu.Unlock()
		return fmt.Errorf("虚拟机 %s 状态已变化，跳过硬重置", name)
	}
	_, l1, err := p.resolveImagePaths(vm.ImageID, vm.GameID)
	if err != nil {
		p.mu.Unlock()
		p.failReset(name, err)
		return err
	}
	diffPath := vm.DiffPath
	p.mu.Unlock()

	resetCtx, cancel := p.opContextWith(ctx, p.opts.OpTimeout)
	err = p.backend.HardReset(resetCtx, hyperv.HardResetRequest{VMName: name, L1Path: l1, L2Path: diffPath})
	cancel()
	if err != nil {
		p.failReset(name, err)
		return err
	}

	p.mu.Lock()
	cur, exists := p.vms[name]
	if !exists || cur.State != StateResetting {
		p.mu.Unlock()
		return nil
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
	logx.Infof("部署 reset：实例 %s 硬重置完成", name)
	return nil
}

// restoreReady 把尚未开始执行、仅被置为 resetting 的实例恢复为 ready。
func (p *Pool) restoreReady(names []string, reason string) {
	if len(names) == 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	restored := 0
	for _, name := range names {
		vm, ok := p.vms[name]
		if !ok || vm.State != StateResetting {
			continue
		}
		now := p.now()
		vm.State = StateReady
		vm.ResetAt = nil
		vm.ReadyAt = &now
		vm.LastError = ""
		p.writeSessionStateLocked(vm)
		restored++
	}
	if restored > 0 {
		p.persistLocked()
		logx.Infof("已恢复 %d 台实例为 ready（%s）", restored, reason)
	}
}
