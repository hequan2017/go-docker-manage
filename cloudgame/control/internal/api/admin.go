package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/stream"
	"gorm.io/gorm"
)

// adminStats 管理后台概览。
type adminStats struct {
	OnlineSessions     int64   `json:"onlineSessions"`
	TodaySessions      int64   `json:"todaySessions"`
	TodayRevenueCents  int64   `json:"todayRevenueCents"`
	UserCount          int64   `json:"userCount"`
	NodeCount          int64   `json:"nodeCount"`
	OnlineNodes        int64   `json:"onlineNodes"`
	GameCount          int64   `json:"gameCount"`
	AvgDurationSeconds float64 `json:"avgDurationSeconds"`
}

// handleAdminStats 统计在线会话、今日会话/收入、用户数、节点在线数与平均时长。
func (s *Server) handleAdminStats(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

	var stats adminStats
	count := func(q *gorm.DB) (int64, error) {
		var n int64
		err := q.Count(&n).Error
		return n, err
	}
	var err error
	if stats.OnlineSessions, err = count(s.db.Model(&store.Session{}).
		Where("status IN ?", []string{store.SessionRunning, store.SessionArrears, store.SessionClosing})); err != nil {
		respondError(w, err)
		return
	}
	if stats.TodaySessions, err = count(s.db.Model(&store.Session{}).Where("created_at >= ?", today)); err != nil {
		respondError(w, err)
		return
	}
	if stats.UserCount, err = count(s.db.Model(&store.User{})); err != nil {
		respondError(w, err)
		return
	}
	if stats.NodeCount, err = count(s.db.Model(&store.Node{})); err != nil {
		respondError(w, err)
		return
	}
	if stats.OnlineNodes, err = count(s.db.Model(&store.Node{}).Where("status = ?", store.NodeOnline)); err != nil {
		respondError(w, err)
		return
	}
	if stats.GameCount, err = count(s.db.Model(&store.Game{})); err != nil {
		respondError(w, err)
		return
	}

	// 今日收入 = 今日会话扣费流水（amount_cents 为负数，取相反数）。
	if err := s.db.Raw("SELECT COALESCE(-SUM(amount_cents), 0) FROM wallet_transactions WHERE type = ? AND amount_cents < 0 AND created_at >= ?",
		store.TxConsume, today).Row().Scan(&stats.TodayRevenueCents); err != nil {
		respondError(w, err)
		return
	}
	// 平均时长 = 今日结束会话的 used_seconds 平均值。
	if err := s.db.Raw("SELECT COALESCE(AVG(used_seconds), 0) FROM sessions WHERE ended_at IS NOT NULL AND ended_at >= ?",
		today).Row().Scan(&stats.AvgDurationSeconds); err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, stats)
}

// stringList 兼容前端把 tags 传成数组或逗号分隔字符串两种写法。
type stringList []string

// UnmarshalJSON 支持 ["moba","竞技"]、"moba,竞技" 与 null。
func (l *stringList) UnmarshalJSON(data []byte) error {
	raw := strings.TrimSpace(string(data))
	if raw == "" || raw == "null" {
		*l = nil
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		var arr []string
		if err := json.Unmarshal(data, &arr); err != nil {
			return err
		}
		*l = arr
		return nil
	}
	if strings.HasPrefix(raw, "\"") {
		var one string
		if err := json.Unmarshal(data, &one); err != nil {
			return err
		}
		*l = store.ParseTags(one)
		return nil
	}
	return fmt.Errorf("tags 必须是字符串数组或逗号分隔字符串")
}

// gamePayload 管理端游戏创建/更新请求，指针字段用于区分“未传”与“传空”。
type gamePayload struct {
	Name                *string     `json:"name"`
	Category            *string     `json:"category"`
	Cover               *string     `json:"cover"`
	Description         *string     `json:"description"`
	Publisher           *string     `json:"publisher"`
	Platform            *string     `json:"platform"`
	PricePerMinuteCents *int64      `json:"pricePerMinuteCents"`
	Status              *string     `json:"status"`
	Sort                *int        `json:"sort"`
	Tags                *stringList `json:"tags"`
}

