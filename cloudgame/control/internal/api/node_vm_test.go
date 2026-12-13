package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
)

// fakeNodeAgent 内存版 node-agent：模拟“分配成功但响应慢于控制面超时”的场景，
// 并记录 release-by-session 请求，用于验证兜底回收。
type fakeNodeAgent struct {
	mu sync.Mutex
	// ready/allocated 模拟节点池；分配从 ready 取一台，释放后回 ready。
	ready     int
	allocated map[string]string // sessionId -> vmName
	// allocDelay 分配处理完成后故意延迟写响应，让控制面客户端先超时。
	allocDelay time.Duration
	// allocStatus 非 0 时分配直接返回该 HTTP 状态（模拟 409/500）。
	allocStatus int
	// vmState GET /api/vms 返回的实例状态（模拟 202 后仍在 creating）。
	vmState string

	allocRequests   []string
	releaseRequests []string
	releaseReset    []bool
	namedReleases   []string // POST /api/vms/{name}/release 收到的 vmName
	token           string
	vmsCreated      int
}

func newFakeNodeAgent(ready int) *fakeNodeAgent {
	return &fakeNodeAgent{ready: ready, allocated: make(map[string]string)}
}

func (f *fakeNodeAgent) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/vms", f.handleAllocate)
	mux.HandleFunc("GET /api/vms", f.handleListVMs)
	mux.HandleFunc("POST /api/vms/release-by-session", f.handleReleaseBySession)
	mux.HandleFunc("POST /api/vms/{name}/release", f.handleNamedRelease)
	return mux
}

func (f *fakeNodeAgent) handleNamedRelease(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.namedReleases = append(f.namedReleases, r.PathValue("name"))
	f.mu.Unlock()
	// 兜底释放已经先行回收，按名释放找不到实例，返回 404 以验证控制面不会因此报错。
	w.WriteHeader(http.StatusNotFound)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": CodeNotFound, "msg": "虚拟机不存在", "data": nil})
}

func (f *fakeNodeAgent) handleListVMs(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	state := f.vmState
	if state == "" {
		state = "allocated"
	}
	items := make([]map[string]any, 0, len(f.allocated))
	for _, vmName := range f.allocated {
		items = append(items, map[string]any{"vmName": vmName, "state": state})
	}
	f.mu.Unlock()
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 0, "msg": "ok",
		"data": map[string]any{"items": items, "total": len(items)},
	})
}

func (f *fakeNodeAgent) handleAllocate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"sessionId"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	f.allocRequests = append(f.allocRequests, req.SessionID)
	f.token = r.Header.Get("X-Node-Token")
	if f.allocStatus != 0 {
		status := f.allocStatus
		f.mu.Unlock()
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 40902, "msg": "池满", "data": nil})
		return
	}
	if f.ready > 0 {
		f.ready--
	}
	f.vmsCreated++
	vmName := fmt.Sprintf("fake-vm-%d", f.vmsCreated)
	f.allocated[req.SessionID] = vmName
	delay := f.allocDelay
	f.mu.Unlock()

	// 节点已完成分配（allocated 已落库），但响应晚于控制面超时。
	if delay > 0 {
		time.Sleep(delay)
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 0, "msg": "ok",
		"data": map[string]any{"vmName": vmName, "sessionId": req.SessionID, "queued": false},
	})
}

