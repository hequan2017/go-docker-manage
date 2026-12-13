package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// adminUserView 管理端用户视图，含累计充值与累计消费。
type adminUserView struct {
	ID                 int64     `json:"id"`
	Username           string    `json:"username"`
	Nickname           string    `json:"nickname"`
	Role               string    `json:"role"`
	Status             string    `json:"status"`
	BalanceCents       int64     `json:"balanceCents"`
	FrozenCents        int64     `json:"frozenCents"`
	TotalRechargeCents int64     `json:"totalRechargeCents"`
	TotalConsumeCents  int64     `json:"totalConsumeCents"`
	CreatedAt          time.Time `json:"createdAt"`
}

// loadAdminUserViews 批量组装用户视图（一次查钱包，避免 N+1）。
func (s *Server) loadAdminUserViews(users []store.User) ([]adminUserView, error) {
	ids := make([]int64, 0, len(users))
	for i := range users {
		ids = append(ids, users[i].ID)
	}
	wallets := make(map[int64]store.Wallet, len(ids))
	if len(ids) > 0 {
		var list []store.Wallet
		if err := s.db.Where("user_id IN ?", ids).Find(&list).Error; err != nil {
			return nil, err
		}
		for i := range list {
			wallets[list[i].UserID] = list[i]
		}
	}
	views := make([]adminUserView, 0, len(users))
	for i := range users {
		w := wallets[users[i].ID]
		views = append(views, adminUserView{
			ID:                 users[i].ID,
			Username:           users[i].Username,
			Nickname:           users[i].Nickname,
			Role:               users[i].Role,
			Status:             users[i].Status,
			BalanceCents:       w.BalanceCents,
			FrozenCents:        w.FrozenCents,
			TotalRechargeCents: w.TotalRechargeCents,
			TotalConsumeCents:  w.TotalConsumeCents,
			CreatedAt:          users[i].CreatedAt,
		})
	}
	return views, nil
}

// handleAdminListUsers 用户列表，支持可选 keyword / page / pageSize。
func (s *Server) handleAdminListUsers(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	q := s.db.Model(&store.User{})
	if keyword := strings.TrimSpace(r.URL.Query().Get("keyword")); keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("username LIKE ? OR nickname LIKE ? OR role LIKE ? OR CAST(id AS TEXT) LIKE ?", like, like, like, like)
	}
	users, total, err := pageQuery[store.User](q, "id ASC", pg, 0)
	if err != nil {
		respondError(w, err)
		return
	}
	views, err := s.loadAdminUserViews(users)
	if err != nil {
		respondError(w, err)
		return
	}
	if !pg.Paged {
		writeOK(w, views)
		return
	}
	writePaged(w, views, total, pg)
}

// adminUserUpdateReq 只允许改角色与状态。
type adminUserUpdateReq struct {
	Status *string `json:"status"`
	Role   *string `json:"role"`
}

// handleAdminUpdateUser 修改用户角色/状态，并保护自己与最后一个可用管理员。
func (s *Server) handleAdminUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var target store.User
	if err := s.db.First(&target, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeNotFound, "用户不存在")
			return
		}
		respondError(w, err)
		return
	}
	var req adminUserUpdateReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}

	newRole, newStatus := target.Role, target.Status
	if req.Role != nil {
		newRole = strings.ToLower(strings.TrimSpace(*req.Role))
		if newRole != store.RoleUser && newRole != store.RoleAdmin {
			writeErr(w, CodeBadRequest, "role 只能是 user 或 admin")
			return
		}
	}
	if req.Status != nil {
		newStatus = strings.ToLower(strings.TrimSpace(*req.Status))
		if newStatus != store.UserActive && newStatus != store.UserDisabled {
			writeErr(w, CodeBadRequest, "status 只能是 active 或 disabled")
			return
		}
	}
	if newRole == target.Role && newStatus == target.Status {
		view, err := s.loadAdminUserViews([]store.User{target})
		if err != nil {
			respondError(w, err)
			return
		}
		writeOK(w, view[0])
		return
	}

	admin := currentUser(r)
	// 防止管理员把自己降级/禁用，导致后台锁死。
	if target.ID == admin.ID && (newRole != store.RoleAdmin || newStatus != store.UserActive) {
		writeErr(w, CodeForbidden, "不能修改自己的角色或禁用自己")
		return
	}
	// 保护最后一个可用管理员。
	if target.Role == store.RoleAdmin && target.Status == store.UserActive &&
		(newRole != store.RoleAdmin || newStatus != store.UserActive) {
		var others int64
		if err := s.db.Model(&store.User{}).
			Where("id <> ? AND role = ? AND status = ?", target.ID, store.RoleAdmin, store.UserActive).
			Count(&others).Error; err != nil {
			respondError(w, err)
			return
		}
		if others == 0 {
			writeErr(w, CodeConflict, "至少需要保留一个可用管理员")
			return
		}
	}

	if err := s.db.Model(&store.User{}).Where("id = ?", target.ID).Updates(map[string]any{
		"role":   newRole,
		"status": newStatus,
	}).Error; err != nil {
		respondError(w, err)
		return
	}
	if err := s.db.First(&target, id).Error; err != nil {
		respondError(w, err)
		return
	}
	view, err := s.loadAdminUserViews([]store.User{target})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, view[0])
}

