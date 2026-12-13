package pool

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var (
	errFakeSoftReset = errors.New("fake 软重置失败")
	errFakeHardReset = errors.New("fake 硬重置失败")
	errFakeDestroy   = errors.New("fake 销毁失败")
)

// newDeployTestPool 构造带多个活动池的测试池；每个池都会写一个假 L0 盘，
// 保证 Start 阶段的 ensureImageDisks 能通过（实际 Hyper-V 由 fakeBackend 模拟）。
func newDeployTestPool(t *testing.T, backend *fakeBackend, max int, pools ...PoolConfig) *testPool {
	t.Helper()
	if backend == nil {
		backend = newFakeBackend()
	}
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	for _, pc := range pools {
		imageDir := filepath.Join(images, pc.ImageID)
		if err := os.MkdirAll(imageDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(imageDir, "system.vhdx"), []byte("fake vhdx"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	opts := Options{
		NodeID:               "node-1",
		Prefix:               "cg",
		VMRoot:               dir,
		ImagesRoot:           images,
		SessionsRoot:         filepath.Join(dir, "sessions"),
		StatePath:            filepath.Join(dir, "pool.json"),
		DefaultImageID:       "win11-base",
		Pools:                pools,
		MaxVMs:               max,
		CPUs:                 2,
		MemoryMB:             2048,
		SwitchName:           "test-switch",
		EnableGPU:            false,
		AutoCreateGameDisk:   true,
		ReconcileInterval:    10 * time.Millisecond,
		HealthInterval:       time.Hour,
		OpTimeout:            2 * time.Second,
		BootTimeout:          time.Second,
		SoftResetTimeout:     500 * time.Millisecond,
		MaxConcurrentCreates: 2,
		HardResetEvery:       20,
		HardResetSessionAge:  2 * time.Hour,
		ColdStartEstimate:    40 * time.Second,
		GuestUser:            "cgadmin",
		GuestPassword:        "secret",
		GuestScriptPath:      `C:\cg\reset-session.ps1`,
	}
	p, err := New(opts, backend)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	t.Cleanup(p.Close)
	return &testPool{pool: p, backend: backend, dir: dir, opts: opts}
}

// vmsByState 返回指定状态的实例快照。
func vmsByState(p *Pool, state string) []VM {
	var out []VM
	for _, vm := range p.List() {
		if vm.State == state {
			out = append(out, vm)
		}
	}
	return out
}

func TestSoftResetReadySkipsAllocated(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 3, PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	tp.waitReady(t, 2)

	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	tp.waitReady(t, 2) // 分配后补池会再创建一台，保持水位 2

	res, err := tp.pool.SoftResetReady(context.Background(), "")
	if err != nil {
		t.Fatalf("SoftResetReady 失败: %v", err)
	}
	if res.SoftReset != 2 || res.HardReset != 0 || res.Failed != 0 || res.SkippedAllocated != 1 {
		t.Fatalf("软重置结果错误: %#v", res)
	}
	if _, _, soft, _, _ := backend.counts(); soft != 2 {
		t.Fatalf("应对 2 台 ready 软重置，实际 soft=%d", soft)
	}
	got, ok := tp.pool.Get(alloc.VM.Name)
	if !ok || got.State != StateAllocated || got.SessionID != "s1" {
		t.Fatalf("allocated 实例不应被 reset 打断: %#v", got)
	}
	for _, vm := range tp.pool.List() {
		switch vm.State {
		case StateReady:
			if vm.Resets != 1 || vm.SessionID != "" {
				t.Fatalf("软重置后 ready 实例状态错误: %#v", vm)
			}
		case StateAllocated:
		default:
			t.Fatalf("不应出现其他状态: %#v", vm)
		}
	}
}

func TestSoftResetReadyImageFilter(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 2,
		PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1},
		PoolConfig{ImageID: "win11-alt", GameID: "default", PrewarmCount: 1},
	)
	tp.waitReady(t, 2)

	res, err := tp.pool.SoftResetReady(context.Background(), "win11-base")
	if err != nil {
		t.Fatalf("SoftResetReady 失败: %v", err)
	}
	if res.SoftReset != 1 || res.SkippedAllocated != 0 {
		t.Fatalf("镜像过滤结果错误: %#v", res)
	}
	if _, _, soft, _, _ := backend.counts(); soft != 1 {
		t.Fatalf("只应重置 win11-base，实际 soft=%d", soft)
	}
	for _, vm := range tp.pool.List() {
		if vm.ImageID == "win11-alt" && vm.Resets != 0 {
			t.Fatalf("其他镜像不应被重置: %#v", vm)
		}
		if vm.ImageID == "win11-base" && vm.Resets != 1 {
			t.Fatalf("目标镜像应被重置: %#v", vm)
		}
	}
}

func TestSoftResetReadyFallsBackToHardReset(t *testing.T) {
	backend := newFakeBackend()
	backend.softResetErr = errFakeSoftReset
	tp := newDeployTestPool(t, backend, 2, PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	tp.waitReady(t, 2)

	res, err := tp.pool.SoftResetReady(context.Background(), "")
	if err != nil {
		t.Fatalf("SoftResetReady 失败: %v", err)
	}
	if res.SoftReset != 0 || res.HardReset != 2 || res.Failed != 0 {
		t.Fatalf("软重置失败应全部转硬重置: %#v", res)
	}
	if _, _, soft, hard, _ := backend.counts(); soft != 0 || hard != 2 {
		t.Fatalf("后端计数错误: soft=%d hard=%d", soft, hard)
	}
	for _, vm := range tp.pool.List() {
		if vm.State != StateReady || vm.Resets != 0 {
			t.Fatalf("硬重置后实例应 ready 且局数清零: %#v", vm)
		}
	}
}

func TestSoftResetReadyFailsWhenHardResetAlsoFails(t *testing.T) {
	backend := newFakeBackend()
	backend.softResetErr = errFakeSoftReset
	backend.hardResetErr = errFakeHardReset
	tp := newDeployTestPool(t, backend, 2, PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	tp.waitReady(t, 2)

	res, err := tp.pool.SoftResetReady(context.Background(), "")
	if err != nil {
		t.Fatalf("SoftResetReady 不应返回整体错误: %v", err)
	}
	if res.Failed != 2 || len(res.FailedVMs) != 2 || res.SoftReset != 0 || res.HardReset != 0 {
		t.Fatalf("双重失败结果错误: %#v", res)
	}
	failed := vmsByState(tp.pool, StateFailed)
	if len(failed) != 2 {
		t.Fatalf("硬重置失败后应标记 failed: %#v", failed)
	}
}

func TestRecycleReadyDestroysAndRebuilds(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 3, PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	tp.waitReady(t, 2)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	tp.waitReady(t, 2)

	oldNames := map[string]bool{}
	for _, vm := range vmsByState(tp.pool, StateReady) {
		oldNames[vm.Name] = true
	}
	res, err := tp.pool.RecycleReady(context.Background(), "")
	if err != nil {
		t.Fatalf("RecycleReady 失败: %v", err)
	}
	if res.Destroyed != 2 || res.Failed != 0 || res.SkippedAllocated != 1 {
		t.Fatalf("重建结果错误: %#v", res)
	}
	if _, _, _, _, destroys := backend.counts(); destroys != 2 {
		t.Fatalf("应销毁 2 台 ready，实际 %d", destroys)
	}
	if _, ok := tp.pool.Get(alloc.VM.Name); !ok {
		t.Fatal("allocated 实例不应被 RecycleReady 销毁")
	}
	for name := range oldNames {
		if _, ok := tp.pool.Get(name); ok {
			t.Fatalf("旧 ready 实例 %s 应已销毁", name)
		}
	}

	// 按池配置重建：等待新的 ready 实例出现，且不是原来的名字。
	tp.waitReady(t, 2)
	for _, vm := range vmsByState(tp.pool, StateReady) {
		if oldNames[vm.Name] {
			t.Fatalf("重建不应复用旧实例名: %s", vm.Name)
		}
	}
}

func TestRecycleReadyImageFilterAndFailure(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 2,
		PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1},
		PoolConfig{ImageID: "win11-alt", GameID: "default", PrewarmCount: 1},
	)
	tp.waitReady(t, 2)

	res, err := tp.pool.RecycleReady(context.Background(), "win11-base")
	if err != nil {
		t.Fatalf("RecycleReady 失败: %v", err)
	}
	if res.Destroyed != 1 || res.Failed != 0 {
		t.Fatalf("镜像过滤结果错误: %#v", res)
	}
	for _, vm := range tp.pool.List() {
		if vm.ImageID == "win11-alt" && vm.State != StateReady {
			t.Fatalf("其他镜像不应被销毁: %#v", vm)
		}
	}

	// 销毁失败：实例保留为 failed，结果计入 Failed，由巡检重试。
	backend.destroyErr = errFakeDestroy
	res, err = tp.pool.RecycleReady(context.Background(), "win11-alt")
	if err != nil {
		t.Fatalf("RecycleReady 不应返回整体错误: %v", err)
	}
	if res.Destroyed != 0 || res.Failed != 1 || len(res.FailedVMs) != 1 {
		t.Fatalf("销毁失败结果错误: %#v", res)
	}
	if failed := vmsByState(tp.pool, StateFailed); len(failed) != 1 || failed[0].ImageID != "win11-alt" {
		t.Fatalf("销毁失败实例应保留 failed: %#v", failed)
	}
}

func TestDrainAllocatedMarksOnlyMatchingAndReleaseDestroys(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 2,
		PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1},
		PoolConfig{ImageID: "win11-alt", GameID: "default", PrewarmCount: 1},
	)
	tp.waitReady(t, 2)
	base, err := tp.pool.Allocate(context.Background(), "s-base", "win11-base", "default")
	if err != nil {
		t.Fatalf("分配 base 失败: %v", err)
	}
	alt, err := tp.pool.Allocate(context.Background(), "s-alt", "win11-alt", "default")
	if err != nil {
		t.Fatalf("分配 alt 失败: %v", err)
	}

	drain, err := tp.pool.DrainAllocated("win11-base")
	if err != nil {
		t.Fatalf("DrainAllocated 失败: %v", err)
	}
	if drain.Marked != 1 || len(drain.VMs) != 1 || drain.VMs[0] != base.VM.Name {
		t.Fatalf("drain 标记错误: %#v", drain)
	}
	got, _ := tp.pool.Get(base.VM.Name)
	if !got.Draining {
		t.Fatalf("目标实例应标记 draining: %#v", got)
	}
	gotAlt, _ := tp.pool.Get(alt.VM.Name)
	if gotAlt.Draining {
		t.Fatalf("其他镜像不应标记 draining: %#v", gotAlt)
	}

	// 重复标记幂等：仍计入 Marked，但不重复加入新标记列表。
	drain, err = tp.pool.DrainAllocated("win11-base")
	if err != nil || drain.Marked != 1 || len(drain.VMs) != 0 {
		t.Fatalf("重复 drain 应幂等: %#v %v", drain, err)
	}

	// draining 实例释放后销毁，不再回到池中复用。
	rel, err := tp.pool.Release(context.Background(), base.VM.Name, true)
	if err != nil {
		t.Fatalf("释放 draining 实例失败: %v", err)
	}
	if rel.Action != "destroy" {
		t.Fatalf("draining 实例释放应销毁: %#v", rel)
	}
	waitFor(t, 3*time.Second, func() bool {
		_, ok := tp.pool.Get(base.VM.Name)
		return !ok
	}, "draining 实例未被销毁")

	// 未标记的实例仍走正常软重置回池。
	relAlt, err := tp.pool.Release(context.Background(), alt.VM.Name, true)
	if err != nil || relAlt.Action != "soft_reset" {
		t.Fatalf("未标记实例应软重置回池: %#v %v", relAlt, err)
	}
}

func TestDrainAllocatedRejectsUnstartedPool(t *testing.T) {
	backend := newFakeBackend()
	tp := newDeployTestPool(t, backend, 1, PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	tp.pool.Close()
	if _, err := tp.pool.DrainAllocated(""); err == nil {
		t.Fatal("关闭后的池应拒绝 drain")
	}
	if _, err := tp.pool.RecycleReady(context.Background(), ""); err == nil {
		t.Fatal("关闭后的池应拒绝重建")
	}
	if _, err := tp.pool.SoftResetReady(context.Background(), ""); err == nil {
		t.Fatal("关闭后的池应拒绝重置")
	}
}
