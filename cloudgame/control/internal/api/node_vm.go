package api

// 本文件负责控制面与节点 node-agent 虚拟机池的对接：
//   - 创建会话时申请预热 VM（200 直接分配 / 202 排队轮询）
//   - 停止、强杀、超时回收时异步释放 VM
//   - 管理端代理节点池状态 GET /api/admin/nodes/{id}/pool
// node-agent 的接口契约见 cloudgame/docs/node-runtime.md §10。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/zeromicro/go-zero/core/logx"
	"gorm.io/gorm"
)

// node-agent 返回的虚拟机状态（与 node-agent/internal/pool 的状态常量保持一致）。
const (
	nodeVMStateReady     = "ready"
	nodeVMStateAllocated = "allocated"
	nodeVMStateFailed    = "failed"
)

// errSessionLost 表示会话在申请虚拟机期间已被停止/失败，调用方不应再改状态。
var errSessionLost = errors.New("会话已结束")

// sessionStatusForCreate 决定新会话的初始状态：走虚拟机池时先 creating，
// 由节点分配结果再切 running；否则保持旧行为直接 running。
func sessionStatusForCreate(useNodeAgent bool) string {
	if useNodeAgent {
		return store.SessionCreating
	}
	return store.SessionRunning
}

// nodeAgentResponse node-agent 的原始 HTTP 响应。
type nodeAgentResponse struct {
	Status int
	Body   []byte
}

// nodeAgentEnvelope node-agent 统一响应 {code,msg,data}。
type nodeAgentEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// nodeAgentTimeout 读取配置的节点调用超时，兜底 5 秒。
func (s *Server) nodeAgentTimeout() time.Duration {
	timeout := time.Duration(s.cfg.NodeAgent.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return timeout
}

// callNodeAgent 调用节点 node-agent；超时由配置 NodeAgent.TimeoutMs 控制。
// 节点共享令牌通过 X-Node-Token 传递（node-agent 配置了 APIToken 时必需）。
func (s *Server) callNodeAgent(ctx context.Context, method, agentURL, path string, payload any) (*nodeAgentResponse, error) {
	endpoint := strings.TrimRight(strings.TrimSpace(agentURL), "/") + path
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("编码请求失败: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fmt.Errorf("构造节点请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token := strings.TrimSpace(s.cfg.NodeAgent.Token); token != "" {
		req.Header.Set("X-Node-Token", token)
	}
	client := &http.Client{Timeout: s.nodeAgentTimeout()}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("读取节点响应失败: %w", err)
	}
	return &nodeAgentResponse{Status: resp.StatusCode, Body: data}, nil
}

// nodeAgentMessage 从节点响应里提取可读错误信息，避免把整段 JSON 拼进错误。
func nodeAgentMessage(body []byte) string {
	var env nodeAgentEnvelope
	if err := json.Unmarshal(body, &env); err == nil && strings.TrimSpace(env.Msg) != "" {
		return env.Msg
	}
	text := strings.TrimSpace(string(body))
	if text == "" {
		return "空响应"
	}
	return truncateRunes(text, 200)
}

// vmAllocation 申请虚拟机结果。
type vmAllocation struct {
	// Accepted true 表示 node-agent 返回 202：池空已现场创建，需要轮询等待。
	Accepted bool
	// VMName 分配的虚拟机名。
	VMName string
	// EstimatedReadySeconds 预计就绪秒数（202 时有意义）。
	EstimatedReadySeconds int
}

// allocateSessionVM 向节点申请一台虚拟机。
// 200：池命中，已 allocated；202：池空已创建，返回预计等待时间。
func (s *Server) allocateSessionVM(ctx context.Context, agentURL string, st *store.Session) (*vmAllocation, error) {
	payload := map[string]string{
		"sessionId": st.SessionNo,
		"imageId":   s.cfg.NodeAgent.ImageID,
		"gameId":    strconv.FormatInt(st.GameID, 10),
	}
	res, err := s.callNodeAgent(ctx, http.MethodPost, agentURL, "/api/vms", payload)
	if err != nil {
		return nil, fmt.Errorf("请求节点分配虚拟机失败: %w", err)
	}
	if res.Status != http.StatusOK && res.Status != http.StatusAccepted {
		return nil, fmt.Errorf("节点分配虚拟机失败（HTTP %d）：%s", res.Status, nodeAgentMessage(res.Body))
	}
	var env nodeAgentEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return nil, fmt.Errorf("节点分配响应不是合法 JSON: %w", err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("节点分配虚拟机失败（code=%d）：%s", env.Code, env.Msg)
	}
	var data struct {
		VM struct {
			VMName string `json:"vmName"`
			State  string `json:"state"`
		} `json:"vm"`
		VMName                string `json:"vmName"`
		EstimatedReadySeconds int    `json:"estimatedReadySeconds"`
	}
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			return nil, fmt.Errorf("解析节点分配结果失败: %w", err)
		}
	}
	vmName := strings.TrimSpace(data.VMName)
	if vmName == "" {
		vmName = strings.TrimSpace(data.VM.VMName)
	}
	if vmName == "" {
		return nil, errors.New("节点未返回虚拟机名")
	}
	estimated := data.EstimatedReadySeconds
	if res.Status == http.StatusAccepted && estimated <= 0 {
		// 节点没给预计时间时用配置的就绪超时兜底，便于客户端展示排队倒计时。
		estimated = s.cfg.NodeAgent.ReadyTimeoutSeconds
	}
	return &vmAllocation{
		Accepted:              res.Status == http.StatusAccepted,
		VMName:                vmName,
		EstimatedReadySeconds: estimated,
	}, nil
}

