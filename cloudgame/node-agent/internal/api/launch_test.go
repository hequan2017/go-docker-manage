package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
)

// fakeLauncher 记录 launch 调用，可模拟串行、超时与失败。
type fakeLauncher struct {
	mu          sync.Mutex
	calls       int
	inflight    int
	maxInflight int
	requests    []hyperv.LaunchRequest
	delay       time.Duration
	block       bool
	err         error
}

func (l *fakeLauncher) LaunchAgent(ctx context.Context, req hyperv.LaunchRequest) (hyperv.LaunchResult, error) {
	l.mu.Lock()
	l.calls++
	l.inflight++
	if l.inflight > l.maxInflight {
		l.maxInflight = l.inflight
	}
	l.requests = append(l.requests, req)
	delay, block, err := l.delay, l.block, l.err
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		l.inflight--
		l.mu.Unlock()
	}()
	if block {
		<-ctx.Done()
		return hyperv.LaunchResult{}, ctx.Err()
	}
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return hyperv.LaunchResult{}, ctx.Err()
		}
	}
	if err != nil {
		return hyperv.LaunchResult{}, err
	}
	return hyperv.LaunchResult{SessionNo: req.SessionNo, PID: 4321}, nil
}

func (l *fakeLauncher) snapshot() (calls, maxInflight int, requests []hyperv.LaunchRequest) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.calls, l.maxInflight, append([]hyperv.LaunchRequest(nil), l.requests...)
}

// launchBody 构造合法的 launch 请求体；sessionNo 用于幂等/归属判断。
func launchBody(sessionNo string) string {
	return fmt.Sprintf(`{"sessionNo":%q,"signalingUrl":"ws://127.0.0.1:18443/ws","token":"agent-token","width":1920,"height":1080,"fps":60,"bitrateKbps":15000,"gameId":"3"}`, sessionNo)
}

// allocateVM 通过分配接口拿一台虚拟机名。
func allocateVM(t *testing.T, ts *testServer, sessionID string) string {
	t.Helper()
	status, env := ts.do(t, http.MethodPost, "/api/vms", fmt.Sprintf(`{"sessionId":%q}`, sessionID), "")
	if status != http.StatusOK {
		t.Fatalf("分配失败: %d %#v", status, env)
	}
	var data struct {
		VMName string `json:"vmName"`
	}
	if err := json.Unmarshal(env.Data, &data); err != nil || data.VMName == "" {
		t.Fatalf("分配响应缺少 vmName: %s %v", string(env.Data), err)
	}
	return data.VMName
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
	if cond() {
		return
	}
	t.Fatalf("等待超时：%s", msg)
}

func (s *Server) launchGateCount() int {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	return len(s.launchGates)
}

// TestLaunchErrorPaths 覆盖 launch 的 404/409/412 分支。
func TestLaunchErrorPaths(t *testing.T) {
	ts := newAPITestServerWith(t, 1, 2, nil, WithAgentLauncher(&fakeLauncher{}))
	ready := ts.pool.List()[0]
	if ready.State != "ready" {
		t.Fatalf("测试前置：应有一台 ready 实例，实际 %#v", ready)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+ready.Name+"/launch", launchBody("CG1"), ""); status != 409 || env.Code != CodeConflict {
		t.Fatalf("未分配的实例应返回 409/%d，实际 %d/%d", CodeConflict, status, env.Code)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/missing/launch", launchBody("CG1"), ""); status != 404 || env.Code != CodeNotFound {
		t.Fatalf("不存在的实例应返回 404/%d，实际 %d/%d", CodeNotFound, status, env.Code)
	}
	// 测试配置未设置 guest 凭据：已分配实例应返回 412 而不是 500。
	name := allocateVM(t, ts, "s-1")
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/launch", launchBody("CG1"), ""); status != 412 || env.Code != CodePreconditionFailed {
		t.Fatalf("缺少 guest 凭据应返回 412/%d，实际 %d/%d（%s）", CodePreconditionFailed, status, env.Code, env.Msg)
	}
}

// TestLaunchTimeoutReturns504 launch 超时必须返回 504 与中文原因。
func TestLaunchTimeoutReturns504(t *testing.T) {
	launcher := &fakeLauncher{block: true}
	ts := newAPITestServerWith(t, 1, 2, func(c *config.Config) {
		c.GuestUser = "cgadmin"
		c.GuestPassword = "secret"
		c.LaunchTimeoutSeconds = 1
	}, WithAgentLauncher(launcher))
	name := allocateVM(t, ts, "s-1")
	start := time.Now()
	status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/launch", launchBody("CG1"), "")
	elapsed := time.Since(start)
	if status != 504 || env.Code != CodeGatewayTimeout {
		t.Fatalf("超时应返回 504/%d，实际 %d/%d（%s）", CodeGatewayTimeout, status, env.Code, env.Msg)
	}
	if elapsed < 900*time.Millisecond || elapsed > 5*time.Second {
		t.Fatalf("超时耗时不符合预期: %s", elapsed)
	}
	if calls, _, _ := launcher.snapshot(); calls != 1 {
		t.Fatalf("超时请求不应重试，calls=%d", calls)
	}
}

