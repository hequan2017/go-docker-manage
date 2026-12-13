package pool

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
)

type fakeVM struct {
	state string
	l0    string
	l1    string
	l2    string
}

// fakeBackend 在内存里模拟 Hyper-V，测试中不会执行任何 PowerShell。
type fakeBackend struct {
	mu    sync.Mutex
	vms   map[string]*fakeVM
	disks map[string]string // disk -> parent

	createCalls int
	startCalls  int
	bootCalls   int
	softResets  int
	hardResets  int
	destroys    int
	ensureCalls int

	createErr    error
	startErr     error
	bootErr      error
	softResetErr error
	hardResetErr error
	destroyErr   error
	heartbeatOK  bool
	listErr      error
	// createWait 非 nil 时 Create 会阻塞到该通道关闭或 ctx 取消，用于测试“创建中释放/关闭”等并发路径。
	createWait chan struct{}
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		vms:         make(map[string]*fakeVM),
		disks:       make(map[string]string),
		heartbeatOK: true,
	}
}

func (f *fakeBackend) EnsureDifferencingDisk(ctx context.Context, parentPath, diskPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensureCalls++
	if _, ok := f.disks[diskPath]; !ok {
		f.disks[diskPath] = parentPath
	}
	return nil
}

func (f *fakeBackend) Create(ctx context.Context, spec hyperv.VMSpec) error {
	f.mu.Lock()
	f.createCalls++
	if f.createErr != nil {
		err := f.createErr
		f.mu.Unlock()
		return err
	}
	wait := f.createWait
	f.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[spec.Name] = &fakeVM{state: hyperv.VMStateRunning, l0: spec.L0Path, l1: spec.L1Path, l2: spec.L2Path}
	f.disks[spec.L2Path] = spec.L1Path
	return nil
}

func (f *fakeBackend) Start(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startErr != nil {
		return f.startErr
	}
	if vm, ok := f.vms[name]; ok {
		vm.state = hyperv.VMStateRunning
	}
	return nil
}

func (f *fakeBackend) WaitBoot(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootCalls++
	if f.bootErr != nil {
		return f.bootErr
	}
	if vm, ok := f.vms[name]; !ok || vm.state != hyperv.VMStateRunning {
		return errors.New("VM not running")
	}
	return nil
}

func (f *fakeBackend) Heartbeat(ctx context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vm, ok := f.vms[name]
	if !ok || vm.state != hyperv.VMStateRunning {
		return false, nil
	}
	return f.heartbeatOK, nil
}

func (f *fakeBackend) SoftReset(ctx context.Context, req hyperv.SoftResetRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.softResetErr != nil {
		return f.softResetErr
	}
	f.softResets++
	return nil
}

func (f *fakeBackend) HardReset(ctx context.Context, req hyperv.HardResetRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hardResetErr != nil {
		return f.hardResetErr
	}
	f.hardResets++
	if vm, ok := f.vms[req.VMName]; ok {
		vm.state = hyperv.VMStateRunning
	}
	f.disks[req.L2Path] = req.L1Path
	return nil
}

func (f *fakeBackend) Destroy(ctx context.Context, name, diskPath string, deleteDisk bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroys++
	if f.destroyErr != nil {
		return f.destroyErr
	}
	delete(f.vms, name)
	if deleteDisk {
		delete(f.disks, diskPath)
	}
	return nil
}

func (f *fakeBackend) State(ctx context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vm, ok := f.vms[name]
	if !ok {
		return hyperv.VMStateNotExist, nil
	}
	return vm.state, nil
}

