package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/stream"
	"github.com/zeromicro/go-zero/core/logx"
	"gorm.io/gorm"
)

// idleSessionTimeout 心跳超时阈值：超过该时长无心跳的活跃会话由后台协程自动结算关闭。
const idleSessionTimeout = 90 * time.Second

// 请求/响应体。
type createSessionReq struct {
	GameID  int64  `json:"gameId"`
	Quality string `json:"quality"`
	// Region 可选，指定优先调度的区域；为空时沿用该用户上次会话所在区域。
	Region string `json:"region"`
}

// streamInfo 播放端接入信息；wsUrl 只是 signaling 地址，鉴权令牌单独放在 token 字段。
type streamInfo struct {
	WsURL      string             `json:"wsUrl"`
	Token      string             `json:"token"`
	IceServers []config.IceServer `json:"iceServers"`
}

// createSessionResp 创建会话响应。
type createSessionResp struct {
	Session          *sessionView `json:"session"`
	Stream           streamInfo   `json:"stream"`
	RemainingSeconds int64        `json:"remainingSeconds"`
}

// heartbeatReq 客户端每 10 秒上报一次的质量指标，全部可选。
type heartbeatReq struct {
	RTTMs       float64 `json:"rttMs"`
	FPS         float64 `json:"fps"`
	BitrateKbps float64 `json:"bitrateKbps"`
	PacketLoss  float64 `json:"packetLoss"`
}

// heartbeatResp 心跳响应；shouldStop=true 时客户端应立刻调用 stop。
type heartbeatResp struct {
	Session          *sessionView `json:"session"`
	RemainingSeconds int64        `json:"remainingSeconds"`
	ShouldStop       bool         `json:"shouldStop"`
}

// sessionView 会话对外视图。
type sessionView struct {
	ID                    int64      `json:"id"`
	SessionNo             string     `json:"sessionNo"`
	UserID                int64      `json:"userId"`
	Username              string     `json:"username,omitempty"`
	GameID                int64      `json:"gameId"`
	GameName              string     `json:"gameName"`
	NodeID                int64      `json:"nodeId"`
	NodeName              string     `json:"nodeName"`
	VMName                string     `json:"vmName,omitempty"`
	EstimatedReadySeconds int        `json:"estimatedReadySeconds,omitempty"`
	Status                string     `json:"status"`
	Quality               string     `json:"quality"`
	PricePerMinuteCents   int64      `json:"pricePerMinuteCents"`
	PrepaidCents          int64      `json:"prepaidCents"`
	BilledCents           int64      `json:"billedCents"`
	UsedSeconds           int64      `json:"usedSeconds"`
	RemainingSeconds      int64      `json:"remainingSeconds"`
	StartedAt             time.Time  `json:"startedAt"`
	EndedAt               *time.Time `json:"endedAt"`
	LastHeartbeatAt       *time.Time `json:"lastHeartbeatAt"`
	LastRTTMs             float64    `json:"lastRttMs"`
	LastFPS               float64    `json:"lastFps"`
	LastBitrateKbps       float64    `json:"lastBitrateKbps"`
	LastPacketLoss        float64    `json:"lastPacketLoss"`
	LastError             string     `json:"lastError"`
}

// sessionRemaining 预授权窗口剩余秒数；终态会话固定为 0。
func sessionRemaining(st *store.Session) int64 {
	if st.Terminal() {
		return 0
	}
	remain := int64(st.AuthorizedMinutes)*60 - st.UsedSeconds
	if remain < 0 {
		return 0
	}
	return remain
}

// sessionViewOf 把会话模型转换为对外视图。
func sessionViewOf(st *store.Session) sessionView {
	return sessionView{
		ID:                    st.ID,
		SessionNo:             st.SessionNo,
		UserID:                st.UserID,
		GameID:                st.GameID,
		GameName:              st.GameName,
		NodeID:                st.NodeID,
		NodeName:              st.NodeName,
		VMName:                st.VMName,
		EstimatedReadySeconds: sessionEstimatedReadySeconds(st),
		Status:                st.Status,
		Quality:               st.Quality,
		PricePerMinuteCents:   st.PricePerMinuteCents,
		PrepaidCents:          st.PrepaidCents,
		BilledCents:           st.BilledCents,
		UsedSeconds:           st.UsedSeconds,
		RemainingSeconds:      sessionRemaining(st),
		StartedAt:             st.StartedAt,
		EndedAt:               st.EndedAt,
		LastHeartbeatAt:       st.LastHeartbeatAt,
		LastRTTMs:             st.LastRTTMs,
		LastFPS:               st.LastFPS,
		LastBitrateKbps:       st.LastBitrateKbps,
		LastPacketLoss:        st.LastPacketLoss,
		LastError:             st.LastError,
	}
}