func (f *fakeNodeAgent) handleReleaseBySession(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID string `json:"sessionId"`
		Reset     *bool  `json:"reset"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	f.releaseRequests = append(f.releaseRequests, req.SessionID)
	reset := true
	if req.Reset != nil {
		reset = *req.Reset
	}
	f.releaseReset = append(f.releaseReset, reset)
	vmName, ok := f.allocated[req.SessionID]
	if ok {
		delete(f.allocated, req.SessionID)
		f.ready++
	}
	f.mu.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": CodeNotFound, "msg": "没有绑定会话的虚拟机", "data": nil})
		return
	}
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code": 0, "msg": "ok",
		"data": map[string]any{"sessionId": req.SessionID, "vmName": vmName, "action": "soft_reset", "released": true, "accepted": false},
	})
}

func (f *fakeNodeAgent) snapshot() (ready int, allocated map[string]string, releases []string, resets []bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	allocated = make(map[string]string, len(f.allocated))
	for k, v := range f.allocated {
		allocated[k] = v
	}
	return f.ready, allocated, append([]string(nil), f.releaseRequests...), append([]bool(nil), f.releaseReset...)
}

func (f *fakeNodeAgent) namedReleaseSnapshot() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.namedReleases...)
}

// newVMLeaseTestServer 构造带临时 SQLite 的控制面和一个 fake node-agent。
func newVMLeaseTestServer(t *testing.T, fake *fakeNodeAgent) (*Server, store.Node, string) {
	t.Helper()
	httpServer := httptest.NewServer(fake.handler())
	t.Cleanup(httpServer.Close)

	cfg := config.Config{Name: "test-control", NodeAgent: config.NodeAgentConfig{
		Token: "node-token", Enabled: true, ImageID: "win11-base",
		TimeoutMs: 100, PollIntervalMs: 200, ReadyTimeoutSeconds: 2,
	}}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	// 上面显式设置的 100ms 会被 Normalize 保留（只在 <=0 时兜底）。
	db, err := store.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(db); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	node := store.Node{
		Name: "node-1", AgentKey: "node-1", AgentURL: httpServer.URL,
		Status: store.NodeOnline, Capacity: 8, GPUCount: 1,
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node: %v", err)
	}
	return New(cfg, db), node, httpServer.URL
}

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool, msg string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !cond() {
		t.Fatalf("等待超时：%s", msg)
	}
}

// TestAllocateTimeoutThenReleaseBySession 模拟“节点分配成功但控制面拿不到 vmName”：
// 分配请求超时 → 失败分类为 uncertain → 按 sessionNo 兜底释放 → fake 池恢复 ready。
func TestAllocateTimeoutThenReleaseBySession(t *testing.T) {
	fake := newFakeNodeAgent(1)
	fake.allocDelay = 300 * time.Millisecond // 超过控制面 100ms 超时
	srv, node, _ := newVMLeaseTestServer(t, fake)
	sess := &store.Session{SessionNo: "CG202612130001", GameID: 3}

	start := time.Now()
	_, err := srv.allocateSessionVM(context.Background(), node.AgentURL, sess)
	if err == nil {
		t.Fatal("分配请求应在 100ms 超时")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("分配超时耗时异常: %s", elapsed)
	}
	if !allocationUncertain(err) {
		t.Fatalf("超时/网络错误应判定为分配结果不确定，实际 %v", err)
	}
	// 节点侧确实已经分配：ready 0、allocated 1，但控制面没有 vmName。
	ready, allocated, _, _ := fake.snapshot()
	if ready != 0 || len(allocated) != 1 {
		t.Fatalf("fake 节点应已完成分配: ready=%d allocated=%v", ready, allocated)
	}

	// 兜底释放：按 sessionNo 而非 vmName。
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := srv.releaseSessionVM(ctx, node.ID, sess.SessionNo); err != nil {
		t.Fatalf("按会话兜底释放失败: %v", err)
	}
	ready, allocated, releases, resets := fake.snapshot()
	if ready != 1 || len(allocated) != 0 {
		t.Fatalf("兜底释放后池未恢复: ready=%d allocated=%v", ready, allocated)
	}
	if len(releases) != 1 || releases[0] != sess.SessionNo || len(resets) != 1 || !resets[0] {
		t.Fatalf("release-by-session 请求内容错误: releases=%v reset=%v", releases, resets)
	}
	fake.mu.Lock()
	token := fake.token
	fake.mu.Unlock()
	if token != srv.cfg.NodeAgent.Token {
		t.Fatalf("节点令牌未透传: %q", token)
	}

	// 幂等：节点没有该会话时返回 404，控制面按成功处理，不重复报错。
	if err := srv.releaseSessionVM(ctx, node.ID, sess.SessionNo); err != nil {
		t.Fatalf("重复兜底释放应幂等成功，实际 %v", err)
	}
}

// TestAllocation4xxNotUncertain 节点明确拒绝（如池满 409）时不会留下已分配实例，不应触发兜底释放。
func TestAllocation4xxNotUncertain(t *testing.T) {
	fake := newFakeNodeAgent(0)
	fake.allocStatus = http.StatusConflict
	srv, node, _ := newVMLeaseTestServer(t, fake)
	sess := &store.Session{SessionNo: "CG202612130002", GameID: 3}
	_, err := srv.allocateSessionVM(context.Background(), node.AgentURL, sess)
	if err == nil {
		t.Fatal("409 应返回分配失败")
	}
	if allocationUncertain(err) {
		t.Fatalf("4xx 是节点明确拒绝，不应判定为不确定: %v", err)
	}
}

// TestPollTimeoutReleasesBySession 202 轮询超时：除按 vmName 释放外，再用 sessionNo 兜底释放，池恢复。
func TestPollTimeoutReleasesBySession(t *testing.T) {
	fake := newFakeNodeAgent(0)
	fake.vmState = "creating" // 节点一直停在 creating，模拟排队超时
	srv, node, _ := newVMLeaseTestServer(t, fake)
	srv.cfg.NodeAgent.ReadyTimeoutSeconds = 1
	srv.cfg.NodeAgent.PollIntervalMs = 100

	const vmName = "fake-vm-queued"
	sess := store.Session{
		SessionNo: "CG202612130004", UserID: 1, GameID: 1,
		NodeID: node.ID, NodeName: node.Name, Status: store.SessionCreating, VMName: vmName,
	}
	if err := srv.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	if err := srv.db.Model(&store.Node{}).Where("id = ?", node.ID).Update("active_sessions", 1).Error; err != nil {
		t.Fatal(err)
	}
	fake.mu.Lock()
	fake.allocated[sess.SessionNo] = vmName
	fake.mu.Unlock()

	srv.pollVMReady(sess.ID, node.AgentURL, vmName)

	waitUntil(t, 2*time.Second, func() bool {
		_, _, releases, _ := fake.snapshot()
		return len(releases) == 1
	}, "未收到 release-by-session")
	// failCreatingSession 还会按 vmName 释放一次；等它完成，避免测试清理数据库时后台协程仍在读库。
	waitUntil(t, 2*time.Second, func() bool {
		return len(fake.namedReleaseSnapshot()) == 1
	}, "未收到按名释放")

	ready, allocated, releases, _ := fake.snapshot()
	if len(releases) != 1 || releases[0] != sess.SessionNo {
		t.Fatalf("轮询超时应按会话兜底释放，实际 releases=%v", releases)
	}
	if ready != 1 || len(allocated) != 0 {
		t.Fatalf("兜底释放后池未恢复: ready=%d allocated=%v", ready, allocated)
	}
	var got store.Session
	if err := srv.db.First(&got, sess.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Status != store.SessionFailed {
		t.Fatalf("轮询超时会话应置 failed，实际 %s", got.Status)
	}
}

// TestFailCreatingSessionWithoutVMNameReleasesBySession 失败回滚时 vmName 为空（分配结果丢失），
// failCreatingSession 必须按 sessionNo 异步兜底释放。
func TestFailCreatingSessionWithoutVMNameReleasesBySession(t *testing.T) {
	fake := newFakeNodeAgent(0)
	srv, node, _ := newVMLeaseTestServer(t, fake)
	fake.mu.Lock()
	fake.allocated["CG202612130003"] = "fake-vm-orphan"
	fake.vmsCreated = 1
	fake.mu.Unlock()
	if err := srv.db.Model(&store.Node{}).Where("id = ?", node.ID).Update("active_sessions", 1).Error; err != nil {
		t.Fatal(err)
	}
	sess := store.Session{
		SessionNo: "CG202612130003", UserID: 1, GameID: 1,
		NodeID: node.ID, NodeName: node.Name, Status: store.SessionCreating,
	}
	if err := srv.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}

	srv.failCreatingSession(sess.ID, "请求节点分配虚拟机失败: context deadline exceeded")
	waitUntil(t, 3*time.Second, func() bool {
		_, _, releases, _ := fake.snapshot()
		return len(releases) == 1 && releases[0] == sess.SessionNo
	}, "未收到 release-by-session")
	ready, allocated, _, _ := fake.snapshot()
	if ready != 1 || len(allocated) != 0 {
		t.Fatalf("兜底释放后 fake 池未恢复: ready=%d allocated=%v", ready, allocated)
	}
	var got store.Session
	if err := srv.db.First(&got, sess.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Status != store.SessionFailed || got.VMName != "" {
		t.Fatalf("失败会话状态错误: status=%s vmName=%q", got.Status, got.VMName)
	}
	var reloaded store.Node
	if err := srv.db.First(&reloaded, node.ID).Error; err != nil {
		t.Fatal(err)
	}
	if reloaded.ActiveSessions != 0 {
		t.Fatalf("失败回滚应释放节点并发，实际 %d", reloaded.ActiveSessions)
	}
}

// TestReleaseSessionVMUnknownNode 节点不存在时返回错误（由 best effort 调用方只记日志）。
func TestReleaseSessionVMUnknownNode(t *testing.T) {
	fake := newFakeNodeAgent(0)
	srv, _, _ := newVMLeaseTestServer(t, fake)
	if err := srv.releaseSessionVM(context.Background(), 9999, "CG-X"); err == nil || !strings.Contains(err.Error(), "读取节点") {
		t.Fatalf("未知节点应返回读取错误，实际 %v", err)
	}
}
