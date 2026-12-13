package pool

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// TestResetTimeoutUsesResetAt 复用实例的 CreatedAt 可能是几小时前，
// 巡检判定“重置超时”必须以 ResetAt 为准，否则正常硬重置会被误判并销毁。
func TestResetTimeoutUsesResetAt(t *testing.T) {
	tp := newTestPool(t, 1, 2)
	vm := tp.pool.List()[0]
	now := time.Now()
	tp.pool.mu.Lock()
	target := tp.pool.vms[vm.Name]
	target.CreatedAt = now.Add(-time.Hour)
	target.State = StateResetting
	target.ResetAt = &now
	target.SessionID = "s1"
	tp.pool.mu.Unlock()

	tp.pool.reconcileActual(context.Background())
	if got, ok := tp.pool.Get(vm.Name); !ok || got.State != StateResetting {
		t.Fatalf("刚进入 resetting 的实例不应被巡检判超时: %#v", got)
	}

	// ResetAt 过期后才应判定重置超时并销毁重建。
	expired := now.Add(-time.Hour)
	tp.pool.mu.Lock()
	tp.pool.vms[vm.Name].ResetAt = &expired
	tp.pool.mu.Unlock()
	tp.pool.reconcileActual(context.Background())
	waitFor(t, 3*time.Second, func() bool {
		_, ok := tp.pool.Get(vm.Name)
		return !ok
	}, "重置超时实例未被销毁")
}

// TestReleaseDuplicateIsNoop 重复释放同一台已回池的实例不应再软重置一次。
func TestReleaseDuplicateIsNoop(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	first, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatal(err)
	}
	if first.Action != "soft_reset" || first.Accepted {
		t.Fatalf("第一次释放应同步软重置: %#v", first)
	}
	second, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("重复释放应幂等，实际 %v", err)
	}
	if second.Action != "noop" || second.Accepted {
		t.Fatalf("重复释放应返回 noop: %#v", second)
	}
	_, _, soft, _, _ := tp.backend.counts()
	if soft != 1 {
		t.Fatalf("重复释放不应再次软重置，soft=%d", soft)
	}
	got, ok := tp.pool.Get(alloc.VM.Name)
	if !ok || got.State != StateReady || got.SessionID != "" || got.Resets != 1 {
		t.Fatalf("重复释放后状态错误: %#v", got)
	}
}

// TestDelayedReleaseSessionMismatch 延迟到达的释放请求不能误伤已经复用同一实例的新会话。
func TestDelayedReleaseSessionMismatch(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	first, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tp.pool.Release(context.Background(), first.VM.Name, true); err != nil {
		t.Fatal(err)
	}
	second, err := tp.pool.Allocate(context.Background(), "s2", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	if second.VM.Name != first.VM.Name {
		t.Fatalf("应复用同一台实例: %s/%s", first.VM.Name, second.VM.Name)
	}
	_, err = tp.pool.ReleaseSession(context.Background(), first.VM.Name, true, "s1")
	if !errors.Is(err, ErrSessionMismatch) {
		t.Fatalf("会话不一致的释放应被拒绝，实际 %v", err)
	}
	got, ok := tp.pool.Get(second.VM.Name)
	if !ok || got.State != StateAllocated || got.SessionID != "s2" {
		t.Fatalf("拒绝释放后新会话的实例不应被改动: %#v", got)
	}
	// 带正确会话标识的释放仍然生效。
	result, err := tp.pool.ReleaseSession(context.Background(), second.VM.Name, true, "s2")
	if err != nil || result.Action != "soft_reset" {
		t.Fatalf("正确会话标识的释放失败: %#v %v", result, err)
	}
}

// TestReleaseDuringCreateKeepsVMPooled 冷启动排队期间释放会话时，
// 实例必须解除绑定并在创建完成后回到 ready，不能被已放弃的会话永久占用。
func TestReleaseDuringCreateKeepsVMPooled(t *testing.T) {
	backend := newFakeBackend()
	gate := make(chan struct{})
	backend.setCreateWait(gate)
	tp := newTestPoolWith(t, 0, 1, nil, backend)

	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil || !alloc.Queued {
		t.Fatalf("池空应排队: %#v %v", alloc, err)
	}
	result, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("创建中释放失败: %v", err)
	}
	if result.Action != "cancel_create" || !result.Accepted {
		t.Fatalf("创建中释放应解除绑定: %#v", result)
	}
	close(gate)
	waitFor(t, 3*time.Second, func() bool {
		got, ok := tp.pool.Get(alloc.VM.Name)
		return ok && got.State == StateReady && got.SessionID == ""
	}, "创建完成后实例未回到 ready")
	if stats := tp.pool.Stats(); stats.Allocated != 0 || stats.Ready != 1 {
		t.Fatalf("释放后不应残留 allocated: %#v", stats)
	}
}

// TestReleaseBySessionAllocated 控制面分配超时拿不到 vmName 时，按 sessionId 找到 allocated 实例并释放回池。
func TestReleaseBySessionAllocated(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	result, err := tp.pool.ReleaseBySession(context.Background(), "s1", true)
	if err != nil {
		t.Fatalf("按会话释放失败: %v", err)
	}
	if result.Action != "soft_reset" || result.Accepted {
		t.Fatalf("allocated 实例应同步软重置: %#v", result)
	}
	if result.VM.Name != alloc.VM.Name || result.VM.State != StateReady || result.VM.SessionID != "" {
		t.Fatalf("释放后状态错误: %#v", result.VM)
	}
	if _, _, soft, _, _ := tp.backend.counts(); soft != 1 {
		t.Fatalf("应只软重置一次，soft=%d", soft)
	}
	// 幂等：实例已回池且解除绑定，再次按同一会话释放应返回 404 语义的 ErrVMNotFound。
	if _, err := tp.pool.ReleaseBySession(context.Background(), "s1", true); !errors.Is(err, ErrVMNotFound) {
		t.Fatalf("重复按会话释放应返回 ErrVMNotFound，实际 %v", err)
	}
}