// validSessionStatus 校验状态过滤参数。
func validSessionStatus(status string) bool {
	switch status {
	case store.SessionCreating, store.SessionRunning, store.SessionClosing, store.SessionClosed, store.SessionFailed, store.SessionArrears:
		return true
	default:
		return false
	}
}

// canAccessSession 会话归属校验：本人或管理员。
func canAccessSession(user *store.User, st *store.Session) bool {
	return user.Role == store.RoleAdmin || st.UserID == user.ID
}

// loadSession 按主键读取会话，不存在时返回 404 业务错误。
func (s *Server) loadSession(id int64) (*store.Session, error) {
	var st store.Session
	if err := s.db.First(&st, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errNotFound("会话不存在")
		}
		return nil, err
	}
	return &st, nil
}

// handleCreateSession 创建会话：校验余额做 30 分钟预授权、挑节点、签令牌、占用节点并发。
func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var req createSessionReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}
	if req.GameID <= 0 {
		writeErr(w, CodeBadRequest, "gameId 不能为空")
		return
	}
	tier, ok := stream.ResolveTier(req.Quality)
	if !ok {
		writeErr(w, CodeBadRequest, fmt.Sprintf("不支持的画质档位 %q，可选 720p60/1080p60/2k60/2k144/4k60/4k144", req.Quality))
		return
	}

	user := currentUser(r)
	now := time.Now()
	var sess *store.Session
	var playerToken string
	// 是否走节点虚拟机池：需同时开启配置且节点配置了 agentUrl。
	// 关闭时保持旧行为（插入即 running、立即计费），保证无节点环境的 e2e 通过。
	var useNodeAgent bool
	var nodeAgentURL string
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var game store.Game
		if err := tx.First(&game, req.GameID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("游戏不存在")
			}
			return err
		}
		if game.Status != store.GameOn {
			return errNotFound("游戏已下架")
		}

		// 预授权只校验余额，不冻结、不扣款；心跳才逐分钟计费。
		var wallet store.Wallet
		if err := tx.First(&wallet, "user_id = ?", user.ID).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			wallet = store.Wallet{UserID: user.ID}
		}
		prepaid := game.PricePerMinuteCents * int64(s.cfg.Stream.PreAuthorizeMinutes)
		if wallet.BalanceCents < prepaid {
			return errInsufficient("余额不足：%d 分钟预授权需要 %s，当前余额 %s", s.cfg.Stream.PreAuthorizeMinutes, yuan(prepaid), yuan(wallet.BalanceCents))
		}

		node, err := s.reserveNode(tx, req.Region, user.ID)
		if err != nil {
			return err
		}
		nodeAgentURL = strings.TrimSpace(node.AgentURL)
		useNodeAgent = s.cfg.NodeAgent.Enabled && nodeAgentURL != ""
		no, err := s.nextSessionNo(tx, now)
		if err != nil {
			return err
		}

		ttl := time.Duration(s.cfg.Stream.TokenTTLSeconds) * time.Second
		agentToken, _, err := stream.SignWithTTL(s.cfg.Stream.Secret, no, stream.RoleAgent, now, ttl)
		if err != nil {
			return fmt.Errorf("签发 agent 令牌失败: %w", err)
		}
		playerToken, _, err = stream.SignWithTTL(s.cfg.Stream.Secret, no, stream.RolePlayer, now, ttl)
		if err != nil {
			return fmt.Errorf("签发 player 令牌失败: %w", err)
		}

		sess = &store.Session{
			SessionNo:           no,
			UserID:              user.ID,
			GameID:              game.ID,
			GameName:            game.Name,
			NodeID:              node.ID,
			NodeName:            node.Name,
			Status:              sessionStatusForCreate(useNodeAgent),
			Quality:             tier.Name,
			PricePerMinuteCents: game.PricePerMinuteCents,
			PrepaidCents:        prepaid,
			AuthorizedMinutes:   s.cfg.Stream.PreAuthorizeMinutes,
			StartedAt:           now,
			LastHeartbeatAt:     &now,
			AgentToken:          agentToken,
		}
		if err := tx.Create(sess).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		respondError(w, err)
		return
	}

	// 接入虚拟机池：插入会话后再申请 VM，避免占用节点失败却留下 running 会话。
	if useNodeAgent {
		allocCtx, cancel := context.WithTimeout(context.Background(), s.nodeAgentTimeout())
		alloc, allocErr := s.allocateSessionVM(allocCtx, nodeAgentURL, sess)
		cancel()
		if allocErr != nil {
			s.failCreatingSession(sess.ID, "节点分配虚拟机失败："+allocErr.Error())
			logx.Errorf("创建会话 %s 失败：%v", sess.SessionNo, allocErr)
			writeErr(w, CodeBadGateway, "节点分配虚拟机失败："+allocErr.Error())
			return
		}
		if alloc.Accepted {
			// 池空：记录虚拟机名与预计时间，后台轮询到 ready/allocated 后再置 running 计费。
			if markErr := s.markSessionAllocating(sess, alloc.VMName, alloc.EstimatedReadySeconds); markErr != nil {
				s.releaseVMAsync(sess.NodeID, alloc.VMName)
				if errors.Is(markErr, errSessionLost) {
					writeErr(w, CodeSessionState, "会话已结束，虚拟机已释放")
				} else {
					respondError(w, markErr)
				}
				return
			}
			s.startVMPoll(sess.ID, nodeAgentURL, alloc.VMName)
			logx.Infof("创建会话 %s：节点 %s 池空排队，虚拟机=%s 预计 %d 秒就绪",
				sess.SessionNo, sess.NodeName, alloc.VMName, alloc.EstimatedReadySeconds)
		} else {
			// 池命中：立即 running 并开始计费。
			if markErr := s.markSessionRunning(sess, alloc.VMName); markErr != nil {
				if errors.Is(markErr, errSessionLost) {
					writeErr(w, CodeSessionState, "会话已结束，虚拟机已释放")
				} else {
					respondError(w, markErr)
				}
				return
			}
			logx.Infof("创建会话 %s：节点 %s 分配虚拟机 %s，开始计费", sess.SessionNo, sess.NodeName, alloc.VMName)
		}
	}

	logx.Infof("创建会话 %s：用户=%s 游戏=%s 节点=%s 档位=%s", sess.SessionNo, user.Username, sess.GameName, sess.NodeName, sess.Quality)
	view := sessionViewOf(sess)
	writeOK(w, createSessionResp{
		Session: &view,
		Stream: streamInfo{
			WsURL:      s.cfg.Signaling.BaseURL,
			Token:      playerToken,
			IceServers: s.cfg.IceServers,
		},
		RemainingSeconds: int64(s.cfg.Stream.PreAuthorizeMinutes) * 60,
	})
}