// normalizeGameStatus 把游戏状态归一化为 online/offline，同时兼容 on/off、active/inactive 旧写法。
func normalizeGameStatus(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case store.GameOn, "on", "active", "on_sale":
		return store.GameOn, true
	case store.GameOff, "off", "inactive":
		return store.GameOff, true
	default:
		return "", false
	}
}

// priceLimitCents 单价上限（分/分钟），防止后台误填天价。
const priceLimitCents int64 = 10000

// handleAdminListGames 管理端游戏列表，包含下架游戏；支持可选 page/pageSize。
func (s *Server) handleAdminListGames(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	q := s.db.Model(&store.Game{})
	if raw := strings.TrimSpace(r.URL.Query().Get("status")); raw != "" {
		status, ok := normalizeGameStatus(raw)
		if !ok {
			writeErr(w, CodeBadRequest, "非法的游戏状态: "+raw)
			return
		}
		q = q.Where("status = ?", status)
	}
	if category := strings.TrimSpace(r.URL.Query().Get("category")); category != "" {
		q = q.Where("category = ?", category)
	}
	if keyword := strings.TrimSpace(r.URL.Query().Get("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("name LIKE ? OR publisher LIKE ? OR tags LIKE ? OR description LIKE ? OR platform LIKE ?",
			like, like, like, like, like)
	}
	list, total, err := pageQuery[store.Game](q, "sort DESC, id ASC", pg, 0)
	if err != nil {
		respondError(w, err)
		return
	}
	views := gameViews(list)
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// handleAdminCreateGame 新建游戏。
func (s *Server) handleAdminCreateGame(w http.ResponseWriter, r *http.Request) {
	var p gamePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	name := ""
	if p.Name != nil {
		name = strings.TrimSpace(*p.Name)
	}
	if name == "" {
		writeErr(w, CodeBadRequest, "游戏名称不能为空")
		return
	}
	var category string
	if p.Category != nil {
		category = strings.TrimSpace(*p.Category)
	}
	if category == "" {
		writeErr(w, CodeBadRequest, "游戏分类不能为空")
		return
	}
	price := int64(0)
	if p.PricePerMinuteCents != nil {
		price = *p.PricePerMinuteCents
	}
	if price <= 0 || price > priceLimitCents {
		writeErr(w, CodeBadRequest, fmt.Sprintf("单价需在 1-%d 分/分钟之间", priceLimitCents))
		return
	}
	statusRaw := store.GameOn
	if p.Status != nil {
		statusRaw = *p.Status
	}
	status, validStatus := normalizeGameStatus(statusRaw)
	if !validStatus {
		writeErr(w, CodeBadRequest, "status 只能是 online 或 offline（兼容 on/off）")
		return
	}
	var existing int64
	if err := s.db.Model(&store.Game{}).Where("name = ?", name).Count(&existing).Error; err != nil {
		respondError(w, err)
		return
	}
	if existing > 0 {
		writeErr(w, CodeConflict, "同名游戏已存在")
		return
	}

	game := store.Game{
		Name:                name,
		Category:            category,
		PricePerMinuteCents: price,
		Status:              status,
	}
	if p.Cover != nil {
		game.Cover = strings.TrimSpace(*p.Cover)
	}
	if p.Description != nil {
		game.Description = strings.TrimSpace(*p.Description)
	}
	if p.Publisher != nil {
		game.Publisher = strings.TrimSpace(*p.Publisher)
	}
	game.Platform = "Windows"
	if p.Platform != nil && strings.TrimSpace(*p.Platform) != "" {
		game.Platform = strings.TrimSpace(*p.Platform)
	}
	if p.Sort != nil {
		game.Sort = *p.Sort
	}
	if p.Tags != nil {
		game.Tags = store.JoinTags(*p.Tags)
	}
	if err := s.db.Create(&game).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名游戏已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, gameViewOf(&game))
}