// markSessionAllocating 记录 202 分配到的虚拟机名与预计时间。
// 条件更新失败说明会话已被停止/失败，调用方需要立即释放该虚拟机。
func (s *Server) markSessionAllocating(st *store.Session, vmName string, estimated int) error {
	res := s.db.Model(&store.Session{}).
		Where("id = ? AND status = ?", st.ID, store.SessionCreating).
		Updates(map[string]any{
			"vm_name":                 vmName,
			"estimated_ready_seconds": estimated,
		})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return errSessionLost
	}
	st.VMName = vmName
	st.EstimatedReadySeconds = estimated
	return nil
}

// markSessionRunningByID 把 creating 会话切到 running 并开始计费；
// 返回 false 表示会话已不在 creating（被停止/失败），此时不应覆盖状态。
func (s *Server) markSessionRunningByID(sessionID int64, vmName string) (bool, error) {
	now := time.Now()
	res := s.db.Model(&store.Session{}).
		Where("id = ? AND status = ?", sessionID, store.SessionCreating).
		Updates(map[string]any{
			"status":                  store.SessionRunning,
			"vm_name":                 vmName,
			"started_at":              &now,
			"last_heartbeat_at":       &now,
			"estimated_ready_seconds": 0,
			"used_seconds":            0,
			"last_error":              "",
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// markSessionRunning 200 快路径：更新内存里的会话视图，供创建响应直接返回。
func (s *Server) markSessionRunning(st *store.Session, vmName string) error {
	ok, err := s.markSessionRunningByID(st.ID, vmName)
	if err != nil {
		return err
	}
	if !ok {
		// 会话在分配期间被停止，立即释放刚分配到的虚拟机，避免池被长期占用。
		s.releaseVMAsync(st.NodeID, vmName)
		return errSessionLost
	}
	now := time.Now()
	st.Status = store.SessionRunning
	st.VMName = vmName
	st.StartedAt = now
	st.LastHeartbeatAt = &now
	st.EstimatedReadySeconds = 0
	st.UsedSeconds = 0
	st.LastError = ""
	return nil
}

// failCreatingSession 把创建中的会话置为 failed 并释放节点并发；
// 条件更新保证与 stop/kill 并发时只释放一次。
func (s *Server) failCreatingSession(sessionID int64, reason string) {
	var out store.Session
	changed := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&out, sessionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if out.Status != store.SessionCreating {
			return nil
		}
		now := time.Now()
		res := tx.Model(&store.Session{}).
			Where("id = ? AND status = ?", sessionID, store.SessionCreating).
			Updates(map[string]any{
				"status":                  store.SessionFailed,
				"ended_at":                &now,
				"estimated_ready_seconds": 0,
				"last_error":              truncateRunes(reason, 255),
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return nil
		}
		if err := tx.Model(&store.Node{}).
			Where("id = ? AND active_sessions > 0", out.NodeID).
			UpdateColumn("active_sessions", gorm.Expr("active_sessions - 1")).Error; err != nil {
			return err
		}
		out.Status = store.SessionFailed
		out.EndedAt = &now
		out.EstimatedReadySeconds = 0
		out.LastError = reason
		changed = true
		return nil
	})
	if err != nil {
		logx.Errorf("会话 %d 置 failed 失败: %v", sessionID, err)
		return
	}
	if !changed {
		return
	}
	logx.Errorf("会话 %s 分配虚拟机失败：%s", out.SessionNo, reason)
	s.releaseVMAsync(out.NodeID, out.VMName)
}

// startVMPoll 启动后台协程轮询 202 排队的虚拟机状态。
func (s *Server) startVMPoll(sessionID int64, agentURL, vmName string) {
	go s.pollVMReady(sessionID, agentURL, vmName)
}

// pollVMReady 每 PollIntervalMs 查询一次节点虚拟机列表，直到 ready/allocated 或超时。
func (s *Server) pollVMReady(sessionID int64, agentURL, vmName string) {
	interval := time.Duration(s.cfg.NodeAgent.PollIntervalMs) * time.Millisecond
	if interval <= 0 {
		interval = 2 * time.Second
	}
	timeout := time.Duration(s.cfg.NodeAgent.ReadyTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		var st store.Session
		if err := s.db.Select("id", "session_no", "status", "node_id", "vm_name").First(&st, sessionID).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				logx.Errorf("轮询会话 %d 失败: %v", sessionID, err)
			}
			return
		}
		// 会话已被停止/强杀/失败：停止轮询，释放由结算流程负责。
		if st.Status != store.SessionCreating {
			return
		}

		state, err := s.fetchVMState(context.Background(), agentURL, vmName)
		if err == nil {
			switch state {
			case nodeVMStateReady, nodeVMStateAllocated:
				ok, markErr := s.markSessionRunningByID(sessionID, vmName)
				if markErr != nil {
					logx.Errorf("会话 %s 置 running 失败: %v", st.SessionNo, markErr)
					return
				}
				if ok {
					logx.Infof("会话 %s 的虚拟机 %s 已就绪，开始计费", st.SessionNo, vmName)
				}
				return
			case nodeVMStateFailed:
				s.failCreatingSession(sessionID, "节点虚拟机创建失败")
				return
			}
		} else {
			logx.Errorf("查询会话 %s 的虚拟机状态失败: %v", st.SessionNo, err)
		}

		wait := time.Until(deadline)
		if wait <= 0 {
			s.failCreatingSession(sessionID, fmt.Sprintf("等待节点虚拟机就绪超时（%d 秒）", s.cfg.NodeAgent.ReadyTimeoutSeconds))
			return
		}
		if wait > interval {
			wait = interval
		}
		time.Sleep(wait)
	}
}

