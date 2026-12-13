package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
)

type fakeVM struct {
	state string
	l2    string
}

type fakeBackend struct {
	mu          sync.Mutex
	vms         map[string]*fakeVM
	softResets  int
	hardResets  int
	destroys    int
	createCalls int
	// createWait 非 nil 时 Create 会阻塞到该通道关闭或 ctx 取消，用于测试“创建中按会话释放”。
	createWait chan struct{}
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{vms: make(map[string]*fakeVM)}
}

func (f *fakeBackend) EnsureDifferencingDisk(ctx context.Context, parentPath, diskPath string) error {
	return nil
}
func (f *fakeBackend) Create(ctx context.Context, spec hyperv.VMSpec) error {
	f.mu.Lock()
	f.createCalls++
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
	f.vms[spec.Name] = &fakeVM{state: hyperv.VMStateRunning, l2: spec.L2Path}
	return nil
}
func (f *fakeBackend) Start(ctx context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if vm, ok := f.vms[name]; ok {
		vm.state = hyperv.VMStateRunning
	}
	return nil
}
func (f *fakeBackend) WaitBoot(ctx context.Context, name string) error { return nil }
func (f *fakeBackend) Heartbeat(ctx context.Context, name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	vm, ok := f.vms[name]
	return ok && vm.state == hyperv.VMStateRunning, nil
}
func (f *fakeBackend) SoftReset(ctx context.Context, req hyperv.SoftResetRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.softResets++
	return nil
}
func (f *fakeBackend) HardReset(ctx context.Context, req hyperv.HardResetRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hardResets++
	if vm, ok := f.vms[req.VMName]; ok {
		vm.state = hyperv.VMStateRunning
	}
	return nil
}
func (f *fakeBackend) Destroy(ctx context.Context, name, diskPath string, deleteDisk bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroys++
	delete(f.vms, name)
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
	infos := make([]hyperv.VMInfo, 0, len(f.vms))
	for name, vm := range f.vms {
		if strings.HasPrefix(name, prefix) {
			infos = append(infos, hyperv.VMInfo{Name: name, State: vm.state})
		}
	}
	return infos, nil
}

type testServer struct {
	url     string
	pool    *pool.Pool
	backend *fakeBackend
	client  *http.Client
	// server 便于测试检查 launch gate 等内部状态。
	server *Server
}

func newAPITestServer(t *testing.T, prewarm, max int, mutate func(*config.Config)) *testServer {
	return newAPITestServerWith(t, prewarm, max, mutate)
}

