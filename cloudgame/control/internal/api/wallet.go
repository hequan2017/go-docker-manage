package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"gorm.io/gorm"
)

// 演示充值上限（分）：¥10000，避免演示环境被随意刷出天量余额。
const maxRechargeCents int64 = 1000000

// transactionView 钱包流水视图。
type transactionView struct {
	ID                int64     `json:"id"`
	Type              string    `json:"type"`
	AmountCents       int64     `json:"amountCents"`
	BalanceAfterCents int64     `json:"balanceAfterCents"`
	Remark            string    `json:"remark,omitempty"`
	SessionID         int64     `json:"sessionId,omitempty"`
	SessionNo         string    `json:"sessionNo,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
}

// walletView 钱包视图：余额 + 最近 50 条流水。
type walletView struct {
	UserID             int64             `json:"userId"`
	BalanceCents       int64             `json:"balanceCents"`
	FrozenCents        int64             `json:"frozenCents"`
	TotalRechargeCents int64             `json:"totalRechargeCents"`
	TotalConsumeCents  int64             `json:"totalConsumeCents"`
	Transactions       []transactionView `json:"transactions"`
}

// walletOf 读取钱包；账户尚未建钱包时返回零值视图。
func (s *Server) walletOf(userID int64) (store.Wallet, error) {
	var wallet store.Wallet
	if err := s.db.First(&wallet, "user_id = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return store.Wallet{UserID: userID}, nil
		}
		return store.Wallet{}, err
	}
	return wallet, nil
}

// walletViewOf 组装钱包视图并附带最近流水。
func (s *Server) walletViewOf(userID int64) (walletView, error) {
	wallet, err := s.walletOf(userID)
	if err != nil {
		return walletView{}, err
	}
	var rows []store.WalletTransaction
	if err := s.db.Where("user_id = ?", userID).Order("id DESC").Limit(50).Find(&rows).Error; err != nil {
		return walletView{}, err
	}
	txs := make([]transactionView, 0, len(rows))
	for i := range rows {
		txs = append(txs, transactionView{
			ID:                rows[i].ID,
			Type:              rows[i].Type,
			AmountCents:       rows[i].AmountCents,
			BalanceAfterCents: rows[i].BalanceAfterCents,
			Remark:            rows[i].Remark,
			SessionID:         rows[i].SessionID,
			SessionNo:         rows[i].SessionNo,
			CreatedAt:         rows[i].CreatedAt,
		})
	}
	return walletView{
		UserID:             userID,
		BalanceCents:       wallet.BalanceCents,
		FrozenCents:        wallet.FrozenCents,
		TotalRechargeCents: wallet.TotalRechargeCents,
		TotalConsumeCents:  wallet.TotalConsumeCents,
		Transactions:       txs,
	}, nil
}

// handleWallet 返回余额与最近 50 条流水。
func (s *Server) handleWallet(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	view, err := s.walletViewOf(user.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, view)
}

type rechargeReq struct {
	AmountCents int64 `json:"amountCents"`
}

// handleRecharge 演示充值，直接入账并写流水。
// 仅在 Wallet.DemoRecharge=true 时开放；生产环境关闭后统一返回 403（P0-4）。
func (s *Server) handleRecharge(w http.ResponseWriter, r *http.Request) {
	if !s.cfg.Wallet.DemoRecharge {
		writeErr(w, CodeForbidden, "演示充值已关闭")
		return
	}
	var req rechargeReq
	if err := decodeJSON(r, &req); err != nil {
		respondError(w, err)
		return
	}
	if req.AmountCents <= 0 {
		writeErr(w, CodeBadRequest, "充值金额必须大于 0（单位：分）")
		return
	}
	if req.AmountCents > maxRechargeCents {
		writeErr(w, CodeBadRequest, "单次充值上限为 "+yuan(maxRechargeCents))
		return
	}
	user := currentUser(r)
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		_, err := creditWallet(tx, user.ID, req.AmountCents, store.TxRecharge, "演示充值")
		return err
	}); err != nil {
		respondError(w, err)
		return
	}
	view, err := s.walletViewOf(user.ID)
	if err != nil {
		respondError(w, err)
		return
	}
	writeOK(w, view)
}

// creditWallet 在给定事务内入账（充值/赠送），写流水并返回入账后余额。
func creditWallet(tx *gorm.DB, userID, amount int64, txType, remark string) (int64, error) {
	if amount <= 0 {
		return 0, errBadRequest("入账金额必须大于 0")
	}
	var wallet store.Wallet
	if err := tx.First(&wallet, "user_id = ?", userID).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, err
		}
		wallet = store.Wallet{UserID: userID, BalanceCents: amount}
		if txType == store.TxRecharge {
			wallet.TotalRechargeCents = amount
		}
		if err := tx.Create(&wallet).Error; err != nil {
			return 0, err
		}
	} else {
		updates := map[string]any{"balance_cents": gorm.Expr("balance_cents + ?", amount)}
		if txType == store.TxRecharge {
			updates["total_recharge_cents"] = gorm.Expr("total_recharge_cents + ?", amount)
		}
		if err := tx.Model(&store.Wallet{}).Where("user_id = ?", userID).Updates(updates).Error; err != nil {
			return 0, err
		}
		if err := tx.First(&wallet, "user_id = ?", userID).Error; err != nil {
			return 0, err
		}
	}
	if err := tx.Create(&store.WalletTransaction{
		UserID:            userID,
		Type:              txType,
		AmountCents:       amount,
		BalanceAfterCents: wallet.BalanceCents,
		Remark:            remark,
	}).Error; err != nil {
		return 0, err
	}
	return wallet.BalanceCents, nil
}

// chargeWallet 在给定事务内扣费；余额不足时扣到 0 并返回实际扣款额（不报错）。
// 返回值：实际扣款、扣款后余额。调用方根据 paid < amount 判断欠费。
func chargeWallet(tx *gorm.DB, userID, amount int64, txType, remark string, sessionID int64, sessionNo string) (int64, int64, error) {
	if amount <= 0 {
		return 0, 0, nil
	}
	var wallet store.Wallet
	if err := tx.First(&wallet, "user_id = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	paid := amount
	if paid > wallet.BalanceCents {
		paid = wallet.BalanceCents
	}
	if paid <= 0 {
		return 0, wallet.BalanceCents, nil
	}
	res := tx.Model(&store.Wallet{}).Where("user_id = ? AND balance_cents >= ?", userID, paid).Updates(map[string]any{
		"balance_cents":       gorm.Expr("balance_cents - ?", paid),
		"total_consume_cents": gorm.Expr("total_consume_cents + ?", paid),
	})
	if res.Error != nil {
		return 0, 0, res.Error
	}
	if res.RowsAffected == 0 {
		return 0, wallet.BalanceCents, nil
	}
	balanceAfter := wallet.BalanceCents - paid
	if err := tx.Create(&store.WalletTransaction{
		UserID:            userID,
		Type:              txType,
		AmountCents:       -paid,
		BalanceAfterCents: balanceAfter,
		Remark:            remark,
		SessionID:         sessionID,
		SessionNo:         sessionNo,
	}).Error; err != nil {
		return 0, 0, err
	}
	return paid, balanceAfter, nil
}

// adjustWallet 在给定事务内调账；delta 可正可负，负向调账不允许把余额扣成负数。
func adjustWallet(tx *gorm.DB, userID, delta int64, remark string) (int64, error) {
	if delta == 0 {
		return 0, errBadRequest("调账金额不能为 0")
	}
	var wallet store.Wallet
	if err := tx.First(&wallet, "user_id = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, errNotFound("用户钱包不存在")
		}
		return 0, err
	}
	if delta < 0 {
		if wallet.BalanceCents+delta < 0 {
			return 0, errInsufficient("调账后余额不能为负：当前 %s，调整 %s", yuan(wallet.BalanceCents), yuan(delta))
		}
		res := tx.Model(&store.Wallet{}).Where("user_id = ? AND balance_cents >= ?", userID, -delta).
			Update("balance_cents", gorm.Expr("balance_cents + ?", delta))
		if res.Error != nil {
			return 0, res.Error
		}
		if res.RowsAffected == 0 {
			return 0, errInsufficient("余额不足，调账失败")
		}
	} else {
		if err := tx.Model(&store.Wallet{}).Where("user_id = ?", userID).
			Update("balance_cents", gorm.Expr("balance_cents + ?", delta)).Error; err != nil {
			return 0, err
		}
	}
	if err := tx.First(&wallet, "user_id = ?", userID).Error; err != nil {
		return 0, err
	}
	if err := tx.Create(&store.WalletTransaction{
		UserID:            userID,
		Type:              store.TxAdjust,
		AmountCents:       delta,
		BalanceAfterCents: wallet.BalanceCents,
		Remark:            remark,
	}).Error; err != nil {
		return 0, err
	}
	return wallet.BalanceCents, nil
}
