package api

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
)

// TestReleaseBySessionEndpoint 覆盖控制面分配超时后按 sessionId 兜底释放的主路径：
// allocated 释放 → 池恢复；重复调用幂等（404）；找不到返回 404；缺少 sessionId 返回 400。
func TestReleaseBySessionEndpoint(t *testing.T) {
	ts := newAPITestServer(t, 1, 1, nil)
	name := allocateVM(t, ts, "s-1")

	if status, env := ts.do(t, http.MethodPost, "/api/vms/release-by-session", `{}`, ""); status != 400 || env.Code != CodeBadRequest {
		t.Fatalf("缺少 sessionId 应返回 400/%d，实际 %d/%d", CodeBadRequest, status, env.Code)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/release-by-session", `{"sessionId":"missing"}`, ""); status != 404 || env.Code != CodeNotFound {
		t.Fatalf("未绑定的会话应返回 404/%d，实际 %d/%d", CodeNotFound, status, env.Code)
	}

	status, env := ts.do(t, http.MethodPost, "/api/vms/release-by-session", `{"sessionId":"s-1"}`, "")
	if status != 200 || env.Code != 0 {
		t.Fatalf("按会话释放失败: %d %#v", status, env)
	}
	var result struct {
		SessionID string  `json:"sessionId"`
		VMName    string  `json:"vmName"`
		Action    string  `json:"action"`
		Released  bool    `json:"released"`
		Accepted  bool    `json:"accepted"`
		VM        pool.VM `json:"vm"`
	}
	if err := json.Unmarshal(env.Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.SessionID != "s-1" || result.VMName != name || result.Action != "soft_reset" || !result.Released || result.Accepted {
		t.Fatalf("释放结果错误: %#v", result)
	}
	if result.VM.State != pool.StateReady || result.VM.SessionID != "" {
		t.Fatalf("释放后 VM 状态错误: %#v", result.VM)
	}
	if ts.backend.softResets != 1 {
		t.Fatalf("应软重置一次，实际 %d", ts.backend.softResets)
	}
	if stats := ts.pool.Stats(); stats.Allocated != 0 || stats.Ready != 1 {
		t.Fatalf("释放后池未恢复: %#v", stats)
	}

	// 重复调用幂等：实例已回池并清空 sessionId，返回 404 而不是再次重置。
	if status, env := ts.do(t, http.MethodPost, "/api/vms/release-by-session", `{"sessionId":"s-1"}`, ""); status != http.StatusNotFound || env.Code != CodeNotFound {
		t.Fatalf("重复按会话释放应返回 404，实际 %d/%d", status, env.Code)
	}
	if ts.backend.softResets != 1 {
		t.Fatalf("重复调用不应再次软重置，softResets=%d", ts.backend.softResets)
	}
}

// TestReleaseBySessionCreatingEndpoint 冷启动排队（202 creating）期间按会话释放返回 202 cancel_create。
func TestReleaseBySessionCreatingEndpoint(t *testing.T) {
	ts := newAPITestServer(t, 0, 1, nil)
	// 阻塞首次创建，保证释放请求到达时实例仍处于 creating（否则 fake 创建太快会先变成 allocated）。
	gate := make(chan struct{})
	ts.backend.mu.Lock()
	ts.backend.createWait = gate
	ts.backend.mu.Unlock()
	t.Cleanup(func() {
		select {
		case <-gate:
		default:
			close(gate)
		}
	})
	status, env := ts.do(t, http.MethodPost, "/api/vms", `{"sessionId":"s-cold"}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("池空应返回 202: %d %#v", status, env)
	}
	status, env = ts.do(t, http.MethodPost, "/api/vms/release-by-session", `{"sessionId":"s-cold"}`, "")
	if status != http.StatusAccepted || env.Code != 0 {
		t.Fatalf("创建中按会话释放应返回 202: %d %#v", status, env)
	}
	var result struct {
		Action   string `json:"action"`
		Accepted bool   `json:"accepted"`
		Released bool   `json:"released"`
	}
	if err := json.Unmarshal(env.Data, &result); err != nil {
		t.Fatal(err)
	}
	if result.Action != "cancel_create" || !result.Accepted || !result.Released {
		t.Fatalf("创建中释放结果错误: %#v", result)
	}
	close(gate)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		stats := ts.pool.Stats()
		if stats.Ready == 1 && stats.Allocated == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("释放后实例未回 ready: %#v", ts.pool.List())
}