// handleListSessions 返回我的会话，支持 status 过滤与 limit 限制。
func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && !validSessionStatus(status) {
		writeErr(w, CodeBadRequest, "非法的会话状态: "+status)
		return
	}
	limit := queryInt(r, "limit", 20, 100)
	q := s.db.Model(&store.Session{}).Where("user_id = ?", user.ID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var list []store.Session
	if err := q.Order("id DESC").Limit(limit).Find(&list).Error; err != nil {
		respondError(w, err)
		return
	}
	views := make([]sessionView, 0, len(list))
	for i := range list {
		views = append(views, sessionViewOf(&list[i]))
	}
	writeOK(w, views)
}

// handleGetSession 会话详情（本人或管理员可看）。
func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	st, err := s.loadSession(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if !canAccessSession(currentUser(r), st) {
		writeErr(w, CodeForbidden, "无权访问他人的会话")
		return
	}
	writeOK(w, sessionViewOf(st))
}

// handleHeartbeat 心跳：刷新时间、滚动预授权、按已过整分钟数逐分钟扣费。
func (s *Server) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	st, err := s.loadSession(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if !canAccessSession(currentUser(r), st) {
		writeErr(w, CodeForbidden, "无权操作他人的会话")
		return
	}

	var req heartbeatReq
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, CodeBadRequest, "请求体不是合法 JSON: "+err.Error())
			return
		}
	}

	var updated *store.Session
	var remaining int64
	var shouldStop bool
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var cur store.Session
		if err := tx.First(&cur, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("会话不存在")
			}
			return err
		}
		now := time.Now()
		// creating：虚拟机还在分配/排队，只刷新心跳与质量指标，不扣费。
		if cur.Status == store.SessionCreating {
			cur.LastHeartbeatAt = &now
			cur.LastRTTMs = nonNegative(req.RTTMs)
			cur.LastFPS = nonNegative(req.FPS)
			cur.LastBitrateKbps = nonNegative(req.BitrateKbps)
			cur.LastPacketLoss = clampPercent(req.PacketLoss)
			if err := tx.Model(&store.Session{}).
				Where("id = ? AND status = ?", cur.ID, store.SessionCreating).
				Updates(map[string]any{
					"last_heartbeat_at": &now,
					"last_rtt_ms":       cur.LastRTTMs,
					"last_fps":          cur.LastFPS,
					"last_bitrate_kbps": cur.LastBitrateKbps,
					"last_packet_loss":  cur.LastPacketLoss,
				}).Error; err != nil {
				return err
			}
			remaining = int64(cur.AuthorizedMinutes) * 60
			updated = &cur
			shouldStop = false
			return nil
		}
		if !cur.Active() {
			return errSessionState("会话状态为 %s，无法心跳", cur.Status)
		}

		now = time.Now()
		used := int64(now.Sub(cur.StartedAt).Seconds())
		if used < 0 {
			used = 0
		}
		cur.UsedSeconds = used

		// 滚动预授权：窗口用尽且余额足够再买一个窗口，否则交给 shouldStop 让客户端停止。
		window := int64(cur.AuthorizedMinutes) * 60
		if used >= window {
			fee := cur.PricePerMinuteCents * int64(s.cfg.Stream.PreAuthorizeMinutes)
			var wallet store.Wallet
			balance := int64(0)
			if err := tx.First(&wallet, "user_id = ?", cur.UserID).Error; err == nil {
				balance = wallet.BalanceCents
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if balance >= fee {
				cur.AuthorizedMinutes += s.cfg.Stream.PreAuthorizeMinutes
				cur.PrepaidCents += fee
				window = int64(cur.AuthorizedMinutes) * 60
			}
		}

		// 计费粒度是“已过整分钟数”，delta 为本轮新增分钟的费用。
		target := (used + 59) / 60
		if target > int64(cur.BilledMinutes) {
			due := (target - int64(cur.BilledMinutes)) * cur.PricePerMinuteCents
			paid, _, err := chargeWallet(tx, cur.UserID, due, store.TxConsume,
				fmt.Sprintf("会话 %s 第 %d 分钟扣费", cur.SessionNo, target), cur.ID, cur.SessionNo)
			if err != nil {
				return err
			}
			cur.BilledCents += paid
			cur.BilledMinutes = int(target)
			if paid < due {
				cur.Status = store.SessionArrears
				cur.LastError = "余额不足，已转入欠费"
			}
		}

		cur.LastHeartbeatAt = &now
		cur.LastRTTMs = nonNegative(req.RTTMs)
		cur.LastFPS = nonNegative(req.FPS)
		cur.LastBitrateKbps = nonNegative(req.BitrateKbps)
		cur.LastPacketLoss = clampPercent(req.PacketLoss)

		if err := tx.Model(&store.Session{}).Where("id = ?", cur.ID).Updates(map[string]any{
			"used_seconds":       cur.UsedSeconds,
			"authorized_minutes": cur.AuthorizedMinutes,
			"prepaid_cents":      cur.PrepaidCents,
			"billed_minutes":     cur.BilledMinutes,
			"billed_cents":       cur.BilledCents,
			"status":             cur.Status,
			"last_heartbeat_at":  &now,
			"last_rtt_ms":        cur.LastRTTMs,
			"last_fps":           cur.LastFPS,
			"last_bitrate_kbps":  cur.LastBitrateKbps,
			"last_packet_loss":   cur.LastPacketLoss,
			"last_error":         cur.LastError,
		}).Error; err != nil {
			return err
		}

		remaining = window - cur.UsedSeconds
		if remaining < 0 {
			remaining = 0
		}
		updated = &cur
		shouldStop = cur.Status == store.SessionArrears || remaining <= 0
		return nil
	})
	if err != nil {
		respondError(w, err)
		return
	}
	view := sessionViewOf(updated)
	writeOK(w, heartbeatResp{Session: &view, RemainingSeconds: remaining, ShouldStop: shouldStop})
}

