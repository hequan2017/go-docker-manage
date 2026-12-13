package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// testEnvelope 统一响应体，只保留测试关心的字段。
type testEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// newNodeTokenTestServer 构造带临时 SQLite 的控制面；Enabled 保持默认 false。
func newNodeTokenTestServer(t *testing.T) (*Server, *gorm.DB) {
	t.Helper()
	cfg := config.Config{NodeAgent: config.NodeAgentConfig{Token: "legacy-shared-token"}}
	if err := cfg.Normalize(); err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	db, err := store.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(db); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})
	return New(cfg, db), db
}

// createTestNode 直接写库创建节点；token 为空表示未配置独立令牌。
func createTestNode(t *testing.T, db *gorm.DB, name, agentKey, token string) store.Node {
	t.Helper()
	node := store.Node{
		Name:           name,
		AgentKey:       agentKey,
		Host:           "127.0.0.1",
		AgentPort:      8091,
		Capacity:       8,
		Status:         store.NodeOnline,
		GPUCount:       1,
		AgentTokenHash: hashAgentToken(token),
	}
	if token == "" {
		node.AgentTokenHash = ""
	}
	if err := db.Create(&node).Error; err != nil {
		t.Fatalf("create node %s: %v", name, err)
	}
	return node
}

// doRequest 发起一次请求并解析统一响应体。
func doRequest(t *testing.T, ts *httptest.Server, method, path, header, token string, body any) (int, testEnvelope) {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, ts.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if header != "" {
		req.Header.Set(header, token)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var env testEnvelope
	if err := json.NewDecoder(resp.Body).Decode(&env); err != nil {
		t.Fatalf("%s %s decode: %v", method, path, err)
	}
	return resp.StatusCode, env
}

// TestNodeAgentPerNodeTokenIsolation 两个节点 + 两个令牌：
// 领取任务忽略他人 nodeId、跨节点回报 403、跨节点心跳 403，本节点心跳 200。
func TestNodeAgentPerNodeTokenIsolation(t *testing.T) {
	s, db := newNodeTokenTestServer(t)
	nodeA := createTestNode(t, db, "node-a", "agent-a", "token-a")
	nodeB := createTestNode(t, db, "node-b", "agent-b", "token-b")

	taskA := store.DeployTask{NodeID: nodeA.ID, NodeName: nodeA.Name, ImageID: 1, ImageName: "win11-base", Action: store.DeployActionReinstall, Status: store.DeployPending}
	taskB := store.DeployTask{NodeID: nodeB.ID, NodeName: nodeB.Name, ImageID: 1, ImageName: "win11-base", Action: store.DeployActionReinstall, Status: store.DeployPending}
	if err := db.Create(&taskA).Error; err != nil {
		t.Fatalf("create taskA: %v", err)
	}
	if err := db.Create(&taskB).Error; err != nil {
		t.Fatalf("create taskB: %v", err)
	}

	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	type taskPayload struct {
		Task *struct {
			ID     int64 `json:"id"`
			NodeID int64 `json:"nodeId"`
		} `json:"task"`
	}

	// B 用自己的令牌领取，即使 query 写 A 的 nodeId 也只能拿到 B 的任务。
	status, env := doRequest(t, ts, http.MethodGet, fmt.Sprintf("/api/node-agent/tasks?nodeId=%d", nodeA.ID), "X-Node-Token", "token-b", nil)
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("B 领取任务应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
	var got taskPayload
	if err := json.Unmarshal(env.Data, &got); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if got.Task == nil || got.Task.ID != taskB.ID || got.Task.NodeID != nodeB.ID {
		t.Fatalf("B 应领到自己的任务 %d，实际 %+v", taskB.ID, got.Task)
	}

	// A 的令牌回报 B 的 running 任务 → 403，且任务状态不被改写。
	status, env = doRequest(t, ts, http.MethodPost, fmt.Sprintf("/api/node-agent/tasks/%d/result", taskB.ID), "X-Node-Token", "token-a", map[string]any{"status": "success"})
	if status != http.StatusForbidden || env.Code != CodeForbidden {
		t.Fatalf("跨节点回报应 403，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
	var reloadB store.DeployTask
	if err := db.First(&reloadB, taskB.ID).Error; err != nil {
		t.Fatalf("reload taskB: %v", err)
	}
	if reloadB.Status != store.DeployRunning {
		t.Fatalf("跨节点回报不应改写任务，实际状态 %s", reloadB.Status)
	}

	// A 用自己的令牌领取，query 写 B 的 nodeId 也只拿到 A 的任务。
	status, env = doRequest(t, ts, http.MethodGet, fmt.Sprintf("/api/node-agent/tasks?nodeId=%d", nodeB.ID), "X-Node-Token", "token-a", nil)
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("A 领取任务应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
	if err := json.Unmarshal(env.Data, &got); err != nil {
		t.Fatalf("decode task: %v", err)
	}
	if got.Task == nil || got.Task.ID != taskA.ID || got.Task.NodeID != nodeA.ID {
		t.Fatalf("A 应领到自己的任务 %d，实际 %+v", taskA.ID, got.Task)
	}
	// A 回报自己节点的 running 任务 → 200（确认归属校验不是一律拒绝）。
	status, env = doRequest(t, ts, http.MethodPost, fmt.Sprintf("/api/node-agent/tasks/%d/result", taskA.ID), "X-Node-Token", "token-a", map[string]any{"status": "success"})
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("本节点回报应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}

	// A 的令牌给 B 打心跳 → 403（数字主键、agentKey 都试一次）。
	for _, key := range []string{fmt.Sprintf("%d", nodeB.ID), nodeB.AgentKey, nodeB.Name} {
		status, env = doRequest(t, ts, http.MethodPost, "/api/admin/nodes/"+key+"/heartbeat", "Authorization", "Bearer token-a", map[string]any{"activeSessions": 1})
		if status != http.StatusForbidden || env.Code != CodeForbidden {
			t.Fatalf("跨节点心跳 nodeKey=%s 应 403，实际 %d code=%d msg=%s", key, status, env.Code, env.Msg)
		}
	}

	// A 用自己的 agentKey 打心跳 → 200，且响应只带 hasAgentToken。
	status, env = doRequest(t, ts, http.MethodPost, "/api/admin/nodes/"+nodeA.AgentKey+"/heartbeat", "Authorization", "Bearer token-a", map[string]any{"activeSessions": 1, "capacity": 8, "status": "online"})
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("本节点心跳应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
	var hb struct {
		Node struct {
			ID            int64 `json:"id"`
			HasAgentToken bool  `json:"hasAgentToken"`
		} `json:"node"`
	}
	if err := json.Unmarshal(env.Data, &hb); err != nil {
		t.Fatalf("decode heartbeat: %v", err)
	}
	if hb.Node.ID != nodeA.ID || !hb.Node.HasAgentToken {
		t.Fatalf("心跳响应节点不符：%+v", hb.Node)
	}
	if strings.Contains(string(env.Data), "agentTokenHash") || strings.Contains(string(env.Data), "token-a") {
		t.Fatalf("心跳响应不应包含令牌或哈希：%s", string(env.Data))
	}
}

// TestLegacyNodeTokenFallback 全局令牌只能覆盖“未配置独立令牌”的节点。
func TestLegacyNodeTokenFallback(t *testing.T) {
	s, db := newNodeTokenTestServer(t)
	withToken := createTestNode(t, db, "node-with-token", "with-token", "token-a")
	legacy := createTestNode(t, db, "node-legacy", "legacy", "")

	pendingA := store.DeployTask{NodeID: withToken.ID, NodeName: withToken.Name, ImageID: 1, ImageName: "win11-base", Action: store.DeployActionReinstall, Status: store.DeployPending}
	runningA := store.DeployTask{NodeID: withToken.ID, NodeName: withToken.Name, ImageID: 1, ImageName: "win11-base", Action: store.DeployActionReinstall, Status: store.DeployRunning}
	pendingLegacy := store.DeployTask{NodeID: legacy.ID, NodeName: legacy.Name, ImageID: 1, ImageName: "win11-base", Action: store.DeployActionReinstall, Status: store.DeployPending}
	for _, task := range []*store.DeployTask{&pendingA, &runningA, &pendingLegacy} {
		if err := db.Create(task).Error; err != nil {
			t.Fatalf("create task: %v", err)
		}
	}

	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	// 全局令牌访问已配置独立令牌的节点：领取、回报、心跳全部 403。
	status, env := doRequest(t, ts, http.MethodGet, fmt.Sprintf("/api/node-agent/tasks?nodeId=%d", withToken.ID), "X-Node-Token", "legacy-shared-token", nil)
	if status != http.StatusForbidden || env.Code != CodeForbidden {
		t.Fatalf("全局令牌领取已配令牌节点应 403，实际 %d code=%d", status, env.Code)
	}
	status, env = doRequest(t, ts, http.MethodPost, fmt.Sprintf("/api/node-agent/tasks/%d/result", runningA.ID), "X-Node-Token", "legacy-shared-token", map[string]any{"status": "failed"})
	if status != http.StatusForbidden || env.Code != CodeForbidden {
		t.Fatalf("全局令牌回报已配令牌节点应 403，实际 %d code=%d", status, env.Code)
	}
	status, env = doRequest(t, ts, http.MethodPost, "/api/admin/nodes/"+withToken.AgentKey+"/heartbeat", "Authorization", "Bearer legacy-shared-token", map[string]any{"activeSessions": 0})
	if status != http.StatusForbidden || env.Code != CodeForbidden {
		t.Fatalf("全局令牌给已配令牌节点心跳应 403，实际 %d code=%d", status, env.Code)
	}

	// 未配置独立令牌的节点仍可用全局令牌（开发兼容）。
	status, env = doRequest(t, ts, http.MethodPost, "/api/admin/nodes/"+legacy.AgentKey+"/heartbeat", "Authorization", "Bearer legacy-shared-token", map[string]any{"activeSessions": 0})
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("全局令牌给未配令牌节点心跳应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
	status, env = doRequest(t, ts, http.MethodGet, fmt.Sprintf("/api/node-agent/tasks?nodeId=%d", legacy.ID), "X-Node-Token", "legacy-shared-token", nil)
	if status != http.StatusOK || env.Code != CodeOK {
		t.Fatalf("全局令牌领取未配令牌节点任务应 200，实际 %d code=%d msg=%s", status, env.Code, env.Msg)
	}
}

// TestAdminAgentTokenWriteOnly 管理端 agentToken 只写不读：
// 创建只返回 hasAgentToken，留空不修改，clearAgentToken=true 才清除。
func TestAdminAgentTokenWriteOnly(t *testing.T) {
	s, db := newNodeTokenTestServer(t)

	createBody := `{"name":"edge-1","host":"10.0.0.8","agentPort":8091,"capacity":8,"agentToken":"node-secret-1"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(createBody))
	s.handleAdminCreateNode(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建节点应 200，实际 %d：%s", rec.Code, rec.Body.String())
	}
	bodyText := rec.Body.String()
	if strings.Contains(bodyText, "node-secret-1") || strings.Contains(bodyText, hashAgentToken("node-secret-1")) || strings.Contains(bodyText, "agentTokenHash") {
		t.Fatalf("创建响应泄露令牌或哈希：%s", bodyText)
	}
	var created struct {
		Data struct {
			ID            int64 `json:"id"`
			HasAgentToken bool  `json:"hasAgentToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	if created.Data.ID <= 0 || !created.Data.HasAgentToken {
		t.Fatalf("创建响应缺少 hasAgentToken：%s", bodyText)
	}
	var stored store.Node
	if err := db.First(&stored, created.Data.ID).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if stored.AgentTokenHash != hashAgentToken("node-secret-1") {
		t.Fatalf("数据库应保存 SHA-256，实际 %q", stored.AgentTokenHash)
	}
	// 同一令牌不能配置给多个节点（否则令牌无法唯一映射身份）。
	dupBody := `{"name":"edge-2","host":"10.0.0.9","agentPort":8091,"capacity":8,"agentToken":"node-secret-1"}`
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/admin/nodes", strings.NewReader(dupBody))
	s.handleAdminCreateNode(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("重复节点令牌应 409，实际 %d：%s", rec.Code, rec.Body.String())
	}

	// 更新时 agentToken 留空（或空字符串）不修改。
	id := fmt.Sprintf("%d", created.Data.ID)
	for _, body := range []string{`{"name":"edge-1-renamed"}`, `{"agentToken":""}`} {
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPut, "/api/admin/nodes/"+id, strings.NewReader(body))
		req.SetPathValue("id", id)
		s.handleAdminUpdateNode(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("更新节点应 200，实际 %d：%s", rec.Code, rec.Body.String())
		}
		if err := db.First(&stored, created.Data.ID).Error; err != nil {
			t.Fatalf("reload node: %v", err)
		}
		if stored.AgentTokenHash == "" {
			t.Fatalf("留空 agentToken 不应清除令牌，body=%s", body)
		}
	}

	// clearAgentToken=true 显式清除。
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/admin/nodes/"+id, strings.NewReader(`{"clearAgentToken":true}`))
	req.SetPathValue("id", id)
	s.handleAdminUpdateNode(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("清除令牌应 200，实际 %d：%s", rec.Code, rec.Body.String())
	}
	if err := db.First(&stored, created.Data.ID).Error; err != nil {
		t.Fatalf("reload node: %v", err)
	}
	if stored.AgentTokenHash != "" {
		t.Fatalf("clearAgentToken=true 应清除令牌，实际 %q", stored.AgentTokenHash)
	}
	var cleared struct {
		Data struct {
			HasAgentToken bool `json:"hasAgentToken"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cleared); err != nil {
		t.Fatalf("decode clear: %v", err)
	}
	if cleared.Data.HasAgentToken {
		t.Fatalf("清除后 hasAgentToken 应为 false：%s", rec.Body.String())
	}
}