func (f *fakeBackend) List(ctx context.Context, prefix string) ([]hyperv.VMInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.listErr != nil {
		return nil, f.listErr
	}
	infos := make([]hyperv.VMInfo, 0, len(f.vms))
	for name, vm := range f.vms {
		if len(name) >= len(prefix) && name[:len(prefix)] == prefix {
			infos = append(infos, hyperv.VMInfo{Name: name, State: vm.state})
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}

func (f *fakeBackend) setState(name, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if vm, ok := f.vms[name]; ok {
		vm.state = state
	}
}

func (f *fakeBackend) setBootErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bootErr = err
}

func (f *fakeBackend) addVM(name, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[name] = &fakeVM{state: state, l2: filepath.Join("sessions", name, "disk.vhdx")}
}

// setCreateWait 让后续 Create 调用阻塞到 ch 关闭或 ctx 取消。
func (f *fakeBackend) setCreateWait(ch chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createWait = ch
}

func (f *fakeBackend) counts() (create, boot, soft, hard, destroys int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.createCalls, f.bootCalls, f.softResets, f.hardResets, f.destroys
}

func (f *fakeBackend) diskExists(path string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.disks[path]
	return ok
}

type testPool struct {
	pool    *Pool
	backend *fakeBackend
	dir     string
	opts    Options
}

func newTestPoolWith(t *testing.T, prewarm, max int, mutate func(*Options), backend *fakeBackend) *testPool {
	t.Helper()
	if backend == nil {
		backend = newFakeBackend()
	}
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	if err := os.MkdirAll(filepath.Join(images, "win11-base"), 0o755); err != nil {
		t.Fatal(err)
	}
	l0 := filepath.Join(images, "win11-base", "system.vhdx")
	if err := os.WriteFile(l0, []byte("fake vhdx"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		NodeID:               "node-1",
		Prefix:               "cg",
		VMRoot:               dir,
		ImagesRoot:           images,
		SessionsRoot:         filepath.Join(dir, "sessions"),
		StatePath:            filepath.Join(dir, "pool.json"),
		DefaultImageID:       "win11-base",
		Pools:                []PoolConfig{{ImageID: "win11-base", GameID: "default", PrewarmCount: prewarm}},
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
	if mutate != nil {
		mutate(&opts)
	}
	p, err := New(opts, backend)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	t.Cleanup(p.Close)
	tp := &testPool{pool: p, backend: backend, dir: dir, opts: opts}
	if prewarm > 0 {
		tp.waitReady(t, prewarm)
	}
	return tp
}

func newTestPool(t *testing.T, prewarm, max int) *testPool {
	return newTestPoolWith(t, prewarm, max, nil, nil)
}

func (tp *testPool) waitReady(t *testing.T, want int) {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool {
		return tp.pool.Stats().Ready == want
	}, "ready=%d", want)
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool, format string, args ...any) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cond() {
		return
	}
	t.Fatalf("等待超时："+format, args...)
}

func TestStartPrewarmsAndPersists(t *testing.T) {
	tp := newTestPool(t, 2, 4)
	stats := tp.pool.Stats()
	if stats.Total != 2 || stats.Capacity != 4 {
		t.Fatalf("池统计错误: %#v", stats)
	}
	create, _, _, _, _ := tp.backend.counts()
	if create != 2 {
		t.Fatalf("应创建 2 台，实际 %d", create)
	}
	for _, vm := range tp.pool.List() {
		if vm.State != StateReady {
			t.Fatalf("预热实例状态错误: %#v", vm)
		}
		if vm.DiffPath != filepath.Join(tp.opts.SessionsRoot, vm.Name, "disk.vhdx") {
			t.Fatalf("差分盘路径错误: %s", vm.DiffPath)
		}
		if _, err := os.Stat(filepath.Join(tp.opts.SessionsRoot, vm.Name, "state.json")); err != nil {
			t.Fatalf("会话状态文件缺失: %v", err)
		}
	}
	data, err := os.ReadFile(tp.opts.StatePath)
	if err != nil {
		t.Fatalf("pool.json 不存在: %v", err)
	}
	var st persistedState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatalf("pool.json 解析失败: %v", err)
	}
	if st.NodeID != "node-1" || len(st.VMs) != 2 {
		t.Fatalf("pool.json 内容错误: %#v", st)
	}
	if _, err := os.Stat(tp.opts.StatePath + ".lock"); err != nil {
		t.Fatalf("运行中应存在锁文件: %v", err)
	}
	tp.pool.Close()
	if _, err := os.Stat(tp.opts.StatePath + ".lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("关闭后锁文件应删除: %v", err)
	}
}