// handleAdminUpdateGame 更新游戏，未传字段保持不变。
func (s *Server) handleAdminUpdateGame(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var game store.Game
	if err := s.db.First(&game, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeNotFound, "游戏不存在")
			return
		}
		respondError(w, err)
		return
	}
	var p gamePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" {
			writeErr(w, CodeBadRequest, "游戏名称不能为空")
			return
		}
		if name != game.Name {
			var dup int64
			if err := s.db.Model(&store.Game{}).Where("name = ? AND id <> ?", name, game.ID).Count(&dup).Error; err != nil {
				respondError(w, err)
				return
			}
			if dup > 0 {
				writeErr(w, CodeConflict, "同名游戏已存在")
				return
			}
		}
		game.Name = name
	}
	if p.Category != nil {
		category := strings.TrimSpace(*p.Category)
		if category == "" {
			writeErr(w, CodeBadRequest, "游戏分类不能为空")
			return
		}
		game.Category = category
	}
	if p.Cover != nil {
		game.Cover = strings.TrimSpace(*p.Cover)
	}
	if p.Description != nil {
		game.Description = strings.TrimSpace(*p.Description)
	}
	if p.Publisher != nil {
		game.Publisher = strings.TrimSpace(*p.Publisher)
	}
	if p.Platform != nil {
		game.Platform = strings.TrimSpace(*p.Platform)
	}
	if p.PricePerMinuteCents != nil {
		price := *p.PricePerMinuteCents
		if price <= 0 || price > priceLimitCents {
			writeErr(w, CodeBadRequest, fmt.Sprintf("单价需在 1-%d 分/分钟之间", priceLimitCents))
			return
		}
		game.PricePerMinuteCents = price
	}
	if p.Status != nil {
		status, ok := normalizeGameStatus(*p.Status)
		if !ok {
			writeErr(w, CodeBadRequest, "status 只能是 online 或 offline（兼容 on/off）")
			return
		}
		game.Status = status
	}
	if p.Sort != nil {
		game.Sort = *p.Sort
	}
	if p.Tags != nil {
		game.Tags = store.JoinTags(*p.Tags)
	}
	if err := s.db.Save(&game).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名游戏已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, gameViewOf(&game))
}

// handleAdminDeleteGame 删除游戏；仍有进行中会话时拒绝，避免客户端播放页悬空。
func (s *Server) handleAdminDeleteGame(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	// 会话检查与删除放在同一事务：SQLite 单写连接下，创建会话的事务要么先提交
	//（这里能看到进行中会话并拒绝），要么后开始（读不到游戏返回 404），
	// 避免“检查时没有会话、删完后恰好有人在玩”的窗口。
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var active int64
		if err := tx.Model(&store.Session{}).
			Where("game_id = ? AND status IN ?", id, []string{store.SessionCreating, store.SessionRunning, store.SessionArrears, store.SessionClosing}).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return errConflict("该游戏仍有进行中的会话，请先结束后再删除")
		}
		res := tx.Delete(&store.Game{}, id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errNotFound("游戏不存在")
		}
		return nil
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"id": id, "deleted": true})
}

// nodePayload 管理端节点创建/更新请求。
type nodePayload struct {
	Name     *string `json:"name"`
	AgentKey *string `json:"agentKey"`
	// AgentToken 只写不读：设置/重置节点独立令牌；留空（或传空字符串）表示不修改。
	AgentToken *string `json:"agentToken"`
	// ClearAgentToken 显式清除节点令牌；与 AgentToken 同时传非空值会返回 400。
	ClearAgentToken bool    `json:"clearAgentToken"`
	Region          *string `json:"region"`
	Host            *string `json:"host"`
	AgentPort       *int    `json:"agentPort"`
	AgentURL        *string `json:"agentUrl"`
	Status          *string `json:"status"`
	Capacity        *int    `json:"capacity"`
	GPUModel        *string `json:"gpuModel"`
	GPUCount        *int    `json:"gpuCount"`
}

// normalizeAgentKey 规范化 node-agent 节点标识：允许为空；非空时最长 64 字符，
// 字符集与 node-agent 的 NodeID 校验一致（字母/数字/点/下划线/连字符）。
func normalizeAgentKey(raw string) (string, error) {
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", nil
	}
	if len(key) > 64 {
		return "", errors.New("agentKey 长度不能超过 64 个字符")
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return "", fmt.Errorf("agentKey 只能包含字母、数字、点、下划线和连字符，当前为 %q", key)
		}
	}
	return key, nil
}