// handleStopSession 客户端主动结束会话。
func (s *Server) handleStopSession(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	st, err := s.loadSession(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if !canAccessSession(currentUser(r), st) {
		writeErr(w, CodeForbidden, "无权操作他人的会话")
		return
	}
	out, err := s.settleAndClose(id, "用户主动结束")
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"session": sessionViewOf(out)})
}

// handleSessionTicket 重连时重新签发播放令牌。
func (s *Server) handleSessionTicket(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	st, err := s.loadSession(id)
	if err != nil {
		respondError(w, err)
		return
	}
	if !canAccessSession(currentUser(r), st) {
		writeErr(w, CodeForbidden, "无权操作他人的会话")
		return
	}
	if !st.Active() {
		writeErr(w, CodeSessionState, fmt.Sprintf("会话状态为 %s，无法重新签发令牌", st.Status))
		return
	}
	now := time.Now()
	token, exp, err := stream.SignWithTTL(s.cfg.Stream.Secret, st.SessionNo, stream.RolePlayer, now,
		time.Duration(s.cfg.Stream.TokenTTLSeconds)*time.Second)
	if err != nil {
		respondError(w, fmt.Errorf("签发播放令牌失败: %w", err))
		return
	}
	writeOK(w, map[string]any{
		"wsUrl":      s.cfg.Signaling.BaseURL,
		"token":      token,
		"iceServers": s.cfg.IceServers,
		"expiresAt":  exp,
	})
}