// adminAdjustWalletReq 管理员调账请求；amountCents 可正可负。
type adminAdjustWalletReq struct {
	AmountCents int64  `json:"amountCents"`
	Remark      string `json:"remark"`
}

// maxAdjustCents 单次调账绝对值上限（分）：¥100000。
const maxAdjustCents int64 = 10000000

// handleAdminAdjustWallet 管理员给用户钱包调账。
func (s *Server) handleAdminAdjustWallet(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		respondError(w, err)
		return
	}
	var target store.User
	if err := s.db.First(&target, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			writeErr(w, CodeNotFound, "用户不存在")
			return
		}
		respondError(w, err)
		return
	}
	var req adminAdjustWalletReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}
	if req.AmountCents == 0 {
		writeErr(w, CodeBadRequest, "调账金额不能为 0（单位：分）")
		return
	}
	abs := req.AmountCents
	if abs < 0 {
		abs = -abs
	}
	if abs > maxAdjustCents {
		writeErr(w, CodeBadRequest, fmt.Sprintf("单次调账绝对值不能超过 %s", yuan(maxAdjustCents)))
		return
	}
	remark := strings.TrimSpace(req.Remark)
	if remark == "" {
		remark = "管理员调账"
	}
	var balanceAfter int64
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		balanceAfter, err = adjustWallet(tx, target.ID, req.AmountCents, remark)
		return err
	})
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, map[string]any{
		"userId":       target.ID,
		"amountCents":  req.AmountCents,
		"balanceCents": balanceAfter,
		"remark":       remark,
	})
}

// orderRow 计费流水（会话扣费）视图。
type orderRow struct {
	ID                int64     `json:"id"`
	UserID            int64     `json:"userId"`
	Username          string    `json:"username"`
	SessionID         int64     `json:"sessionId"`
	SessionNo         string    `json:"sessionNo"`
	AmountCents       int64     `json:"amountCents"`
	BalanceAfterCents int64     `json:"balanceAfterCents"`
	Remark            string    `json:"remark"`
	CreatedAt         time.Time `json:"createdAt"`
}

// handleAdminOrders 计费流水：只列会话扣费（type=consume），默认最近 50 条。
// 带 page 时返回 {items,total,page,pageSize}；不带 page 时沿用 limit（默认 50，上限 200）。
func (s *Server) handleAdminOrders(w http.ResponseWriter, r *http.Request) {
	pg, err := parsePagination(r)
	if err != nil {
		respondError(w, err)
		return
	}
	keyword := strings.TrimSpace(r.URL.Query().Get("keyword"))
	limit := queryInt(r, "limit", 50, 200)
	q := s.db.Table("wallet_transactions AS t").
		Select("t.id, t.user_id, COALESCE(u.username, '') AS username, t.session_id, t.session_no, t.amount_cents, t.balance_after_cents, t.remark, t.created_at").
		Joins("LEFT JOIN users AS u ON u.id = t.user_id").
		Where("t.type = ?", store.TxConsume)
	if keyword != "" {
		like := "%" + keyword + "%"
		q = q.Where("t.session_no LIKE ? OR t.remark LIKE ? OR u.username LIKE ? OR CAST(t.id AS TEXT) LIKE ?", like, like, like, like)
	}
	rows, total, err := pageQuery[orderRow](q, "t.id DESC", pg, limit)
	if err != nil {
		respondError(w, err)
		return
	}
	if !pg.Paged {
		writeOK(w, rows)
		return
	}
	writePaged(w, rows, total, pg)
}