// agentKeyTaken 判断 agentKey 是否已被其他节点占用；空值不参与判重（多个节点可都不配置）。
func (s *Server) agentKeyTaken(key string, excludeID int64) (bool, error) {
	if key == "" {
		return false, nil
	}
	var n int64
	if err := s.db.Model(&store.Node{}).Where("agent_key = ? AND id <> ?", key, excludeID).Count(&n).Error; err != nil {
		return false, err
	}
	return n > 0, nil
}

// normalizeAgentURL 校验并规范化节点 node-agent 地址；空字符串表示未接入虚拟机池。
func normalizeAgentURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("agentUrl 必须是 http:// 或 https:// 开头的地址")
	}
	return strings.TrimRight(raw, "/"), nil
}

// validNodeStatus 校验节点状态。
func validNodeStatus(status string) bool {
	return status == store.NodeOnline || status == store.NodeDegraded || status == store.NodeOffline
}

// validateNodeFields 校验端口与容量，返回规范化后的状态。
func validateNodeFields(port, capacity int) error {
	if port < 1 || port > 65535 {
		return errBadRequest("agentPort 需在 1-65535 之间")
	}
	if capacity < 1 || capacity > 1000 {
		return errBadRequest("capacity 需在 1-1000 之间")
	}
	return nil
}

// handleAdminListNodes 节点列表，支持可选 status / keyword / page / pageSize。
func (s *Server) handleAdminListNodes(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	q := s.db.Model(&store.Node{})
	if raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))); raw != "" {
		if !validNodeStatus(raw) {
			writeErr(w, CodeBadRequest, "非法的节点状态: "+raw)
			return
		}
		q = q.Where("status = ?", raw)
	}
	if keyword := strings.TrimSpace(r.URL.Query().Get("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("name LIKE ? OR region LIKE ? OR host LIKE ? OR agent_key LIKE ?", like, like, like, like)
	}
	list, total, err := pageQuery[store.Node](q, "id ASC", pg, 0)
	if err != nil {
		respondError(w, err)
		return
	}
	views := nodeViews(list)
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// handleAdminCreateNode 新建节点。
func (s *Server) handleAdminCreateNode(w http.ResponseWriter, r *http.Request) {
	var p nodePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	name, host := "", ""
	if p.Name != nil {
		name = strings.TrimSpace(*p.Name)
	}
	if name == "" {
		writeErr(w, CodeBadRequest, "节点名称不能为空")
		return
	}
	if p.Host != nil {
		host = strings.TrimSpace(*p.Host)
	}
	if host == "" {
		writeErr(w, CodeBadRequest, "节点 host 不能为空")
		return
	}
	port := 9000
	if p.AgentPort != nil {
		port = *p.AgentPort
	}
	capacity := 8
	if p.Capacity != nil {
		capacity = *p.Capacity
	}
	if err := validateNodeFields(port, capacity); err != nil {
		respondError(w, err)
		return
	}
	status := store.NodeOnline
	if p.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*p.Status))
	}
	if !validNodeStatus(status) {
		writeErr(w, CodeBadRequest, "status 只能是 online、degraded 或 offline")
		return
	}
	agentKey := ""
	if p.AgentKey != nil {
		key, err := normalizeAgentKey(*p.AgentKey)
		if err != nil {
			writeErr(w, CodeBadRequest, err.Error())
			return
		}
		agentKey = key
	}
	var dup int64
	if err := s.db.Model(&store.Node{}).Where("name = ?", name).Count(&dup).Error; err != nil {
		respondError(w, err)
		return
	}
	if dup > 0 {
		writeErr(w, CodeConflict, "同名节点已存在")
		return
	}
	if taken, err := s.agentKeyTaken(agentKey, 0); err != nil {
		respondError(w, err)
		return
	} else if taken {
		writeErr(w, CodeConflict, "agentKey 已被其他节点使用")
		return
	}
	if p.ClearAgentToken {
		writeErr(w, CodeBadRequest, "新建节点没有可清除的令牌；如需配置请填写 agentToken")
		return
	}
	agentTokenHash, err := normalizeAgentToken(p.AgentToken)
	if err != nil {
		writeErr(w, CodeBadRequest, err.Error())
		return
	}
	if taken, err := s.agentTokenHashTaken(agentTokenHash, 0); err != nil {
		respondError(w, err)
		return
	} else if taken {
		writeErr(w, CodeConflict, "该节点令牌已被其他节点使用")
		return
	}

	node := store.Node{Name: name, AgentKey: agentKey, AgentTokenHash: agentTokenHash, Host: host, AgentPort: port, Capacity: capacity, Status: status, GPUCount: 1}
	if p.Region != nil {
		node.Region = strings.TrimSpace(*p.Region)
	}
	if p.AgentURL != nil {
		agentURL, err := normalizeAgentURL(*p.AgentURL)
		if err != nil {
			writeErr(w, CodeBadRequest, err.Error())
			return
		}
		node.AgentURL = agentURL
	}
	if p.GPUModel != nil {
		node.GPUModel = strings.TrimSpace(*p.GPUModel)
	}
	if p.GPUCount != nil {
		if *p.GPUCount < 0 || *p.GPUCount > 16 {
			writeErr(w, CodeBadRequest, "gpuCount 需在 0-16 之间")
			return
		}
		node.GPUCount = *p.GPUCount
	}
	if err := s.db.Create(&node).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名节点已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, nodeViewOf(node))
}