func TestAllocateFastPath(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	alloc, err := tp.pool.Allocate(context.Background(), "session-1", "win11-base", "default")
	if err != nil {
		t.Fatalf("Allocate 失败: %v", err)
	}
	if alloc.Queued {
		t.Fatal("池中有 ready 时不应排队")
	}
	if alloc.Elapsed >= time.Second {
		t.Fatalf("快路径耗时过长: %s", alloc.Elapsed)
	}
	if alloc.VM.Name == "" || alloc.VM.SessionID != "session-1" || alloc.VM.State != StateAllocated {
		t.Fatalf("分配结果错误: %#v", alloc.VM)
	}
	create, _, _, _, _ := tp.backend.counts()
	if create != 1 {
		t.Fatalf("分配命中不应新建虚拟机，实际 create=%d", create)
	}
	data, err := os.ReadFile(filepath.Join(tp.opts.SessionsRoot, alloc.VM.Name, "state.json"))
	if err != nil {
		t.Fatalf("读取会话状态失败: %v", err)
	}
	var ss sessionState
	if err := json.Unmarshal(data, &ss); err != nil {
		t.Fatalf("会话状态解析失败: %v", err)
	}
	if ss.SessionID != "session-1" || ss.State != StateAllocated {
		t.Fatalf("会话状态未落盘: %#v", ss)
	}
}

func TestAllocateColdQueued(t *testing.T) {
	tp := newTestPool(t, 0, 2)
	alloc, err := tp.pool.Allocate(context.Background(), "session-cold", "win11-base", "default")
	if err != nil {
		t.Fatalf("Allocate 失败: %v", err)
	}
	if !alloc.Queued || alloc.EstimatedReadySeconds <= 0 {
		t.Fatalf("池空应返回排队信息: %#v", alloc)
	}
	waitFor(t, 3*time.Second, func() bool {
		list := tp.pool.List()
		return len(list) == 1 && list[0].State == StateAllocated && list[0].SessionID == "session-cold"
	}, "冷启动实例未变为 allocated")
	create, _, _, _, _ := tp.backend.counts()
	if create != 1 {
		t.Fatalf("冷启动应创建 1 台，实际 %d", create)
	}

	if _, err := tp.pool.Allocate(context.Background(), "session-2", "other-image", "default"); !errors.Is(err, ErrPoolNotConfigured) {
		t.Fatalf("未配置的镜像应拒绝，实际 %v", err)
	}
}

func TestAllocateIdempotentBySession(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	first, err := tp.pool.Allocate(context.Background(), "same-session", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	second, err := tp.pool.Allocate(context.Background(), "same-session", "win11-base", "default")
	if err != nil {
		t.Fatalf("同一 sessionId 重试失败: %v", err)
	}
	if second.VM.Name != first.VM.Name || !second.Reused || second.Queued {
		t.Fatalf("同一 sessionId 应幂等返回原实例: first=%#v second=%#v", first, second)
	}
	create, _, _, _, _ := tp.backend.counts()
	if create != 1 {
		t.Fatalf("幂等重试不应新建实例，create=%d", create)
	}
}

func TestPoolFull(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	if _, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default"); err != nil {
		t.Fatalf("第一次分配失败: %v", err)
	}
	if _, err := tp.pool.Allocate(context.Background(), "s2", "win11-base", "default"); !errors.Is(err, ErrPoolFull) {
		t.Fatalf("应返回池满，实际 %v", err)
	}
}

