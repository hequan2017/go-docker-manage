package api

// 本文件实现节点心跳接收接口：
//
//	POST /api/admin/nodes/{nodeKey}/heartbeat
//
// node-agent 每 10 秒上报一次 {activeSessions,capacity,status}，鉴权用
// Authorization: Bearer <该节点独立令牌>（按 SHA-256 哈希定位节点），不走管理端 JWT。
// 上报的 activeSessions 只写入 reported_active_sessions 做对账展示，绝不覆盖控制面
// 权威的 active_sessions（P1-1：双写会导致容量控制超卖）。
// 契约见 cloudgame/docs/integration.md §0/§1。

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// nodeHeartbeatPayload 节点心跳请求体；三个字段都可选，未传时保持数据库里的原值。
type nodeHeartbeatPayload struct {
	ActiveSessions *int    `json:"activeSessions"`
	Capacity       *int    `json:"capacity"`
	Status         *string `json:"status"`
}

// authenticateNodeHeartbeat 校验心跳身份并返回本次心跳对应的节点：
//   - 先按 Bearer 令牌的 SHA-256 哈希定位节点；命中时路径 nodeKey 必须属于该节点
//     （数字主键 / agentKey / name 任一），否则 403，避免跨节点覆盖状态；
//   - 未命中时回退全局 NodeAgent.Token（仅开发，打 WARN），再按 nodeKey 定位；
//     目标节点已配置独立令牌时拒绝，防止共享令牌越过每节点隔离。
func (s *Server) authenticateNodeHeartbeat(r *http.Request, key string) (*store.Node, error) {
	token := bearerToken(r)
	if token == "" {
		return nil, errUnauthorized("缺少节点心跳令牌")
	}
	node, err := s.findNodeByAgentToken(token)
	if err != nil {
		return nil, err
	}
	if node != nil {
		if !nodeMatchesKey(node, key) {
			return nil, errForbidden("节点令牌与路径节点标识不匹配")
		}
		return node, nil
	}
	if !s.matchesLegacyNodeToken(token) {
		return nil, errUnauthorized("缺少或错误的节点心跳令牌")
	}
	target, err := s.findNodeByKey(key)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(target.AgentTokenHash) != "" {
		return nil, errForbidden("该节点已配置独立 agentToken，必须使用节点令牌上报心跳")
	}
	warnLegacyNodeToken("节点心跳")
	return target, nil
}

// findNodeByKey 按 nodeKey 定位节点：先按数字主键，找不到再按 agent_key，最后按 name。
func (s *Server) findNodeByKey(key string) (*store.Node, error) {
	var node store.Node
	if id, err := strconv.ParseInt(key, 10, 64); err == nil && id > 0 {
		err := s.db.First(&node, id).Error
		if err == nil {
			return &node, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	err := s.db.Where("agent_key = ?", key).First(&node).Error
	if err == nil {
		return &node, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	err = s.db.Where("name = ?", key).First(&node).Error
	if err == nil {
		return &node, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, errNotFound("节点不存在: %s", key)
	}
	return nil, err
}

// handleNodeHeartbeat 接收节点心跳，更新 reportedActiveSessions/capacity/status/lastHeartbeatAt 并返回节点视图。
// 心跳失败不影响会话；节点状态只接受 online/degraded/offline。
// 活跃会话数以控制面的 active_sessions 为准，心跳只记录节点自报值。
func (s *Server) handleNodeHeartbeat(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(r.PathValue("nodeKey"))
	if key == "" {
		writeErr(w, CodeBadRequest, "节点标识不能为空")
		return
	}
	node, err := s.authenticateNodeHeartbeat(r, key)
	if err != nil {
		respondError(w, err)
		return
	}

	var p nodeHeartbeatPayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}

	now := time.Now()
	updates := map[string]any{"last_heartbeat_at": &now}
	node.LastHeartbeatAt = &now
	if p.ActiveSessions != nil {
		if *p.ActiveSessions < 0 {
			writeErr(w, CodeBadRequest, "activeSessions 不能为负数")
			return
		}
		// 只写对账列：覆盖 active_sessions 会在“已预占但 VM 未分配”的窗口把并发改回 0，
		// 导致同一节点被重复分配、突破 capacity。
		updates["reported_active_sessions"] = *p.ActiveSessions
		node.ReportedActiveSessions = *p.ActiveSessions
	}
	if p.Capacity != nil {
		if *p.Capacity < 1 || *p.Capacity > 1000 {
			writeErr(w, CodeBadRequest, "capacity 需在 1-1000 之间")
			return
		}
		updates["capacity"] = *p.Capacity
		node.Capacity = *p.Capacity
	}
	if p.Status != nil {
		status := strings.ToLower(strings.TrimSpace(*p.Status))
		if !validNodeStatus(status) {
			writeErr(w, CodeBadRequest, "status 只能是 online、degraded 或 offline")
			return
		}
		updates["status"] = status
		node.Status = status
	}

	if err := s.db.Model(&store.Node{}).Where("id = ?", node.ID).Updates(updates).Error; err != nil {
		respondError(w, err)
		return
	}
	// 回读一次，保证响应里的 updatedAt 等字段与数据库一致。
	if err := s.db.First(&node, node.ID).Error; err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"node": nodeViewOf(*node)})
}