// newAPITestServerWith 支持注入 Server 选项（例如假 AgentLauncher）。
func newAPITestServerWith(t *testing.T, prewarm, max int, mutate func(*config.Config), opts ...Option) *testServer {
	t.Helper()
	dir := t.TempDir()
	images := filepath.Join(dir, "images")
	if err := os.MkdirAll(filepath.Join(images, "win11-base"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(images, "win11-base", "system.vhdx"), []byte("fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	backend := newFakeBackend()
	p, err := pool.New(pool.Options{
		NodeID: "node-1", Prefix: "cg", VMRoot: dir, ImagesRoot: images,
		SessionsRoot: filepath.Join(dir, "sessions"), StatePath: filepath.Join(dir, "pool.json"),
		DefaultImageID: "win11-base",
		Pools:          []pool.PoolConfig{{ImageID: "win11-base", GameID: "default", PrewarmCount: prewarm}},
		MaxVMs:         max, CPUs: 2, MemoryMB: 2048, SwitchName: "test", AutoCreateGameDisk: true,
		ReconcileInterval: 10 * time.Millisecond, HealthInterval: time.Hour,
		OpTimeout: 2 * time.Second, BootTimeout: time.Second, SoftResetTimeout: 500 * time.Millisecond,
		MaxConcurrentCreates: 2, HardResetEvery: 20, HardResetSessionAge: 2 * time.Hour,
		ColdStartEstimate: 40 * time.Second, GuestUser: "cgadmin", GuestPassword: "secret",
	}, backend)
	if err != nil {
		t.Fatalf("pool.New 失败: %v", err)
	}
	if err := p.Start(context.Background()); err != nil {
		t.Fatalf("pool.Start 失败: %v", err)
	}
	t.Cleanup(p.Close)
	cfg := config.Config{
		Name: "cloudgame-node-agent", NodeID: "node-1", NodeName: "测试节点",
		ImageID: "win11-base", GameID: "default", MaxVMs: max,
		CommandTimeoutSeconds: 30,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	srv := New(cfg, p, 5*time.Second, opts...)
	httpServer := httptest.NewServer(srv.Handler())
	t.Cleanup(httpServer.Close)
	if prewarm > 0 {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && p.Stats().Ready < prewarm {
			time.Sleep(10 * time.Millisecond)
		}
		if p.Stats().Ready < prewarm {
			t.Fatalf("预热未完成: %#v", p.Stats())
		}
	}
	return &testServer{url: httpServer.URL, pool: p, backend: backend, client: httpServer.Client(), server: srv}
}

type envelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func (ts *testServer) do(t *testing.T, method, path, body, token string) (int, envelope) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, ts.url+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s 请求失败: %v", method, path, err)
	}
	defer resp.Body.Close()
	var env envelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	return resp.StatusCode, env
}

func TestHealthPoolAndList(t *testing.T) {
	ts := newAPITestServer(t, 1, 2, nil)
	status, env := ts.do(t, http.MethodGet, "/healthz", "", "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("healthz 失败: %d %#v", status, env)
	}
	var health map[string]any
	if err := json.Unmarshal(env.Data, &health); err != nil {
		t.Fatal(err)
	}
	if health["status"] != "ok" || health["nodeId"] != "node-1" {
		t.Fatalf("healthz 内容错误: %#v", health)
	}
	status, env = ts.do(t, http.MethodGet, "/api/pool", "", "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("pool 失败: %d %#v", status, env)
	}
	var stats map[string]any
	if err := json.Unmarshal(env.Data, &stats); err != nil {
		t.Fatal(err)
	}
	if stats["ready"].(float64) != 1 || stats["capacity"].(float64) != 2 {
		t.Fatalf("pool 数据错误: %#v", stats)
	}
	status, env = ts.do(t, http.MethodGet, "/api/vms", "", "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("vms 失败: %d %#v", status, env)
	}
	var list struct {
		Items []pool.VM `json:"items"`
		Total int       `json:"total"`
	}
	if err := json.Unmarshal(env.Data, &list); err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("vms 内容错误: %#v", list)
	}
}

func TestAllocateReleaseFlow(t *testing.T) {
	ts := newAPITestServer(t, 1, 1, nil)
	status, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s-1"}`, "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("分配失败: %d %#v", status, env)
	}
	var alloc struct {
		VMName    string `json:"vmName"`
		Queued    bool   `json:"queued"`
		ElapsedMs int64  `json:"elapsedMs"`
	}
	if err := json.Unmarshal(env.Data, &alloc); err != nil {
		t.Fatal(err)
	}
	if alloc.Queued || alloc.VMName == "" || alloc.ElapsedMs > 1000 {
		t.Fatalf("分配结果错误: %#v", alloc)
	}

	status, env = ts.do(t, http.MethodPost, "/api/vms/"+alloc.VMName+"/release", `{}`, "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("释放失败: %d %#v", status, env)
	}
	var release struct {
		Action string  `json:"action"`
		VM     pool.VM `json:"vm"`
	}
	if err := json.Unmarshal(env.Data, &release); err != nil {
		t.Fatal(err)
	}
	if release.Action != "soft_reset" || release.VM.State != pool.StateReady || ts.backend.softResets != 1 {
		t.Fatalf("释放结果错误: %#v (softResets=%d)", release, ts.backend.softResets)
	}

	status, env = ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s-2"}`, "")
	if status != 200 {
		t.Fatalf("再次分配失败: %d %#v", status, env)
	}
	status, env = ts.do(t, http.MethodPost, "/api/vms/"+alloc.VMName+"/release", `{"reset":false}`, "")
	if status != 202 || env.Code != 0 {
		t.Fatalf("reset=false 应返回 202: %d %#v", status, env)
	}
}