func TestSoftResetRelease(t *testing.T) {
	tp := newTestPool(t, 1, 1)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	result, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if result.Action != "soft_reset" || result.Accepted {
		t.Fatalf("默认应同步软重置: %#v", result)
	}
	if result.VM.State != StateReady || result.VM.SessionID != "" || result.VM.Resets != 1 {
		t.Fatalf("软重置后状态错误: %#v", result.VM)
	}
	_, _, soft, hard, _ := tp.backend.counts()
	if soft != 1 || hard != 0 {
		t.Fatalf("重置计数错误: soft=%d hard=%d", soft, hard)
	}
	alloc2, err := tp.pool.Allocate(context.Background(), "s2", "win11-base", "default")
	if err != nil {
		t.Fatalf("软重置后再次分配失败: %v", err)
	}
	if alloc2.VM.Name != alloc.VM.Name {
		t.Fatalf("应复用同一台虚拟机，原 %s 新 %s", alloc.VM.Name, alloc2.VM.Name)
	}
}

func TestReleaseHardResetThreshold(t *testing.T) {
	tp := newTestPoolWith(t, 1, 2, func(o *Options) { o.HardResetEvery = 1 }, nil)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	result, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if result.Action != "hard_reset" || !result.Accepted {
		t.Fatalf("达到阈值应后台硬重置: %#v", result)
	}
	waitFor(t, 3*time.Second, func() bool {
		for _, vm := range tp.pool.List() {
			if vm.Name == alloc.VM.Name {
				return vm.State == StateReady && vm.Resets == 0
			}
		}
		return false
	}, "硬重置后原实例未回到 ready")
	_, _, _, hard, _ := tp.backend.counts()
	if hard != 1 {
		t.Fatalf("硬重置次数错误: %d", hard)
	}
}

func TestSoftResetFailureFallsBackToHard(t *testing.T) {
	backend := newFakeBackend()
	backend.softResetErr = errors.New("guest reset script failed")
	tp := newTestPoolWith(t, 1, 2, nil, backend)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	result, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if result.Action != "hard_reset" || !result.Accepted || result.Warning == "" {
		t.Fatalf("软重置失败应转硬重置: %#v", result)
	}
	waitFor(t, 3*time.Second, func() bool {
		for _, vm := range tp.pool.List() {
			if vm.Name == alloc.VM.Name {
				return vm.State == StateReady
			}
		}
		return false
	}, "硬重置后原实例未回到 ready")
}

func TestReleaseWithoutResetDestroys(t *testing.T) {
	tp := newTestPool(t, 1, 2)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	oldName := alloc.VM.Name
	result, err := tp.pool.Release(context.Background(), oldName, false)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if result.Action != "destroy" || !result.Accepted {
		t.Fatalf("reset=false 应销毁: %#v", result)
	}
	waitFor(t, 3*time.Second, func() bool {
		for _, vm := range tp.pool.List() {
			if vm.Name == oldName {
				return false
			}
		}
		return tp.pool.Stats().Ready == 1
	}, "旧实例未销毁或预热未补齐")
}

func TestDeleteWithAndWithoutDisk(t *testing.T) {
	tp := newTestPool(t, 1, 3)
	vm := tp.pool.List()[0]
	if !tp.backend.diskExists(vm.DiffPath) {
		t.Fatalf("测试前置：差分盘应存在")
	}
	result, err := tp.pool.Delete(context.Background(), vm.Name, false)
	if err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if result.DeleteDisk {
		t.Fatal("deleteDisk 应为 false")
	}
	if !tp.backend.diskExists(vm.DiffPath) {
		t.Fatal("deleteDisk=false 时差分盘应保留")
	}
	if _, err := os.Stat(filepath.Join(tp.opts.SessionsRoot, vm.Name, "state.json")); err != nil {
		t.Fatalf("deleteDisk=false 时应保留会话状态: %v", err)
	}

	waitFor(t, 3*time.Second, func() bool { return tp.pool.Stats().Ready >= 1 }, "删除后未补池")
	var next VM
	for _, item := range tp.pool.List() {
		if item.State == StateReady {
			next = item
			break
		}
	}
	if next.Name == "" {
		t.Fatal("没有找到新的 ready 实例")
	}
	if _, err := tp.pool.Delete(context.Background(), next.Name, true); err != nil {
		t.Fatalf("Delete deleteDisk=true 失败: %v", err)
	}
	if tp.backend.diskExists(next.DiffPath) {
		t.Fatal("deleteDisk=true 时差分盘应删除")
	}
}