// fetchVMState 从节点 GET /api/vms 中查找指定虚拟机的状态；未找到返回空字符串。
func (s *Server) fetchVMState(ctx context.Context, agentURL, vmName string) (string, error) {
	res, err := s.callNodeAgent(ctx, http.MethodGet, agentURL, "/api/vms", nil)
	if err != nil {
		return "", err
	}
	if res.Status != http.StatusOK {
		return "", fmt.Errorf("节点查询虚拟机失败（HTTP %d）：%s", res.Status, nodeAgentMessage(res.Body))
	}
	var env nodeAgentEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return "", fmt.Errorf("节点虚拟机响应不是合法 JSON: %w", err)
	}
	if env.Code != 0 {
		return "", fmt.Errorf("节点查询虚拟机失败（code=%d）：%s", env.Code, env.Msg)
	}
	var page struct {
		Items []struct {
			VMName string `json:"vmName"`
			State  string `json:"state"`
		} `json:"items"`
	}
	if len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, &page); err != nil {
			return "", fmt.Errorf("解析节点虚拟机列表失败: %w", err)
		}
	}
	for _, item := range page.Items {
		if item.VMName == vmName {
			return item.State, nil
		}
	}
	return "", nil
}

// releaseVMAsync 异步请求节点释放虚拟机（软重置回池）；失败只记日志，不影响结算。
func (s *Server) releaseVMAsync(nodeID int64, vmName string) {
	vmName = strings.TrimSpace(vmName)
	if vmName == "" {
		return
	}
	go func() {
		var node store.Node
		if err := s.db.First(&node, nodeID).Error; err != nil {
			logx.Errorf("释放虚拟机 %s 失败：读取节点 %d 出错: %v", vmName, nodeID, err)
			return
		}
		agentURL := strings.TrimSpace(node.AgentURL)
		if agentURL == "" {
			logx.Infof("节点 %s 未配置 agentUrl，跳过释放虚拟机 %s", node.Name, vmName)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), s.nodeAgentTimeout())
		defer cancel()
		path := "/api/vms/" + url.PathEscape(vmName) + "/release"
		res, err := s.callNodeAgent(ctx, http.MethodPost, agentURL, path, map[string]bool{"reset": true})
		if err != nil {
			logx.Errorf("释放虚拟机 %s 失败：%v", vmName, err)
			return
		}
		if res.Status < 200 || res.Status >= 300 {
			logx.Errorf("释放虚拟机 %s 失败（HTTP %d）：%s", vmName, res.Status, nodeAgentMessage(res.Body))
			return
		}
		logx.Infof("已请求节点 %s 释放虚拟机 %s", node.Name, vmName)
	}()
}

