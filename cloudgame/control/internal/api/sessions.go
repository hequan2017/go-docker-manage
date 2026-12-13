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
	ID        int64  `json:"id"`
	SessionNo string `json:"sessionNo"`
	UserID    int64  `json:"userId"`
	Username  string `json:"username,omitempty"`
	GameID    int64  `json:"gameId"`
	GameName  string `json:"gameName"`
	NodeID    int64  `json:"nodeId"`
	NodeName  string `json:"nodeName"`
	// AgentKey 节点 node-agent 标识；仅管理端会话列表回填，便于按节点代理排查。
	AgentKey              string     `json:"agentKey,omitempty"`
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

		prepaid := game.PricePerMinuteCents * int64(s.cfg.Stream.PreAuthorizeMinutes)
		// P1-8：单用户未结算会话数量上限；P1-4：预授权按用户累计占用，
		// 避免同一笔余额同时开多个会话（冻结列暂不启用，用累计预授权做等价的额度校验）。
		var booked struct {
			Count int64
			Total int64
		}
		if err := tx.Model(&store.Session{}).
			Select("COUNT(*) AS count, COALESCE(SUM(prepaid_cents), 0) AS total").
			Where("user_id = ? AND status IN ?", user.ID,
				[]string{store.SessionCreating, store.SessionRunning, store.SessionArrears}).
			Scan(&booked).Error; err != nil {
			return err
		}
		sessionLimit := s.cfg.MaxSessionsPerUser
		if sessionLimit <= 0 {
			sessionLimit = 2
		}
		if booked.Count >= int64(sessionLimit) {
			return errConflict("每位用户同时最多 %d 个未结算会话，请先结束现有会话", sessionLimit)
		}

		// 预授权只校验余额，不冻结、不扣款；心跳才逐分钟计费。
		var wallet store.Wallet
		if err := tx.First(&wallet, "user_id = ?", user.ID).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			wallet = store.Wallet{UserID: user.ID}
		}
		if booked.Total+prepaid > wallet.BalanceCents {
			return errInsufficient("余额不足：已有 %d 个未结算会话预授权 %s，本次还需 %s，当前余额 %s",
				booked.Count, yuan(booked.Total), yuan(prepaid), yuan(wallet.BalanceCents))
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
			// 网络错误/超时/5xx 时节点可能已完成分配、但控制面没拿到 vmName；
			// 先按 sessionNo 兜底释放（best effort，3 秒超时），再走原有的失败回滚。
			// 节点侧按 sessionId 幂等，与 failCreatingSession 的释放重复也安全。
			if allocationUncertain(allocErr) {
				s.releaseSessionVMAsync(sess.NodeID, sess.SessionNo)
			}
			s.failCreatingSession(sess.ID, allocErr.Error())
			logx.Errorf("创建会话 %s 失败：%v", sess.SessionNo, allocErr)
			writeErr(w, CodeBadGateway, allocErr.Error())
			return
		}
		if alloc.Accepted {
			// 池空：记录虚拟机名与预计时间，后台轮询到 ready/allocated 后再置 running 计费。
			if markErr := s.markSessionVM(sess, alloc.VMName, alloc.EstimatedReadySeconds); markErr != nil {
				s.releaseVMAsync(sess.NodeID, alloc.VMName, sess.SessionNo)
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
			// 池命中：先记录虚拟机名（失败回滚时据此释放 VM），再在 guest 内拉起 agent，
			// 拉起成功后才置 running 开始计费。
			if markErr := s.markSessionVM(sess, alloc.VMName, 0); markErr != nil {
				s.releaseVMAsync(sess.NodeID, alloc.VMName, sess.SessionNo)
				if errors.Is(markErr, errSessionLost) {
					writeErr(w, CodeSessionState, "会话已结束，虚拟机已释放")
				} else {
					respondError(w, markErr)
				}
				return
			}
			if launchErr := s.launchAgentOnVM(context.Background(), nodeAgentURL, sess); launchErr != nil {
				// 拉起失败：会话置 failed、释放虚拟机、节点并发减一，返回 502。
				s.failCreatingSession(sess.ID, launchErr.Error())
				logx.Errorf("创建会话 %s 失败：%v", sess.SessionNo, launchErr)
				writeErr(w, CodeBadGateway, launchErr.Error())
				return
			}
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
	// forceClose 标记本次心跳是否因欠费需要立即停机（事务提交后再结算）。
	var forceClose bool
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
			first := int64(cur.BilledMinutes) + 1
			due := (target - int64(cur.BilledMinutes)) * cur.PricePerMinuteCents
			// 心跳间隔较长时一次补扣多分钟：流水写明分钟区间，避免对账时误以为只扣了 1 分钟。
			remark := fmt.Sprintf("会话 %s 第 %d 分钟扣费", cur.SessionNo, target)
			if target > first {
				remark = fmt.Sprintf("会话 %s 第 %d-%d 分钟扣费", cur.SessionNo, first, target)
			}
			paid, _, err := chargeWallet(tx, cur.UserID, due, store.TxConsume,
				remark, cur.ID, cur.SessionNo)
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

		// 条件更新只允许 running/arrears 回写：若并发 stop/kill 已把会话置终态，
		// 影响行数为 0 时按库内终态返回，避免心跳把 closed 改回 running。
		upd := tx.Model(&store.Session{}).
			Where("id = ? AND status IN ?", cur.ID, []string{store.SessionRunning, store.SessionArrears}).
			Updates(map[string]any{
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
			})
		if upd.Error != nil {
			return upd.Error
		}
		if upd.RowsAffected == 0 {
			var latest store.Session
			if err := tx.First(&latest, cur.ID).Error; err != nil {
				return err
			}
			updated = &latest
			remaining = 0
			shouldStop = true
			return nil
		}

		remaining = window - cur.UsedSeconds
		if remaining < 0 {
			remaining = 0
		}
		updated = &cur
		shouldStop = cur.Status == store.SessionArrears || remaining <= 0
		if cur.Status == store.SessionArrears {
			// P1-3：余额不足转入欠费后立即结算关闭，不允许继续占用节点并发与串流资源。
			forceClose = true
		}
		return nil
	})
	if err != nil {
		respondError(w, err)
		return
	}
	// 欠费停机必须在事务提交后调用：SQLite 单连接下嵌套事务会自锁。
	if forceClose {
		closed, _, closeErr := s.settleAndClose(id, "余额不足，已强制停机", nil)
		if closeErr != nil {
			respondError(w, closeErr)
			return
		}
		if closed != nil {
			updated = closed
		}
		remaining = 0
		shouldStop = true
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
	out, _, err := s.settleAndClose(id, "用户主动结束", nil)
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
// cutoff 非空时只结算心跳早于该时刻的会话（回收协程专用），避免误杀刚心跳的活跃会话。
// 结算前先用条件 UPDATE 抢占状态（WHERE status IN ...）：影响行数为 0 说明会话已被
// stop/kill/回收并发结算，或心跳刚刷新了时间戳，此时直接按库内当前状态返回，
// 不重复扣费、不重复释放节点并发。返回值 settled 表示本次调用真正完成了结算。
func (s *Server) settleAndClose(sessionID int64, reason string, cutoff *time.Time) (*store.Session, bool, error) {
	var out store.Session
	settled := false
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

		// 条件占用：只有仍处于可结算状态、且（回收路径）心跳确实超时的会话才继续。
		claim := tx.Model(&store.Session{}).
			Where("id = ? AND status IN ?", cur.ID, []string{store.SessionCreating, store.SessionRunning, store.SessionArrears})
		if cutoff != nil {
			claim = claim.Where("COALESCE(last_heartbeat_at, started_at) < ?", *cutoff)
		}
		claimed := claim.Update("status", store.SessionClosing)
		if claimed.Error != nil {
			return claimed.Error
		}
		if claimed.RowsAffected == 0 {
			// 心跳刚恢复或已被其他路径结算：跳过扣费、状态与并发变更，按当前状态返回。
			if err := tx.First(&out, sessionID).Error; err != nil {
				return err
			}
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

		// 状态机：上面已用条件更新置为 closing，这里只允许从 closing 落到 closed。
		updates := map[string]any{
			"status":         store.SessionClosed,
			"ended_at":       &now,
			"used_seconds":   used,
			"billed_minutes": target,
			"billed_cents":   cur.BilledCents,
			"last_error":     strings.Join(notes, "；"),
		}
		closedRes := tx.Model(&store.Session{}).
			Where("id = ? AND status = ?", cur.ID, store.SessionClosing).
			Updates(updates)
		if closedRes.Error != nil {
			return closedRes.Error
		}
		if closedRes.RowsAffected == 0 {
			return errors.New("会话结算状态已变化")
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
		settled = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	// 结算完成后异步释放节点虚拟机；失败只记日志，不影响关闭结果。
	if settled {
		s.releaseVMAsync(out.NodeID, out.VMName, out.SessionNo)
	}
	return &out, settled, nil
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
		sess, settled, err := s.settleAndClose(list[i].ID, "心跳超时自动结算", &cutoff)
		if err != nil {
			logx.Errorf("会话 %s 自动结算失败: %v", list[i].SessionNo, err)
			continue
		}
		if !settled {
			// 扫描与结算之间心跳恢复：跳过本轮，避免误杀正常会话。
			logx.Infof("会话 %s 在回收前恢复心跳，跳过自动结算", list[i].SessionNo)
			continue
		}
		logx.Infof("会话 %s 超过 %s 无心跳，已自动结算", sess.SessionNo, idleSessionTimeout)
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