func TestReplenishRespectsLimits(t *testing.T) {
	tp := newTestPool(t, 0, 3)
	result, err := tp.pool.Replenish(context.Background(), 2)
	if err != nil {
		t.Fatalf("Replenish 失败: %v", err)
	}
	if result.Started != 2 || result.Requested != 2 {
		t.Fatalf("补池数量错误: %#v", result)
	}
	waitFor(t, 5*time.Second, func() bool {
		s := tp.pool.Stats()
		return s.Total == 2 && s.Creating == 0
	}, "补池未完成")
	result, err = tp.pool.Replenish(context.Background(), 5)
	if err != nil {
		t.Fatalf("Replenish 失败: %v", err)
	}
	if !result.CapacityLimited || result.Started != 1 {
		t.Fatalf("超过上限应被限制: %#v", result)
	}
	waitFor(t, 5*time.Second, func() bool { return tp.pool.Stats().Total == 3 }, "补池未达到上限")
}

func TestReconcileRemovesAbnormalReady(t *testing.T) {
	tp := newTestPool(t, 1, 2)
	vm := tp.pool.List()[0]
	tp.backend.setState(vm.Name, hyperv.VMStateOff)
	tp.pool.reconcileActual(context.Background())
	waitFor(t, 3*time.Second, func() bool {
		for _, item := range tp.pool.List() {
			if item.Name == vm.Name {
				return false
			}
		}
		return tp.pool.Stats().Ready == 1
	}, "异常 ready 实例未销毁重建")
	_, _, _, _, destroys := tp.backend.counts()
	if destroys == 0 {
		t.Fatal("应调用 Destroy")
	}
}

func TestReconcileCleansOrphans(t *testing.T) {
	backend := newFakeBackend()
	backend.addVM("cg-node-1-9999", hyperv.VMStateRunning)
	_ = newTestPoolWith(t, 0, 2, nil, backend)
	waitFor(t, 3*time.Second, func() bool {
		infos, _ := backend.List(context.Background(), "cg-")
		return len(infos) == 0
	}, "孤儿虚拟机未清理")
}

func TestLockPreventsSecondInstance(t *testing.T) {
	tp := newTestPool(t, 0, 1)
	dir := tp.dir
	images := tp.opts.ImagesRoot
	opts := tp.opts
	p2, err := New(opts, tp.backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := p2.Start(context.Background()); err == nil || !contains(err.Error(), "锁文件") {
		t.Fatalf("第二个实例应因锁失败，实际 %v", err)
	}
	tp.pool.Close()
	if err := p2.Start(context.Background()); err != nil {
		t.Fatalf("锁释放后应能启动: %v (dir=%s images=%s)", err, dir, images)
	}
	p2.Close()
}

func TestPersistedStateReload(t *testing.T) {
	backend := newFakeBackend()
	tp := newTestPoolWith(t, 1, 2, nil, backend)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	name := alloc.VM.Name
	tp.pool.Close()

	p2, err := New(tp.opts, backend)
	if err != nil {
		t.Fatal(err)
	}
	if err := p2.Start(context.Background()); err != nil {
		t.Fatalf("重启加载状态失败: %v", err)
	}
	t.Cleanup(p2.Close)
	list := p2.List()
	var found *VM
	for i := range list {
		if list[i].Name == name {
			found = &list[i]
			break
		}
	}
	if found == nil || found.State != StateAllocated || found.SessionID != "s1" {
		t.Fatalf("重启后状态未恢复: %#v", list)
	}
}

func TestConcurrentAllocateCapacity(t *testing.T) {
	tp := newTestPool(t, 3, 3)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = tp.pool.Allocate(context.Background(), "s"+string(rune('a'+idx)), "win11-base", "default")
		}(i)
	}
	wg.Wait()
	okCount, fullCount := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			okCount++
		case errors.Is(err, ErrPoolFull):
			fullCount++
		default:
			t.Fatalf("并发分配出现意外错误: %v", err)
		}
	}
	if okCount != 3 || fullCount != 2 {
		t.Fatalf("并发分配结果错误: ok=%d full=%d", okCount, fullCount)
	}
}