// handleAdminUpdateNode 更新节点，未传字段保持不变。
func (s *Server) handleAdminUpdateNode(w http.ResponseWriter, r *http.Request) {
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
	var p nodePayload
	if err := decodeJSON(r, &p); err != nil {
		respondError(w, err)
		return
	}
	if p.Name != nil {
		name := strings.TrimSpace(*p.Name)
		if name == "" {
			writeErr(w, CodeBadRequest, "节点名称不能为空")
			return
		}
		if name != node.Name {
			var dup int64
			if err := s.db.Model(&store.Node{}).Where("name = ? AND id <> ?", name, node.ID).Count(&dup).Error; err != nil {
				respondError(w, err)
				return
			}
			if dup > 0 {
				writeErr(w, CodeConflict, "同名节点已存在")
				return
			}
		}
		node.Name = name
	}
	if p.Region != nil {
		node.Region = strings.TrimSpace(*p.Region)
	}
	if p.AgentKey != nil {
		key, err := normalizeAgentKey(*p.AgentKey)
		if err != nil {
			writeErr(w, CodeBadRequest, err.Error())
			return
		}
		if taken, err := s.agentKeyTaken(key, node.ID); err != nil {
			respondError(w, err)
			return
		} else if taken {
			writeErr(w, CodeConflict, "agentKey 已被其他节点使用")
			return
		}
		node.AgentKey = key
	}
	if p.AgentURL != nil {
		agentURL, err := normalizeAgentURL(*p.AgentURL)
		if err != nil {
			writeErr(w, CodeBadRequest, err.Error())
			return
		}
		node.AgentURL = agentURL
	}
	if p.Host != nil {
		host := strings.TrimSpace(*p.Host)
		if host == "" {
			writeErr(w, CodeBadRequest, "节点 host 不能为空")
			return
		}
		node.Host = host
	}
	if p.AgentPort != nil {
		node.AgentPort = *p.AgentPort
	}
	if p.Capacity != nil {
		if *p.Capacity < node.ActiveSessions {
			writeErr(w, CodeConflict, fmt.Sprintf("容量不能小于当前并发 %d", node.ActiveSessions))
			return
		}
		node.Capacity = *p.Capacity
	}
	if err := validateNodeFields(node.AgentPort, node.Capacity); err != nil {
		respondError(w, err)
		return
	}
	if p.Status != nil {
		status := strings.ToLower(strings.TrimSpace(*p.Status))
		if !validNodeStatus(status) {
			writeErr(w, CodeBadRequest, "status 只能是 online、degraded 或 offline")
			return
		}
		node.Status = status
	}
	if p.GPUModel != nil {
		node.GPUModel = strings.TrimSpace(*p.GPUModel)
	}
	if p.GPUCount != nil {
		if *p.GPUCount < 0 || *p.GPUCount > 16 {
			writeErr(w, CodeBadRequest, "gpuCount 需在 0-16 之间")
			return
		}
		node.GPUCount = *p.GPUCount
	}
	// agentToken 留空表示不修改；clearAgentToken=true 显式清除；两者同时给非空值视为歧义。
	agentTokenHash, err := normalizeAgentToken(p.AgentToken)
	if err != nil {
		writeErr(w, CodeBadRequest, err.Error())
		return
	}
	if p.ClearAgentToken && agentTokenHash != "" {
		writeErr(w, CodeBadRequest, "agentToken 与 clearAgentToken 不能同时设置")
		return
	}
	if !p.ClearAgentToken && agentTokenHash != "" {
		if taken, err := s.agentTokenHashTaken(agentTokenHash, node.ID); err != nil {
			respondError(w, err)
			return
		} else if taken {
			writeErr(w, CodeConflict, "该节点令牌已被其他节点使用")
			return
		}
	}
	if p.ClearAgentToken {
		node.AgentTokenHash = ""
	} else if agentTokenHash != "" {
		node.AgentTokenHash = agentTokenHash
	}
	if err := s.db.Save(&node).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeErr(w, CodeConflict, "同名节点已存在")
			return
		}
		respondError(w, err)
		return
	}
	writeOK(w, nodeViewOf(node))
}