func TestColdAllocateAccepted(t *testing.T) {
	ts := newAPITestServer(t, 0, 2, nil)
	status, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"cold-1"}`, "")
	if status != 202 || env.Code != 0 {
		t.Fatalf("池空应返回 202: %d %#v", status, env)
	}
	var result struct {
		Queued                bool   `json:"queued"`
		EstimatedReadySeconds int    `json:"estimatedReadySeconds"`
		VMName                string `json:"vmName"`
	}
	if err := json.Unmarshal(env.Data, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Queued || result.EstimatedReadySeconds <= 0 {
		t.Fatalf("排队信息错误: %#v", result)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, vm := range ts.pool.List() {
			if vm.Name == result.VMName && vm.State == pool.StateAllocated {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("冷启动实例未变为 allocated: %#v", ts.pool.List())
}

func TestBadRequests(t *testing.T) {
	ts := newAPITestServer(t, 1, 2, nil)
	tests := []struct {
		method, path, body string
		wantStatus         int
		wantCode           int
	}{
		{http.MethodPost, "/api/vms", `{}`, 400, CodeBadRequest},
		{http.MethodPost, "/api/vms", `{bad-json`, 400, CodeBadRequest},
		{http.MethodPost, "/api/vms", `{"sessionId":"s","imageId":"nope"}`, 409, CodePoolNotConfigured},
		{http.MethodPost, "/api/vms/missing/release", `{}`, 404, CodeNotFound},
		{http.MethodDelete, "/api/vms/missing", "", 404, CodeNotFound},
		{http.MethodDelete, "/api/vms/x?deleteDisk=maybe", "", 400, CodeBadRequest},
	}
	for _, tt := range tests {
		status, env := ts.do(t, tt.method, tt.path, tt.body, "")
		if status != tt.wantStatus || env.Code != tt.wantCode {
			t.Fatalf("%s %s = %d/%d，期望 %d/%d（msg=%s）", tt.method, tt.path, status, env.Code, tt.wantStatus, tt.wantCode, env.Msg)
		}
	}
}

func TestPoolFull(t *testing.T) {
	ts := newAPITestServer(t, 1, 1, nil)
	if status, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s1"}`, ""); status != 200 {
		t.Fatalf("第一次分配失败: %d %#v", status, env)
	}
	status, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s2"}`, "")
	if status != 409 || env.Code != CodePoolFull {
		t.Fatalf("应返回池满 409/%d，实际 %d/%d", CodePoolFull, status, env.Code)
	}
}

func TestTokenAuth(t *testing.T) {
	ts := newAPITestServer(t, 1, 2, func(c *config.Config) { c.APIToken = "top-secret" })
	if status, _ := ts.do(t, http.MethodGet, "/healthz", "", ""); status != 200 {
		t.Fatalf("healthz 不需要 token，实际 %d", status)
	}
	status, env := ts.do(t, http.MethodGet, "/api/pool", "", "")
	if status != 401 || env.Code != CodeUnauthorized {
		t.Fatalf("无 token 应 401，实际 %d/%d", status, env.Code)
	}
	if status, _ := ts.do(t, http.MethodGet, "/api/pool", "", "top-secret"); status != 200 {
		t.Fatalf("正确 token 应 200，实际 %d", status)
	}

	req, _ := http.NewRequest(http.MethodGet, ts.url+"/api/pool", nil)
	req.Header.Set("X-Node-Token", "top-secret")
	resp, err := ts.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("X-Node-Token 应 200，实际 %d", resp.StatusCode)
	}
}

func TestResetEndpoint(t *testing.T) {
	ts := newAPITestServer(t, 1, 1, nil)
	_, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s1"}`, "")
	var alloc struct {
		VMName string `json:"vmName"`
	}
	if err := json.Unmarshal(env.Data, &alloc); err != nil {
		t.Fatal(err)
	}
	status, env := ts.do(t, http.MethodPost, "/api/vms/"+alloc.VMName+"/reset?hard=1", "", "")
	if status != 202 || env.Code != 0 {
		t.Fatalf("硬重置应 202: %d %#v", status, env)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, vm := range ts.pool.List() {
			if vm.Name == alloc.VMName && vm.State == pool.StateReady {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("硬重置后未 ready: %#v", ts.pool.List())
}

func TestReplenishEndpoint(t *testing.T) {
	ts := newAPITestServer(t, 0, 2, nil)
	status, env := ts.do(t, http.MethodPost, "/api/pool/replenish", `{"count":1}`, "")
	if status != 202 || env.Code != 0 {
		t.Fatalf("补池应 202: %d %#v", status, env)
	}
	var result struct {
		Started int `json:"started"`
	}
	if err := json.Unmarshal(env.Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Started != 1 {
		t.Fatalf("补池数量错误: %#v", result)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if ts.pool.Stats().Ready == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("补池未完成: %#v", ts.pool.Stats())
}

func TestDeleteEndpoint(t *testing.T) {
	ts := newAPITestServer(t, 1, 2, nil)
	vm := ts.pool.List()[0]
	status, env := ts.do(t, http.MethodDelete, "/api/vms/"+vm.Name+"?deleteDisk=false", "", "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("删除失败: %d %#v", status, env)
	}
	var result struct {
		VMName     string `json:"vmName"`
		DeleteDisk bool   `json:"deleteDisk"`
	}
	if err := json.Unmarshal(env.Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.VMName != vm.Name || result.DeleteDisk {
		t.Fatalf("删除结果错误: %#v", result)
	}
}