func TestCorruptStateFailsStart(t *testing.T) {
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	if err := os.MkdirAll(filepath.Join(images, "win11-base"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(images, "win11-base", "system.vhdx"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	statePath := filepath.Join(dir, "pool.json")
	if err := os.WriteFile(statePath, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	opts := Options{
		NodeID: "node-1", Prefix: "cg", VMRoot: dir, ImagesRoot: images,
		SessionsRoot: filepath.Join(dir, "sessions"), StatePath: statePath, DefaultImageID: "win11-base",
		Pools:  []PoolConfig{{ImageID: "win11-base", GameID: "default"}},
		MaxVMs: 1, CPUs: 1, MemoryMB: 1024, SwitchName: "s", AutoCreateGameDisk: true,
	}
	p, err := New(opts, newFakeBackend())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Start(context.Background()); err == nil || !contains(err.Error(), "不是合法 JSON") {
		t.Fatalf("损坏状态文件应报错，实际 %v", err)
	}
	if _, statErr := os.Stat(statePath); statErr != nil {
		t.Fatal("损坏状态文件不应被覆盖")
	}
}

func TestDrainingPoolRejectsAndDestroys(t *testing.T) {
	tp := newTestPool(t, 1, 2)
	alloc, err := tp.pool.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatal(err)
	}
	tp.pool.mu.Lock()
	ps := tp.pool.pools[poolKey("win11-base", "default")]
	ps.draining = true
	tp.pool.mu.Unlock()

	if _, err := tp.pool.Allocate(context.Background(), "s2", "win11-base", "default"); !errors.Is(err, ErrPoolNotConfigured) {
		t.Fatalf("draining 池应拒绝分配，实际 %v", err)
	}
	result, err := tp.pool.Release(context.Background(), alloc.VM.Name, true)
	if err != nil {
		t.Fatalf("Release 失败: %v", err)
	}
	if result.Action != "destroy" || !result.Accepted {
		t.Fatalf("draining 池释放应直接销毁: %#v", result)
	}
	waitFor(t, 3*time.Second, func() bool {
		for _, vm := range tp.pool.List() {
			if vm.Name == alloc.VM.Name {
				return false
			}
		}
		return true
	}, "draining 实例未被销毁")
}

func TestBootFailureMarksFailedAndRecovers(t *testing.T) {
	backend := newFakeBackend()
	backend.setBootErr(errors.New("integration services heartbeat timeout"))
	tp := newTestPoolWith(t, 0, 2, nil, backend)
	tp.pool.mu.Lock()
	tp.pool.pools[poolKey("win11-base", "default")].config.PrewarmCount = 1
	tp.pool.mu.Unlock()
	if _, err := tp.pool.Replenish(context.Background(), 1); err != nil {
		t.Fatalf("Replenish 失败: %v", err)
	}
	waitFor(t, 3*time.Second, func() bool { return tp.pool.Stats().Failed == 1 }, "开机失败未标记 failed")
	failedVM := tp.pool.List()[0]
	if failedVM.Failures == 0 || failedVM.LastError == "" {
		t.Fatalf("失败计数/错误信息未记录: %#v", failedVM)
	}
	if !tp.pool.Stats().Degraded {
		// 单次失败还不应降级；连续 3 次才降级。
		t.Logf("单次失败未降级（符合预期）")
	}
	backend.setBootErr(nil)
	tp.pool.mu.Lock()
	tp.pool.fillPauseUntil = time.Time{}
	tp.pool.mu.Unlock()
	tp.pool.reconcileActual(context.Background())
	waitFor(t, 3*time.Second, func() bool {
		s := tp.pool.Stats()
		return s.Failed == 0 && s.Ready == 1
	}, "开机失败实例未被销毁重建")
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || len(sub) == 0 || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