// handleAdminDeleteNode 删除节点；仍有并发或活跃会话时拒绝。
func (s *Server) handleAdminDeleteNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	// 节点、会话、部署任务三项检查与删除放在同一事务：避免检查通过后被并发创建
	// 会话（悬空会话）或部署任务（永远无人领取的 pending 任务）。
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var node store.Node
		if err := tx.First(&node, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errNotFound("节点不存在")
			}
			return err
		}
		var active int64
		if err := tx.Model(&store.Session{}).
			Where("node_id = ? AND status IN ?", id, []string{store.SessionCreating, store.SessionRunning, store.SessionArrears, store.SessionClosing}).
			Count(&active).Error; err != nil {
			return err
		}
		if active > 0 || node.ActiveSessions > 0 {
			return errConflict("节点仍有进行中的会话，无法删除")
		}
		// 未完成的部署任务只能由该节点的 node-agent 领取；节点删掉后任务会永远停在
		// pending/running，因此直接拒绝删除，避免留下无法回收的幽灵任务。
		var unfinished int64
		if err := tx.Model(&store.DeployTask{}).
			Where("node_id = ? AND status IN ?", id, []string{store.DeployPending, store.DeployRunning}).
			Count(&unfinished).Error; err != nil {
			return err
		}
		if unfinished > 0 {
			return errConflict("节点仍有 %d 个未完成的部署任务，无法删除", unfinished)
		}
		return tx.Delete(&store.Node{}, id).Error
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"id": id, "deleted": true})
}

// handleAdminProbeNode 通过 TCP 连接 host:agentPort 探测节点是否存活，并同步 status。
func (s *Server) handleAdminProbeNode(w http.ResponseWriter, r *http.Request) {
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
	addr := net.JoinHostPort(node.Host, strconv.Itoa(node.AgentPort))
	probeStart := time.Now()
	conn, dialErr := net.DialTimeout("tcp", addr, 3*time.Second)
	latency := time.Since(probeStart)
	reachable := dialErr == nil
	if conn != nil {
		_ = conn.Close()
	}
	errText := ""
	if dialErr != nil {
		errText = dialErr.Error()
	}
	status := store.NodeOnline
	if !reachable {
		status = store.NodeOffline
	}
	now := time.Now()
	if err := s.db.Model(&store.Node{}).Where("id = ?", id).Updates(map[string]any{
		"status":            status,
		"last_heartbeat_at": &now,
	}).Error; err != nil {
		respondError(w, err)
		return
	}
	node.Status = status
	node.LastHeartbeatAt = &now
	message := "TCP 连接成功"
	if !reachable {
		message = "TCP 连接失败: " + errText
	}
	writeOK(w, map[string]any{
		"node":      nodeViewOf(node),
		"address":   addr,
		"ok":        reachable,
		"reachable": reachable,
		"latencyMs": latency.Milliseconds(),
		"message":   message,
		"error":     errText,
		"probedAt":  now,
	})
}

