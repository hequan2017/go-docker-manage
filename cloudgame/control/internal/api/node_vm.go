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
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/stream"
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
func (s *Server) callNodeAgent(ctx context.Context, method, agentURL, path string, payload any) (*nodeAgentResponse, error) {
	return s.callNodeAgentWithTimeout(ctx, s.nodeAgentTimeout(), method, agentURL, path, payload)
}

// callNodeAgentWithTimeout 同上，但由调用方指定超时（launch 需要在 guest 内起进程，耗时更长）。
// 节点共享令牌通过 X-Node-Token 传递（node-agent 配置了 APIToken 时必需，也接受 Bearer）。
func (s *Server) callNodeAgentWithTimeout(ctx context.Context, timeout time.Duration, method, agentURL, path string, payload any) (*nodeAgentResponse, error) {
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
	if timeout <= 0 {
		timeout = s.nodeAgentTimeout()
	}
	client := &http.Client{Timeout: timeout}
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

// vmAllocationError 分配失败原因。
//
// status==0 表示网络错误/超时/响应无法解析：节点可能已经完成分配，但控制面没拿到 vmName；
// status 为 HTTP 状态码时，4xx 是节点明确拒绝（池满/池未配置等），不会留下已分配的实例。
type vmAllocationError struct {
	status int
	msg    string
}

func (e *vmAllocationError) Error() string { return e.msg }

// uncertain 分配结果是否不确定（节点可能已分配但控制面没拿到 vmName）。
func (e *vmAllocationError) uncertain() bool {
	return e.status == 0 || e.status >= 500
}

// allocationUncertain 判断分配失败是否需要按 sessionNo 兜底释放：
// 网络错误/超时/5xx/响应不可解析时节点侧可能已把实例置为 allocated。
func allocationUncertain(err error) bool {
	var ae *vmAllocationError
	return errors.As(err, &ae) && ae.uncertain()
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
		return nil, &vmAllocationError{msg: fmt.Sprintf("请求节点分配虚拟机失败: %v", err)}
	}
	if res.Status != http.StatusOK && res.Status != http.StatusAccepted {
		return nil, &vmAllocationError{status: res.Status, msg: fmt.Sprintf("节点分配虚拟机失败（HTTP %d）：%s", res.Status, nodeAgentMessage(res.Body))}
	}
	var env nodeAgentEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return nil, &vmAllocationError{msg: fmt.Sprintf("节点分配响应不是合法 JSON: %v", err)}
	}
	if env.Code != 0 {
		return nil, &vmAllocationError{msg: fmt.Sprintf("节点分配虚拟机失败（code=%d）：%s", env.Code, env.Msg)}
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
			return nil, &vmAllocationError{msg: fmt.Sprintf("解析节点分配结果失败: %v", err)}
		}
	}
	vmName := strings.TrimSpace(data.VMName)
	if vmName == "" {
		vmName = strings.TrimSpace(data.VM.VMName)
	}
	if vmName == "" {
		return nil, &vmAllocationError{msg: "节点未返回虚拟机名"}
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

// markSessionVM 记录分配到的虚拟机名（200 预计时间传 0，202 传排队预计秒数）。
// 条件更新失败说明会话已被停止/失败，调用方需要立即释放该虚拟机。
func (s *Server) markSessionVM(st *store.Session, vmName string, estimated int) error {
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
		s.releaseVMAsync(st.NodeID, vmName, st.SessionNo)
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

// launchPayload node-agent POST /api/vms/{vmName}/launch 请求体，字段见 docs/integration.md §2。
type launchPayload struct {
	SessionNo    string `json:"sessionNo"`
	SignalingURL string `json:"signalingUrl"`
	Token        string `json:"token"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FPS          int    `json:"fps"`
	BitrateKbps  int    `json:"bitrateKbps"`
	GameID       string `json:"gameId"`
	Force        bool   `json:"force"`
}

// launchResult node-agent launch 成功时的返回；already=true 表示同一 sessionNo 已在运行。
type launchResult struct {
	OK        bool   `json:"ok"`
	Already   bool   `json:"already"`
	VMName    string `json:"vmName"`
	SessionNo string `json:"sessionNo"`
	PID       int    `json:"pid"`
}

// launchAgentTimeout launch 需要在 guest 内启动进程，node-agent 默认等待 15 秒
// （LaunchTimeoutSeconds），因此不能沿用分配/查询的短超时；取配置超时与 20 秒的较大值。
func (s *Server) launchAgentTimeout() time.Duration {
	timeout := s.nodeAgentTimeout()
	if timeout < 20*time.Second {
		timeout = 20 * time.Second
	}
	return timeout
}

// launchAgentOnVM 调用 node-agent 在已分配的虚拟机内拉起 cg-agent。
// 未开启 NodeAgent/LaunchAgent 或没有虚拟机时直接跳过（返回 nil）。
// 幂等由 node-agent 保证：同一 VM、同一 sessionNo 已运行会返回 already=true。
func (s *Server) launchAgentOnVM(ctx context.Context, agentURL string, st *store.Session) error {
	if !s.cfg.NodeAgent.Enabled || !s.cfg.NodeAgent.LaunchAgentEnabled() {
		return nil
	}
	vmName := strings.TrimSpace(st.VMName)
	if vmName == "" {
		return errors.New("会话未分配虚拟机，无法拉起 guest agent")
	}
	token := strings.TrimSpace(st.AgentToken)
	if token == "" {
		return errors.New("会话缺少 agent 令牌，无法拉起 guest agent")
	}
	tier, ok := stream.ResolveTier(st.Quality)
	if !ok {
		tier, _ = stream.ResolveTier(stream.DefaultTier)
	}
	payload := launchPayload{
		SessionNo:    st.SessionNo,
		SignalingURL: s.cfg.Signaling.BaseURL,
		Token:        token,
		Width:        tier.Width,
		Height:       tier.Height,
		FPS:          tier.FPS,
		BitrateKbps:  tier.BitrateKbps,
		GameID:       strconv.FormatInt(st.GameID, 10),
	}
	timeout := s.launchAgentTimeout()
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	path := "/api/vms/" + url.PathEscape(vmName) + "/launch"
	res, err := s.callNodeAgentWithTimeout(callCtx, timeout, http.MethodPost, agentURL, path, payload)
	if err != nil {
		return fmt.Errorf("请求节点拉起 guest agent 失败: %w", err)
	}
	if res.Status < 200 || res.Status >= 300 {
		return fmt.Errorf("节点拉起 guest agent 失败（HTTP %d）：%s", res.Status, nodeAgentMessage(res.Body))
	}
	result, err := parseLaunchResult(res.Body)
	if err != nil {
		return err
	}
	logx.Infof("会话 %s 的虚拟机 %s 已拉起 guest agent：pid=%d already=%v", st.SessionNo, vmName, result.PID, result.Already)
	return nil
}

// parseLaunchResult 解析 node-agent 的 launch 响应：兼容统一信封 {code,msg,data} 与直接返回 {ok,...}。
func parseLaunchResult(body []byte) (*launchResult, error) {
	var env nodeAgentEnvelope
	if err := json.Unmarshal(body, &env); err == nil && (env.Code != 0 || env.Msg != "" || len(env.Data) > 0) {
		if env.Code != 0 {
			msg := strings.TrimSpace(env.Msg)
			if msg == "" {
				msg = "未知错误"
			}
			return nil, fmt.Errorf("节点拉起 guest agent 失败（code=%d）：%s", env.Code, msg)
		}
		var out launchResult
		if len(env.Data) > 0 && string(env.Data) != "null" {
			if err := json.Unmarshal(env.Data, &out); err != nil {
				return nil, fmt.Errorf("解析节点 launch 结果失败: %w", err)
			}
		}
		return &out, nil
	}
	var out launchResult
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("节点 launch 响应不是合法 JSON: %w", err)
	}
	return &out, nil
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
	logx.Errorf("会话 %s 创建失败：%s", out.SessionNo, reason)
	// vmName 为空说明控制面没拿到分配结果（超时/5xx）；此时按 sessionNo 兜底回收。
	s.releaseVMOnFailure(out.NodeID, out.VMName, out.SessionNo)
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
		if err := s.db.Select("id", "session_no", "status", "node_id", "vm_name", "agent_token", "game_id", "quality").
			First(&st, sessionID).Error; err != nil {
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
				// 虚拟机就绪后先在 guest 内拉起 agent，成功才置 running 开始计费；
				// 失败由 failCreatingSession 统一回滚（置 failed、释放 VM、节点并发减一）。
				if launchErr := s.launchAgentOnVM(context.Background(), agentURL, &st); launchErr != nil {
					s.failCreatingSession(sessionID, launchErr.Error())
					logx.Errorf("会话 %s 拉起 guest agent 失败：%v", st.SessionNo, launchErr)
					return
				}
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
			// 轮询超时：除了按 vmName 释放，再按 sessionNo 兜底一次（节点侧幂等），
			// 覆盖节点重启/VM 记录变更导致按名释放找不到实例的情况。
			s.releaseSessionVMAsync(st.NodeID, st.SessionNo)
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
func (s *Server) releaseVMAsync(nodeID int64, vmName, sessionNo string) {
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
		res, err := s.callNodeAgent(ctx, http.MethodPost, agentURL, path, map[string]any{"reset": true, "sessionId": sessionNo})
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

// releaseSessionVMTimeout 兜底释放的超时：分配失败路径已经让用户等了 NodeAgent.TimeoutMs，
// 这里只做 best effort，固定 3 秒，避免拖住请求或后台协程。
const releaseSessionVMTimeout = 3 * time.Second

// releaseVMOnFailure 失败路径的兜底释放：
//   - 有 vmName：沿用原有按名释放；
//   - 没有 vmName（分配超时/5xx，控制面没拿到结果）：按 sessionNo 让节点回收，
//     避免节点侧已 allocated 的实例无人释放。
func (s *Server) releaseVMOnFailure(nodeID int64, vmName, sessionNo string) {
	if strings.TrimSpace(vmName) != "" {
		s.releaseVMAsync(nodeID, vmName, sessionNo)
		return
	}
	s.releaseSessionVMAsync(nodeID, sessionNo)
}

// releaseSessionVMAsync 异步按会话号兜底释放节点虚拟机（best effort）。
// 节点侧 release-by-session 幂等：找不到返回 404、已回池返回 noop，重复调用安全。
func (s *Server) releaseSessionVMAsync(nodeID int64, sessionNo string) {
	sessionNo = strings.TrimSpace(sessionNo)
	if sessionNo == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), releaseSessionVMTimeout)
		defer cancel()
		if err := s.releaseSessionVM(ctx, nodeID, sessionNo); err != nil {
			logx.Errorf("按会话兜底释放虚拟机失败（session=%s）: %v", sessionNo, err)
		}
	}()
}

// releaseSessionVM 调用 node-agent POST /api/vms/release-by-session。
// 404 表示节点上没有绑定该会话的实例（已释放或从未分配），按成功处理；
// 其他失败返回错误，由调用方决定只记日志。
func (s *Server) releaseSessionVM(ctx context.Context, nodeID int64, sessionNo string) error {
	sessionNo = strings.TrimSpace(sessionNo)
	if sessionNo == "" {
		return nil
	}
	var node store.Node
	if err := s.db.First(&node, nodeID).Error; err != nil {
		return fmt.Errorf("读取节点 %d 出错: %w", nodeID, err)
	}
	agentURL := strings.TrimRight(strings.TrimSpace(node.AgentURL), "/")
	if agentURL == "" {
		logx.Infof("节点 %s 未配置 agentUrl，跳过按会话释放虚拟机（session=%s）", node.Name, sessionNo)
		return nil
	}
	res, err := s.callNodeAgentWithTimeout(ctx, releaseSessionVMTimeout, http.MethodPost, agentURL,
		"/api/vms/release-by-session", map[string]any{"sessionId": sessionNo, "reset": true})
	if err != nil {
		return fmt.Errorf("请求节点按会话释放虚拟机失败: %w", err)
	}
	if res.Status == http.StatusNotFound {
		logx.Infof("节点 %s 上没有会话 %s 的虚拟机（已释放或从未分配），无需兜底释放", node.Name, sessionNo)
		return nil
	}
	if res.Status < 200 || res.Status >= 300 {
		return fmt.Errorf("节点按会话释放虚拟机失败（HTTP %d）：%s", res.Status, nodeAgentMessage(res.Body))
	}
	var env nodeAgentEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return fmt.Errorf("节点按会话释放响应不是合法 JSON: %w", err)
	}
	if env.Code != 0 {
		return fmt.Errorf("节点按会话释放虚拟机失败（code=%d）：%s", env.Code, env.Msg)
	}
	var data struct {
		Action   string `json:"action"`
		Released bool   `json:"released"`
		VMName   string `json:"vmName"`
	}
	if len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			return fmt.Errorf("解析节点按会话释放结果失败: %w", err)
		}
	}
	logx.Infof("已请求节点 %s 按会话 %s 兜底释放虚拟机 %s（action=%s released=%v）",
		node.Name, sessionNo, data.VMName, data.Action, data.Released)
	return nil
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

// nodePoolView 节点池代理的合并视图：pool 来自 GET /api/pool 的 data，
// items/total 来自 GET /api/vms 的 data，管理端可一次拿到汇总与逐台明细。
type nodePoolView struct {
	Pool  json.RawMessage `json:"pool"`
	Items json.RawMessage `json:"items"`
	Total int             `json:"total"`
}

// fetchNodeAgentData 调用 node-agent 并解出统一信封 {code,msg,data} 中的 data。
// HTTP 非 2xx、业务码非 0、响应不是 JSON 都转成中文错误，供上层拼 502 原因。
func (s *Server) fetchNodeAgentData(ctx context.Context, agentURL, path, what string) (json.RawMessage, error) {
	res, err := s.callNodeAgentWithTimeout(ctx, 3*time.Second, http.MethodGet, agentURL, path, nil)
	if err != nil {
		return nil, fmt.Errorf("请求%s失败：%w", what, err)
	}
	if res.Status < 200 || res.Status >= 300 {
		return nil, fmt.Errorf("%s返回 HTTP %d：%s", what, res.Status, nodeAgentMessage(res.Body))
	}
	var env nodeAgentEnvelope
	if err := json.Unmarshal(res.Body, &env); err != nil {
		return nil, fmt.Errorf("%s响应不是合法 JSON: %w", what, err)
	}
	if env.Code != 0 {
		return nil, fmt.Errorf("%s失败（code=%d）：%s", what, env.Code, env.Msg)
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return json.RawMessage("{}"), nil
	}
	return env.Data, nil
}

// handleAdminNodePool 合并代理节点 node-agent 的 GET /api/pool 与 GET /api/vms，
// 返回 {pool,items,total}：pool 为池汇总，items/total 为单台虚拟机明细。
// 两个请求并发发出、各自 3 秒超时；节点未配置 agentUrl 或任一上游失败统一返回 502 中文原因。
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

	type fetchResult struct {
		data json.RawMessage
		err  error
	}
	poolCh := make(chan fetchResult, 1)
	vmsCh := make(chan fetchResult, 1)
	go func() {
		data, err := s.fetchNodeAgentData(ctx, agentURL, "/api/pool", "节点虚拟机池")
		poolCh <- fetchResult{data: data, err: err}
	}()
	go func() {
		data, err := s.fetchNodeAgentData(ctx, agentURL, "/api/vms", "节点虚拟机列表")
		vmsCh <- fetchResult{data: data, err: err}
	}()
	poolRes, vmsRes := <-poolCh, <-vmsCh
	if poolRes.err != nil {
		writeErr(w, CodeBadGateway, poolRes.err.Error())
		return
	}
	if vmsRes.err != nil {
		writeErr(w, CodeBadGateway, vmsRes.err.Error())
		return
	}

	var page struct {
		Items json.RawMessage `json:"items"`
		Total int             `json:"total"`
	}
	if err := json.Unmarshal(vmsRes.data, &page); err != nil {
		writeErr(w, CodeBadGateway, "解析节点虚拟机列表失败: "+err.Error())
		return
	}
	items := page.Items
	if len(items) == 0 || string(items) == "null" {
		items = json.RawMessage("[]")
	}
	var list []json.RawMessage
	if err := json.Unmarshal(items, &list); err != nil {
		writeErr(w, CodeBadGateway, "节点虚拟机列表 items 不是数组")
		return
	}
	total := page.Total
	if total <= 0 {
		total = len(list)
	}
	writeOK(w, nodePoolView{Pool: poolRes.data, Items: items, Total: total})
}