// reapStuckCreating 兜底回收创建中超过 ReadyTimeoutSeconds 的会话。
// 正常路径由 pollVMReady 处理；进程重启后遗留的 creating 会话也能被清理。
func (s *Server) reapStuckCreating() {
	timeout := time.Duration(s.cfg.NodeAgent.ReadyTimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 90 * time.Second
	}
	cutoff := time.Now().Add(-timeout)
	var list []store.Session
	if err := s.db.Where("status = ?", store.SessionCreating).
		Where("created_at < ?", cutoff).Order("id ASC").Limit(100).Find(&list).Error; err != nil {
		logx.Errorf("扫描创建中超时会话失败: %v", err)
		return
	}
	for i := range list {
		s.failCreatingSession(list[i].ID, "等待节点虚拟机就绪超时")
	}
}

// sessionEstimatedReadySeconds 返回排队中会话的剩余预计秒数；非 creating 返回 0。
func sessionEstimatedReadySeconds(st *store.Session) int {
	if st.Status != store.SessionCreating || st.EstimatedReadySeconds <= 0 {
		return 0
	}
	remain := st.EstimatedReadySeconds - int(time.Since(st.CreatedAt).Seconds())
	if remain < 0 {
		return 0
	}
	return remain
}

// handleAdminNodePool 代理节点 node-agent 的 GET /api/pool，原样返回其 JSON。
// 超时 3 秒；节点未配置 agentUrl 或上游失败统一返回 502。
func (s *Server) handleAdminNodePool(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var node store.Node
	if err := s.db.First(&node, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeNotFound, "节点不存在")
			return
		}
		respondError(w, err)
		return
	}
	agentURL := strings.TrimRight(strings.TrimSpace(node.AgentURL), "/")
	if agentURL == "" {
		writeErr(w, CodeBadGateway, "节点未配置 agentUrl，无法查询虚拟机池")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, agentURL+"/api/pool", nil)
	if err != nil {
		writeErr(w, CodeBadGateway, "构造节点池请求失败: "+err.Error())
		return
	}
	req.Header.Set("Accept", "application/json")
	if token := strings.TrimSpace(s.cfg.NodeAgent.Token); token != "" {
		req.Header.Set("X-Node-Token", token)
	}
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		writeErr(w, CodeBadGateway, "请求节点虚拟机池失败: "+err.Error())
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		writeErr(w, CodeBadGateway, "读取节点虚拟机池失败: "+err.Error())
		return
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		writeErr(w, CodeBadGateway, fmt.Sprintf("节点虚拟机池返回 HTTP %d：%s", resp.StatusCode, nodeAgentMessage(body)))
		return
	}
	// 原样透传 node-agent 的 JSON，不重新包装成控制面的 {code,msg,data}。
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