// handleAdminListSessions 全部会话，支持 status / keyword 过滤并附带用户名。
// 带 page 时返回 {items,total,page,pageSize}；不带 page 时沿用 limit（默认 50，上限 200）的旧数组响应。
func (s *Server) handleAdminListSessions(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	if status != "" && !validSessionStatus(status) {
		writeErr(w, CodeBadRequest, "非法的会话状态: "+status)
		return
	}
	q := s.db.Model(&store.Session{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if keyword := strings.TrimSpace(r.URL.Query().Get("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where(
			"session_no LIKE ? OR game_name LIKE ? OR node_name LIKE ? OR vm_name LIKE ?"+
				" OR CAST(id AS TEXT) LIKE ? OR CAST(user_id AS TEXT) LIKE ?"+
				" OR user_id IN (SELECT id FROM users WHERE username LIKE ? OR nickname LIKE ?)"+
				" OR node_id IN (SELECT id FROM nodes WHERE agent_key LIKE ?)",
			like, like, like, like, like, like, like, like, like)
	}
	limit := queryInt(r, "limit", 50, 200)
	list, total, err := pageQuery[store.Session](q, "id DESC", pg, limit)
	if err != nil {
		respondError(w, err)
		return
	}
	userIDs := make([]int64, 0, len(list))
	seen := make(map[int64]struct{}, len(list))
	nodeIDs := make([]int64, 0, len(list))
	seenNodes := make(map[int64]struct{}, len(list))
	for i := range list {
		if _, ok := seen[list[i].UserID]; !ok {
			seen[list[i].UserID] = struct{}{}
			userIDs = append(userIDs, list[i].UserID)
		}
		if _, ok := seenNodes[list[i].NodeID]; !ok {
			seenNodes[list[i].NodeID] = struct{}{}
			nodeIDs = append(nodeIDs, list[i].NodeID)
		}
	}
	names := make(map[int64]string, len(userIDs))
	if len(userIDs) > 0 {
		var users []store.User
		if err := s.db.Where("id IN ?", userIDs).Find(&users).Error; err != nil {
			respondError(w, err)
			return
		}
		for i := range users {
			names[users[i].ID] = users[i].Username
		}
	}
	// 会话视图补充节点的 agentKey，方便管理端直接对应到 node-agent 的 NodeID。
	agentKeys := make(map[int64]string, len(nodeIDs))
	if len(nodeIDs) > 0 {
		var nodes []store.Node
		if err := s.db.Select("id", "agent_key").Where("id IN ?", nodeIDs).Find(&nodes).Error; err != nil {
			respondError(w, err)
			return
		}
		for i := range nodes {
			agentKeys[nodes[i].ID] = nodes[i].AgentKey
		}
	}
	views := make([]sessionView, 0, len(list))
	for i := range list {
		v := sessionViewOf(&list[i])
		v.Username = names[list[i].UserID]
		v.AgentKey = agentKeys[list[i].NodeID]
		views = append(views, v)
	}
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// handleAdminKillSession 管理员强制结束会话（走同一套结算逻辑）。
func (s *Server) handleAdminKillSession(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	out, _, err := s.settleAndClose(id, "管理员强制结束", nil)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{"session": sessionViewOf(out)})
}

// handleAdminAgentCommand 返回在节点上拉起 agent 的命令行；每次调用重新签发 agent 令牌。
func (s *Server) handleAdminAgentCommand(w http.ResponseWriter, r *http.Request) {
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
	tier, ok := stream.ResolveTier(st.Quality)
	if !ok {
		tier, _ = stream.ResolveTier(stream.DefaultTier)
	}
	now := time.Now()
	token, exp, err := stream.SignWithTTL(s.cfg.Stream.Secret, st.SessionNo, stream.RoleAgent, now,
		time.Duration(s.cfg.Stream.TokenTTLSeconds)*time.Second)
	if err != nil {
		respondError(w, fmt.Errorf("签发 agent 令牌失败: %w", err))
		return
	}
	if err := s.db.Model(&store.Session{}).Where("id = ?", st.ID).Update("agent_token", token).Error; err != nil {
		respondError(w, err)
		return
	}
	command := stream.AgentCommand(s.cfg.Signaling.BaseURL, st.SessionNo, token, tier)
	writeOK(w, map[string]any{
		"sessionNo":   st.SessionNo,
		"wsUrl":       s.cfg.Signaling.BaseURL,
		"token":       token,
		"command":     command,
		"width":       tier.Width,
		"height":      tier.Height,
		"fps":         tier.FPS,
		"bitrateKbps": tier.BitrateKbps,
		"expiresAt":   exp,
	})
}