// TestLaunchSerializedAndGateCleaned 同一台虚拟机的 launch 必须串行，且 gate 在结束后清理。
func TestLaunchSerializedAndGateCleaned(t *testing.T) {
	launcher := &fakeLauncher{delay: 20 * time.Millisecond}
	ts := newAPITestServerWith(t, 1, 2, func(c *config.Config) {
		c.GuestUser = "cgadmin"
		c.GuestPassword = "secret"
	}, WithAgentLauncher(launcher))
	name := allocateVM(t, ts, "s-1")

	const concurrency = 6
	var wg sync.WaitGroup
	statuses := make([]int, concurrency)
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			body := bytes.NewBufferString(launchBody(fmt.Sprintf("CG-%d", idx)))
			req, err := http.NewRequest(http.MethodPost, ts.url+"/api/vms/"+name+"/launch", body)
			if err != nil {
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := ts.client.Do(req)
			if err != nil {
				return
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			statuses[idx] = resp.StatusCode
		}(i)
	}
	wg.Wait()
	for i, status := range statuses {
		if status != http.StatusOK {
			t.Fatalf("第 %d 个并发 launch 失败: %d", i, status)
		}
	}
	calls, maxInflight, _ := launcher.snapshot()
	if calls != concurrency {
		t.Fatalf("launch 调用次数错误: %d", calls)
	}
	if maxInflight != 1 {
		t.Fatalf("同一台虚拟机的 launch 应串行，最大并发为 %d", maxInflight)
	}
	waitUntil(t, 2*time.Second, func() bool { return ts.server.launchGateCount() == 0 }, "launch gate 未清理")
}

// TestLaunchAfterReleaseConflict 释放后不能再向该实例拉起 cg-agent。
func TestLaunchAfterReleaseConflict(t *testing.T) {
	ts := newAPITestServerWith(t, 1, 2, nil, WithAgentLauncher(&fakeLauncher{}))
	name := allocateVM(t, ts, "s-1")
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/release", `{}`, ""); status != http.StatusOK {
		t.Fatalf("释放失败: %d %#v", status, env)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/launch", launchBody("CG1"), ""); status != 409 || env.Code != CodeConflict {
		t.Fatalf("释放后 launch 应返回 409/%d，实际 %d/%d", CodeConflict, status, env.Code)
	}
}

// TestReleaseIdempotentAndSessionCheck 覆盖重复释放幂等与可选 sessionId 归属校验。
func TestReleaseIdempotentAndSessionCheck(t *testing.T) {
	ts := newAPITestServer(t, 1, 1, nil)
	name := allocateVM(t, ts, "s-1")
	var first struct {
		Action string `json:"action"`
	}
	status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/release", `{}`, "")
	if status != http.StatusOK {
		t.Fatalf("第一次释放失败: %d %#v", status, env)
	}
	if err := json.Unmarshal(env.Data, &first); err != nil || first.Action != "soft_reset" {
		t.Fatalf("第一次释放应软重置: %#v %v", first, err)
	}
	var second struct {
		Action string `json:"action"`
	}
	status, env = ts.do(t, http.MethodPost, "/api/vms/"+name+"/release", `{}`, "")
	if status != http.StatusOK || json.Unmarshal(env.Data, &second) != nil || second.Action != "noop" {
		t.Fatalf("重复释放应返回 noop: %d %#v", status, env)
	}
	if ts.backend.softResets != 1 {
		t.Fatalf("重复释放不应再次软重置，softResets=%d", ts.backend.softResets)
	}

	// 新会话复用同一实例后，携带旧 sessionId 的延迟释放必须被拒绝。
	if got := allocateVM(t, ts, "s-2"); got != name {
		t.Fatalf("应复用同一台实例: %s/%s", got, name)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/release", `{"sessionId":"s-1"}`, ""); status != 409 || env.Code != CodeConflict {
		t.Fatalf("会话不一致应返回 409/%d，实际 %d/%d（%s）", CodeConflict, status, env.Code, env.Msg)
	}
	if status, env := ts.do(t, http.MethodPost, "/api/vms/"+name+"/release", `{"sessionId":"s-2"}`, ""); status != http.StatusOK {
		t.Fatalf("正确会话标识的释放失败: %d %#v", status, env)
	}
}