// reserveNode 选择并占用一个节点；占用用条件 UPDATE，失败时重试，最终返回 409。
func (s *Server) reserveNode(tx *gorm.DB, preferred string, userID int64) (*store.Node, error) {
	for attempt := 0; attempt < 3; attempt++ {
		node, err := s.pickNode(tx, preferred, userID)
		if err != nil {
			return nil, err
		}
		res := tx.Model(&store.Node{}).
			Where("id = ? AND status = ? AND active_sessions < capacity", node.ID, store.NodeOnline).
			UpdateColumn("active_sessions", gorm.Expr("active_sessions + 1"))
		if res.Error != nil {
			return nil, res.Error
		}
		if res.RowsAffected == 1 {
			node.ActiveSessions++
			return node, nil
		}
	}
	return nil, errNoNode("没有可用节点：所有在线节点并发已满，请稍后重试")
}

// pickNode 在在线且未满容量的节点中挑选：优先同 region，其次负载比更低。
func (s *Server) pickNode(tx *gorm.DB, preferred string, userID int64) (*store.Node, error) {
	region := strings.TrimSpace(preferred)
	if region == "" {
		region = s.lastSessionRegion(tx, userID)
	}
	var nodes []store.Node
	if err := tx.Where("status = ? AND active_sessions < capacity", store.NodeOnline).Find(&nodes).Error; err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, errNoNode("没有可用节点：无在线且未满容量的节点，请稍后重试")
	}
	sort.SliceStable(nodes, func(i, j int) bool {
		return betterNode(&nodes[i], &nodes[j], region)
	})
	return &nodes[0], nil
}

// betterNode 节点排序规则：同 region 优先 → 负载比低优先 → 并发少优先 → ID 小优先。
func betterNode(a, b *store.Node, region string) bool {
	if region != "" {
		aMatch, bMatch := a.Region == region, b.Region == region
		if aMatch != bMatch {
			return aMatch
		}
	}
	if a.Capacity > 0 && b.Capacity > 0 {
		// 交叉相乘比较 active/capacity，避免浮点误差。
		left := int64(a.ActiveSessions) * int64(b.Capacity)
		right := int64(b.ActiveSessions) * int64(a.Capacity)
		if left != right {
			return left < right
		}
	}
	if a.ActiveSessions != b.ActiveSessions {
		return a.ActiveSessions < b.ActiveSessions
	}
	return a.ID < b.ID
}

// lastSessionRegion 取用户上次会话所在节点的 region，作为“优先同区域”的默认值。
func (s *Server) lastSessionRegion(tx *gorm.DB, userID int64) string {
	var last store.Session
	if err := tx.Where("user_id = ?", userID).Order("id DESC").Limit(1).Find(&last).Error; err != nil || last.ID == 0 {
		return ""
	}
	var node store.Node
	if err := tx.First(&node, last.NodeID).Error; err != nil {
		return ""
	}
	return node.Region
}

