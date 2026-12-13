package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
)

// ---------- 假 Hyper-V 后端 ----------

type fakeHyperV struct {
	mu          sync.Mutex
	vms         map[string]string // name -> state
	disks       map[string]string // disk -> parent
	createCalls int
	softResets  int
	hardResets  int
	destroys    int

	createErr    error
	softResetErr error
	hardResetErr error
	destroyErr   error

	// softResetStarted 软重置开始时发送一次；softResetWait 非 nil 时软重置阻塞到它关闭或 ctx 取消。
	softResetStarted chan struct{}
	softResetWait    chan struct{}
}

func newFakeHyperV() *fakeHyperV {
	return &fakeHyperV{vms: make(map[string]string), disks: make(map[string]string)}
}

func (f *fakeHyperV) EnsureDifferencingDisk(ctx context.Context, parentPath, diskPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.disks[diskPath]; !ok {
		f.disks[diskPath] = parentPath
	}
	return nil
}

func (f *fakeHyperV) Create(ctx context.Context, spec hyperv.VMSpec) error {
	f.mu.Lock()
	f.createCalls++
	err := f.createErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[spec.Name] = hyperv.VMStateRunning
	f.disks[spec.L2Path] = spec.L1Path
	return nil
}

func (f *fakeHyperV) Start(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.vms[name]; ok {
		f.vms[name] = hyperv.VMStateRunning
	}
	return nil
}

func (f *fakeHyperV) WaitBoot(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state, ok := f.vms[name]; !ok || state != hyperv.VMStateRunning {
		return errors.New("虚拟机未运行")
	}
	return nil
}

func (f *fakeHyperV) Heartbeat(ctx context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state, ok := f.vms[name]
	return ok && state == hyperv.VMStateRunning, nil
}

func (f *fakeHyperV) SoftReset(ctx context.Context, req hyperv.SoftResetRequest) error {
	f.mu.Lock()
	f.softResets++
	err := f.softResetErr
	started := f.softResetStarted
	wait := f.softResetWait
	f.mu.Unlock()
	if started != nil {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	if err != nil {
		return err
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (f *fakeHyperV) HardReset(ctx context.Context, req hyperv.HardResetRequest) error {
	f.mu.Lock()
	f.hardResets++
	err := f.hardResetErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.vms[req.VMName] = hyperv.VMStateRunning
	f.disks[req.L2Path] = req.L1Path
	return nil
}

func (f *fakeHyperV) Destroy(ctx context.Context, name, diskPath string, deleteDisk bool) error {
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

func (f *fakeHyperV) State(ctx context.Context, name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if state, ok := f.vms[name]; ok {
		return state, nil
	}
	return hyperv.VMStateNotExist, nil
}

func (f *fakeHyperV) List(ctx context.Context, prefix string) ([]hyperv.VMInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	infos := make([]hyperv.VMInfo, 0, len(f.vms))
	for name, state := range f.vms {
		if strings.HasPrefix(name, prefix) {
			infos = append(infos, hyperv.VMInfo{Name: name, State: state})
		}
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name < infos[j].Name })
	return infos, nil
}

func (f *fakeHyperV) counts() (create, soft, hard, destroys int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.createCalls, f.softResets, f.hardResets, f.destroys
}

// ---------- 假控制面 ----------

type recordedResult struct {
	taskID  int64
	payload resultPayload
	token   string
}

type fakeControl struct {
	mu       sync.Mutex
	server   *httptest.Server
	token    string
	queue    []Task
	claimed  []Task
	results  []recordedResult
	gets     int
	lastURL  string
	failGets int
	authFail bool
}

func newFakeControl(t *testing.T, token string) *fakeControl {
	t.Helper()
	c := &fakeControl{token: token}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/node-agent/tasks", c.handleGet)
	mux.HandleFunc("POST /api/node-agent/tasks/{id}/result", c.handleResult)
	c.server = httptest.NewServer(mux)
	t.Cleanup(c.server.Close)
	return c
}

func writeEnvelope(w http.ResponseWriter, status, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "msg": msg, "data": data})
}

func (c *fakeControl) handleGet(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.gets++
	c.lastURL = r.URL.String()
	if c.authFail {
		c.mu.Unlock()
		writeEnvelope(w, http.StatusUnauthorized, 40100, "缺少或错误的 X-Node-Token", nil)
		return
	}
	if c.failGets > 0 {
		c.failGets--
		c.mu.Unlock()
		writeEnvelope(w, http.StatusInternalServerError, 50000, "控制面暂时不可用", nil)
		return
	}
	if !c.authorizeLocked(r) {
		c.mu.Unlock()
		writeEnvelope(w, http.StatusUnauthorized, 40100, "缺少或错误的 X-Node-Token", nil)
		return
	}
	if len(c.queue) == 0 {
		c.mu.Unlock()
		writeEnvelope(w, http.StatusOK, 0, "ok", map[string]any{"task": nil})
		return
	}
	task := c.queue[0]
	c.queue = c.queue[1:]
	c.claimed = append(c.claimed, task)
	c.mu.Unlock()
	writeEnvelope(w, http.StatusOK, 0, "ok", map[string]any{"task": task})
}

func (c *fakeControl) authorizeLocked(r *http.Request) bool {
	return r.Header.Get("X-Node-Token") == c.token
}

func (c *fakeControl) handleResult(w http.ResponseWriter, r *http.Request) {
	rawID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, resultPathPrefix), "/result")
	taskID, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil {
		writeEnvelope(w, http.StatusBadRequest, 40000, "任务 id 非法", nil)
		return
	}
	c.mu.Lock()
	if !c.authorizeLocked(r) {
		c.mu.Unlock()
		writeEnvelope(w, http.StatusUnauthorized, 40100, "缺少或错误的 X-Node-Token", nil)
		return
	}
	c.mu.Unlock()

	var payload resultPayload
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err := json.Unmarshal(body, &payload); err != nil {
		writeEnvelope(w, http.StatusBadRequest, 40000, "请求体不是合法 JSON", nil)
		return
	}
	c.mu.Lock()
	c.results = append(c.results, recordedResult{taskID: taskID, payload: payload, token: r.Header.Get("X-Node-Token")})
	c.mu.Unlock()
	writeEnvelope(w, http.StatusOK, 0, "ok", map[string]any{"task": map[string]any{"id": taskID, "status": payload.Status}})
}