// TestReleaseBySessionCreating 冷启动排队期间按会话释放：解除绑定，创建完成后回 ready。
func TestReleaseBySessionCreating(t *testing.T) {
	backend := newFakeBackend()
	gate := make(chan struct{})
	backend.setCreateWait(gate)
	tp := newTestPoolWith(t, 0, 1, nil, backend)

	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil || !alloc.Queued || alloc.VM.State != StateCreating {
		t.Fatalf("池空应返回 creating 排队: %#v %v", alloc, err)
	}
	result, err := tp.pool.ReleaseBySession(context.Background(), "s1", true)
	if err != nil {
		t.Fatalf("创建中按会话释放失败: %v", err)
	}
	if result.Action != "cancel_create" || !result.Accepted {
		t.Fatalf("创建中应按会话解除绑定: %#v", result)
	}
	close(gate)
	waitFor(t, 3*time.Second, func() bool {
		got, ok := tp.pool.Get(alloc.VM.Name)
		return ok && got.State == StateReady && got.SessionID == ""
	}, "按会话释放后实例未回到 ready")
	if stats := tp.pool.Stats(); stats.Allocated != 0 || stats.Ready != 1 {
		t.Fatalf("释放后不应残留 allocated: %#v", stats)
	}
}

// TestReleaseBySessionReadyNoop 实例已回池（哪怕残留 sessionId）时按会话释放是空操作，不能再重置。
func TestReleaseBySessionReadyNoop(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	vm := tp.pool.List()[0]
	tp.pool.mu.Lock()
	tp.pool.vms[vm.Name].SessionID = "stale-session"
	tp.pool.mu.Unlock()

	result, err := tp.pool.ReleaseBySession(context.Background(), "stale-session", true)
	if err != nil {
		t.Fatalf("已 ready 实例按会话释放失败: %v", err)
	}
	if result.Action != "noop" || result.Accepted {
		t.Fatalf("已 ready 应返回 noop: %#v", result)
	}
	if _, _, soft, _, _ := tp.backend.counts(); soft != 0 {
		t.Fatalf("noop 不应触发软重置，soft=%d", soft)
	}
	if got, ok := tp.pool.Get(vm.Name); !ok || got.State != StateReady {
		t.Fatalf("noop 后实例状态不应变化: %#v", got)
	}
}

// TestReleaseBySessionNotFound 没有绑定该会话的实例（或 sessionId 非法）时返回可判别的错误。
func TestReleaseBySessionNotFound(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	if _, err := tp.pool.ReleaseBySession(context.Background(), "missing-session", true); !errors.Is(err, ErrVMNotFound) {
		t.Fatalf("未绑定的会话应返回 ErrVMNotFound，实际 %v", err)
	}
	if _, err := tp.pool.ReleaseBySession(context.Background(), "  ", true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("空 sessionId 应返回 ErrInvalidArgument，实际 %v", err)
	}
	if stats := tp.pool.Stats(); stats.Ready != 1 || stats.Allocated != 0 {
		t.Fatalf("未命中的释放不应改变池状态: %#v", stats)
	}
}

// TestReleaseBySessionResetFalseDestroys reset=false 时按会话直接丢弃重建，与按名释放语义一致。
func TestReleaseBySessionResetFalseDestroys(t *testing.T) {
	tp := newTestPool(t, 1, 2)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	result, err := tp.pool.ReleaseBySession(context.Background(), "s1", false)
	if err != nil {
		t.Fatalf("reset=false 按会话释放失败: %v", err)
	}
	if result.Action != "destroy" || !result.Accepted {
		t.Fatalf("reset=false 应销毁: %#v", result)
	}
	waitFor(t, 3*time.Second, func() bool {
		for _, vm := range tp.pool.List() {
			if vm.Name == alloc.VM.Name {
				return false
			}
		}
		return tp.pool.Stats().Ready == 1
	}, "reset=false 后旧实例未销毁或预热未补齐")
}

// TestCloseCancelsInflightCreate 验证 Close 会取消后台创建，
// 避免服务停止时被命令超时拖住并遗留 pool.json.lock。
func TestCloseCancelsInflightCreate(t *testing.T) {
	backend := newFakeBackend()
	gate := make(chan struct{}) // 不关闭：只能靠池上下文取消
	backend.setCreateWait(gate)
	tp := newTestPoolWith(t, 0, 1, func(o *Options) { o.OpTimeout = 30 * time.Second }, backend)
	if _, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		tp.pool.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close 未及时取消后台创建")
	}
	if _, err := os.Stat(tp.opts.StatePath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("关闭后锁文件应删除: %v", err)
	}
}

// TestAllocateAndReplenishRejectedAfterClose 关闭中的池不再接受新分配/补池。
func TestAllocateAndReplenishRejectedAfterClose(t *testing.T) {
	tp := newTestPool(t, 0, 2)
	tp.pool.Close()
	if _, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default"); err == nil {
		t.Fatal("关闭后不应允许分配")
	}
	if _, err := tp.pool.Replenish(context.Background(), 1); err == nil {
		t.Fatal("关闭后不应允许补池")
	}
}