// nextSessionNo 生成 CG+日期+4 位序号 的会话号；写入串行化，不存在并发重号。
func (s *Server) nextSessionNo(tx *gorm.DB, now time.Time) (string, error) {
	prefix := "CG" + now.Format("20060102")
	var count int64
	if err := tx.Model(&store.Session{}).Where("session_no LIKE ?", prefix+"%").Count(&count).Error; err != nil {
		return "", err
	}
	for i := int64(1); i <= 200; i++ {
		no := fmt.Sprintf("%s%04d", prefix, count+i)
		var exists int64
		if err := tx.Model(&store.Session{}).Where("session_no = ?", no).Count(&exists).Error; err != nil {
			return "", err
		}
		if exists == 0 {
			return no, nil
		}
	}
	return "", errors.New("生成会话编号失败：当日编号已用尽")
}

// settleAndClose 统一结算并关闭会话：ceil(已用秒/60) 分钟计费、补扣差额、释放节点并发。
// 已终态会话直接返回，保证 stop / kill / 超时回收重复调用是幂等的。
func (s *Server) settleAndClose(sessionID int64, reason string) (*store.Session, error) {
	var out store.Session
	closedNow := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var cur store.Session
		if err := tx.First(&cur, sessionID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("会话不存在")
			}
			return err
		}
		if cur.Terminal() {
			out = cur
			return nil
		}

		now := time.Now()
		// creating 会话尚未开始计费（虚拟机还在排队），停止时不计时也不扣费。
		used, target := int64(0), int64(0)
		if cur.Status != store.SessionCreating && !cur.StartedAt.IsZero() {
			used = int64(now.Sub(cur.StartedAt).Seconds())
			if used < 0 {
				used = 0
			}
			target = (used + 59) / 60
		}
		totalDue := target * cur.PricePerMinuteCents
		delta := totalDue - cur.BilledCents

		notes := make([]string, 0, 2)
		if reason != "" {
			notes = append(notes, reason)
		}
		if delta > 0 {
			paid, _, err := chargeWallet(tx, cur.UserID, delta, store.TxConsume,
				fmt.Sprintf("会话 %s 停止结算（%d 分钟）", cur.SessionNo, target), cur.ID, cur.SessionNo)
			if err != nil {
				return err
			}
			cur.BilledCents += paid
			if paid < delta {
				notes = append(notes, "结算时余额不足，存在欠费")
			}
		}

		// 状态机先置 closing 再置 closed，保证异常中断时回收协程还能识别残留会话。
		if err := tx.Model(&store.Session{}).Where("id = ?", cur.ID).
			Update("status", store.SessionClosing).Error; err != nil {
			return err
		}
		updates := map[string]any{
			"status":         store.SessionClosed,
			"ended_at":       &now,
			"used_seconds":   used,
			"billed_minutes": target,
			"billed_cents":   cur.BilledCents,
			"last_error":     strings.Join(notes, "；"),
		}
		if err := tx.Model(&store.Session{}).Where("id = ?", cur.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&store.Node{}).
			Where("id = ? AND active_sessions > 0", cur.NodeID).
			UpdateColumn("active_sessions", gorm.Expr("active_sessions - 1")).Error; err != nil {
			return err
		}

		cur.Status = store.SessionClosed
		cur.EndedAt = &now
		cur.UsedSeconds = used
		cur.BilledMinutes = int(target)
		cur.LastError = strings.Join(notes, "；")
		out = cur
		closedNow = true
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 结算完成后异步释放节点虚拟机；失败只记日志，不影响关闭结果。
	if closedNow {
		s.releaseVMAsync(out.NodeID, out.VMName)
	}
	return &out, nil
}

// reapIdleSessions 由后台协程调用：结算并关闭超过 90 秒无心跳的活跃会话。
func (s *Server) reapIdleSessions() {
	cutoff := time.Now().Add(-idleSessionTimeout)
	var list []store.Session
	if err := s.db.Where("status IN ?", []string{store.SessionRunning, store.SessionArrears}).
		Where("COALESCE(last_heartbeat_at, started_at) < ?", cutoff).
		Order("id ASC").Limit(100).Find(&list).Error; err != nil {
		logx.Errorf("扫描超时会话失败: %v", err)
		return
	}
	for i := range list {
		if _, err := s.settleAndClose(list[i].ID, "心跳超时自动结算"); err != nil {
			logx.Errorf("会话 %s 自动结算失败: %v", list[i].SessionNo, err)
			continue
		}
		logx.Infof("会话 %s 超过 %s 无心跳，已自动结算", list[i].SessionNo, idleSessionTimeout)
	}
}

// nonNegative 把客户端上报的负值归零，避免脏数据入库。
func nonNegative(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

// clampPercent 把丢包率限制在 0-100。
func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