func (c *fakeControl) enqueue(tasks ...Task) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.queue = append(c.queue, tasks...)
}

func (c *fakeControl) counts() (gets int, results []recordedResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gets, append([]recordedResult(nil), c.results...)
}

func (c *fakeControl) url() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastURL
}

// ---------- 测试池与执行器 ----------

func newExecutorTestPool(t *testing.T, backend *fakeHyperV, max int, pools ...pool.PoolConfig) *pool.Pool {
	t.Helper()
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
	p, err := pool.New(pool.Options{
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
	}, backend)
	if err != nil {
		t.Fatalf("构造测试池失败: %v", err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("启动测试池失败: %v", err)
	}
	t.Cleanup(p.Close)
	return p
}

func newTestExecutor(t *testing.T, ctrl *fakeControl, p *pool.Pool, mutate func(*Config)) *Executor {
	t.Helper()
	cfg := Config{
		BaseURL:    ctrl.server.URL,
		NodeID:     "node-1",
		Token:      ctrl.token,
		Interval:   10 * time.Millisecond,
		BackoffMin: 10 * time.Millisecond,
		BackoffMax: 40 * time.Millisecond,
		Pool:       p,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return New(cfg)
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

func waitReady(t *testing.T, p *pool.Pool, want int) {
	t.Helper()
	waitFor(t, 5*time.Second, func() bool { return p.Stats().Ready == want }, "ready=%d", want)
}

// ---------- 用例 ----------

func TestPollOnceAuthEmptyAndTask(t *testing.T) {
	ctrl := newFakeControl(t, "node-token")
	p := newExecutorTestPool(t, newFakeHyperV(), 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	e := newTestExecutor(t, ctrl, p, func(c *Config) { c.NodeID = "7" })

	task, err := e.pollOnce(context.Background())
	if err != nil || task != nil {
		t.Fatalf("空任务应返回 nil/nil: %#v %v", task, err)
	}
	if !strings.Contains(ctrl.url(), "nodeId=7") {
		t.Fatalf("NodeID 为数字时应带 nodeId query，实际 %q", ctrl.url())
	}

	ctrl.enqueue(Task{ID: 11, NodeID: 7, ImageID: 3, ImageName: "win11-base", Action: ActionReset, Status: "running"})
	task, err = e.pollOnce(context.Background())
	if err != nil || task == nil || task.ID != 11 || task.Action != ActionReset {
		t.Fatalf("应领取到任务: %#v %v", task, err)
	}

	bad := newTestExecutor(t, ctrl, p, func(c *Config) { c.Token = "wrong-token" })
	if _, err := bad.pollOnce(context.Background()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("错误令牌应返回 401 错误，实际 %v", err)
	}
}

func TestExecuteResetSemantics(t *testing.T) {
	backend := newFakeHyperV()
	p := newExecutorTestPool(t, backend, 3, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	waitReady(t, p, 2)
	alloc, err := p.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	waitReady(t, p, 2)
	ctrl := newFakeControl(t, "node-token")
	e := newTestExecutor(t, ctrl, p, nil)

	status, progress, message := e.execute(context.Background(), &Task{Action: ActionReset})
	if status != StatusSuccess || progress != 100 {
		t.Fatalf("reset 应成功: %s %d %s", status, progress, message)
	}
	if !strings.Contains(message, "软重置 2 台") || !strings.Contains(message, "allocated 跳过 1 台") {
		t.Fatalf("reset 说明不准确: %s", message)
	}
	if _, soft, _, _ := backend.counts(); soft != 2 {
		t.Fatalf("应对 2 台 ready 软重置，实际 %d", soft)
	}
	if vm, ok := p.Get(alloc.VM.Name); !ok || vm.State != pool.StateAllocated || vm.SessionID != "s1" {
		t.Fatalf("allocated 实例不应被 reset 打断: %#v", vm)
	}

	// 软重置全部失败 → 同步硬重置成功，任务仍算成功并说明降级台数。
	backend.mu.Lock()
	backend.softResetErr = errors.New("guest 脚本失败")
	backend.mu.Unlock()
	status, progress, message = e.execute(context.Background(), &Task{Action: ActionReset})
	if status != StatusSuccess || progress != 100 || !strings.Contains(message, "转硬重置 2 台") {
		t.Fatalf("软重置失败应转硬重置: %s %d %s", status, progress, message)
	}
	if _, _, hard, _ := backend.counts(); hard != 2 {
		t.Fatalf("应硬重置 2 台，实际 %d", hard)
	}

	// 软重置与硬重置都失败 → failed，message 带中文原因与实例名。
	backend.mu.Lock()
	backend.hardResetErr = errors.New("硬重置超时")
	backend.mu.Unlock()
	status, progress, message = e.execute(context.Background(), &Task{Action: ActionReset})
	if status != StatusFailed || progress != 0 {
		t.Fatalf("双重失败应 failed: %s %d", status, progress)
	}
	if !strings.Contains(message, "reset 失败") || !strings.Contains(message, "2 台重置失败") {
		t.Fatalf("失败说明不准确: %s", message)
	}
}

func TestExecuteReinstallDrainsAndRebuilds(t *testing.T) {
	backend := newFakeHyperV()
	p := newExecutorTestPool(t, backend, 3, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 2})
	waitReady(t, p, 2)
	alloc, err := p.Allocate(context.Background(), "s1", "win11-base", "default")
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	waitReady(t, p, 2)
	oldReady := map[string]bool{}
	for _, vm := range p.List() {
		if vm.State == pool.StateReady {
			oldReady[vm.Name] = true
		}
	}
	ctrl := newFakeControl(t, "node-token")
	e := newTestExecutor(t, ctrl, p, nil)

	status, progress, message := e.execute(context.Background(), &Task{Action: ActionReinstall})
	if status != StatusSuccess || progress != 100 {
		t.Fatalf("reinstall 应成功: %s %d %s", status, progress, message)
	}
	if !strings.Contains(message, "销毁 2 台 ready") || !strings.Contains(message, "1 台 allocated 已标记释放后销毁") {
		t.Fatalf("reinstall 说明不准确: %s", message)
	}
	if _, _, _, destroys := backend.counts(); destroys != 2 {
		t.Fatalf("应销毁 2 台 ready，实际 %d", destroys)
	}
	vm, ok := p.Get(alloc.VM.Name)
	if !ok || !vm.Draining {
		t.Fatalf("allocated 实例应被标记 draining: %#v", vm)
	}
	for name := range oldReady {
		if _, ok := p.Get(name); ok {
			t.Fatalf("旧 ready 实例 %s 应已销毁", name)
		}
	}

	// 按当前池配置重建：等待新的 ready 出现且名称不同。
	waitReady(t, p, 2)
	for _, vm := range p.List() {
		if vm.State == pool.StateReady && oldReady[vm.Name] {
			t.Fatalf("重建不应复用旧实例: %s", vm.Name)
		}
	}

	// allocated 会话释放后销毁，不再复用。
	rel, err := p.Release(context.Background(), alloc.VM.Name, true)
	if err != nil || rel.Action != "destroy" {
		t.Fatalf("draining 实例释放应销毁: %#v %v", rel, err)
	}
	waitFor(t, 3*time.Second, func() bool {
		_, exists := p.Get(alloc.VM.Name)
		return !exists
	}, "draining 实例未销毁")

	// 销毁失败：任务 failed，message 带中文原因。
	backend.mu.Lock()
	backend.destroyErr = errors.New("Hyper-V 删除失败")
	backend.mu.Unlock()
	status, progress, message = e.execute(context.Background(), &Task{Action: ActionReinstall})
	if status != StatusFailed || progress != 0 || !strings.Contains(message, "reinstall 失败") {
		t.Fatalf("销毁失败应回报 failed: %s %d %s", status, progress, message)
	}
}

func TestExecuteUpdateFiltersPoolAndFailsWhenMissing(t *testing.T) {
	backend := newFakeHyperV()
	p := newExecutorTestPool(t, backend, 2,
		pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1},
		pool.PoolConfig{ImageID: "win11-alt", GameID: "default", PrewarmCount: 1},
	)
	waitReady(t, p, 2)
	ctrl := newFakeControl(t, "node-token")
	e := newTestExecutor(t, ctrl, p, nil)

	status, progress, message := e.execute(context.Background(), &Task{ImageID: 3, ImageName: "win11-base", Action: ActionUpdate})
	if status != StatusSuccess || progress != 100 || !strings.Contains(message, "镜像 win11-base") {
		t.Fatalf("update 应成功: %s %d %s", status, progress, message)
	}
	for _, vm := range p.List() {
		if vm.ImageID == "win11-alt" && vm.State != pool.StateReady {
			t.Fatalf("其他镜像的池不应被 update 影响: %#v", vm)
		}
	}
	waitFor(t, 5*time.Second, func() bool {
		for _, vm := range p.List() {
			if vm.ImageID == "win11-base" && vm.State == pool.StateReady {
				return true
			}
		}
		return false
	}, "win11-base 未按池配置重建")

	status, progress, message = e.execute(context.Background(), &Task{ImageID: 99, ImageName: "not-exist", Action: ActionUpdate})
	if status != StatusFailed || progress != 0 {
		t.Fatalf("无匹配池应 failed: %s %d", status, progress)
	}
	if !strings.Contains(message, "没有与镜像 not-exist 匹配的活动预热池") {
		t.Fatalf("无匹配池说明不准确: %s", message)
	}
}

func TestUpdateMatchesNumericImageID(t *testing.T) {
	backend := newFakeHyperV()
	p := newExecutorTestPool(t, backend, 1, pool.PoolConfig{ImageID: "42", GameID: "default", PrewarmCount: 1})
	waitReady(t, p, 1)
	ctrl := newFakeControl(t, "node-token")
	e := newTestExecutor(t, ctrl, p, nil)

	status, _, message := e.execute(context.Background(), &Task{ImageID: 42, Action: ActionUpdate})
	if status != StatusSuccess || !strings.Contains(message, "镜像 42") {
		t.Fatalf("数字镜像 id 应匹配池: %s %s", status, message)
	}
}

func TestExecuteUnknownAction(t *testing.T) {
	ctrl := newFakeControl(t, "node-token")
	p := newExecutorTestPool(t, newFakeHyperV(), 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	e := newTestExecutor(t, ctrl, p, nil)
	status, _, message := e.execute(context.Background(), &Task{Action: "reboot"})
	if status != StatusFailed || !strings.Contains(message, "不支持的部署动作") {
		t.Fatalf("未知动作应 failed: %s %s", status, message)
	}
}

func TestRunExecutesAndReports(t *testing.T) {
	backend := newFakeHyperV()
	p := newExecutorTestPool(t, backend, 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1})
	waitReady(t, p, 1)
	ctrl := newFakeControl(t, "node-token")
	ctrl.enqueue(Task{ID: 21, ImageID: 1, ImageName: "win11-base", Action: ActionReset, Status: "running"})
	e := newTestExecutor(t, ctrl, p, func(c *Config) { c.Interval = 10 * time.Millisecond })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Run(ctx)
	}()

	waitFor(t, 3*time.Second, func() bool {
		_, results := ctrl.counts()
		return len(results) == 1
	}, "任务结果未回报")
	_, results := ctrl.counts()
	if results[0].taskID != 21 || results[0].payload.Status != StatusSuccess || results[0].payload.Progress != 100 {
		t.Fatalf("结果回报错误: %#v", results[0])
	}
	if results[0].token != "node-token" {
		t.Fatalf("结果回报应带 X-Node-Token: %q", results[0].token)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后 Run 未退出")
	}
}

func TestRunPollsEmptyTasks(t *testing.T) {
	ctrl := newFakeControl(t, "node-token")
	p := newExecutorTestPool(t, newFakeHyperV(), 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	e := newTestExecutor(t, ctrl, p, func(c *Config) { c.Interval = 10 * time.Millisecond })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Run(ctx)
	}()
	waitFor(t, 2*time.Second, func() bool {
		gets, _ := ctrl.counts()
		return gets >= 3
	}, "空任务应持续轮询")
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后 Run 未退出")
	}
}

func TestRunBacksOffOnUnauthorized(t *testing.T) {
	ctrl := newFakeControl(t, "node-token")
	ctrl.mu.Lock()
	ctrl.authFail = true
	ctrl.mu.Unlock()
	p := newExecutorTestPool(t, newFakeHyperV(), 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	e := newTestExecutor(t, ctrl, p, func(c *Config) {
		c.Interval = 1 * time.Millisecond
		c.BackoffMin = 5 * time.Millisecond
		c.BackoffMax = 20 * time.Millisecond
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Run(ctx)
	}()
	// 401 也应重试（退避），且不能执行任何任务。
	waitFor(t, 2*time.Second, func() bool {
		gets, _ := ctrl.counts()
		return gets >= 3
	}, "401 后应继续重试")
	if _, results := ctrl.counts(); len(results) != 0 {
		t.Fatalf("401 不应产生任务结果: %#v", results)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 取消后 Run 未退出")
	}
}

func TestGracefulShutdownReportsFailure(t *testing.T) {
	backend := newFakeHyperV()
	backend.softResetStarted = make(chan struct{}, 1)
	backend.softResetWait = make(chan struct{}) // 永不关闭，由 ctx 取消打断
	p := newExecutorTestPool(t, backend, 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 1})
	waitReady(t, p, 1)

	ctrl := newFakeControl(t, "node-token")
	ctrl.enqueue(Task{ID: 31, ImageID: 1, ImageName: "win11-base", Action: ActionReset, Status: "running"})
	e := newTestExecutor(t, ctrl, p, func(c *Config) { c.Interval = 10 * time.Millisecond })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Run(ctx)
	}()

	select {
	case <-backend.softResetStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("reset 任务未开始执行软重置")
	}
	cancel() // 模拟节点代理退出

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ctx 取消后 Run 未退出")
	}
	_, results := ctrl.counts()
	if len(results) != 1 {
		t.Fatalf("退出前应尽量回报一次结果，实际 %d 条", len(results))
	}
	if results[0].payload.Status != StatusFailed {
		t.Fatalf("退出导致未完成的任务应回报 failed: %#v", results[0].payload)
	}
	if !strings.Contains(results[0].payload.Message, "reset 失败") {
		t.Fatalf("失败原因应带中文说明: %s", results[0].payload.Message)
	}
}

func TestReportTruncatesLongMessage(t *testing.T) {
	ctrl := newFakeControl(t, "node-token")
	p := newExecutorTestPool(t, newFakeHyperV(), 1, pool.PoolConfig{ImageID: "win11-base", GameID: "default", PrewarmCount: 0})
	e := newTestExecutor(t, ctrl, p, nil)
	long := strings.Repeat("部署失败原因", 100)
	if err := e.reportWithRetry(context.Background(), 88, StatusFailed, 0, long); err != nil {
		t.Fatalf("回报失败: %v", err)
	}
	_, results := ctrl.counts()
	if len(results) != 1 {
		t.Fatalf("应记录一次回报: %#v", results)
	}
	if got := len([]rune(results[0].payload.Message)); got != messageMaxRunes {
		t.Fatalf("message 应截断到 %d 字符，实际 %d", messageMaxRunes, got)
	}
}
