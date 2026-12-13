package logic

import (
	"context"
	"errors"
	"strings"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type WalletLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewWalletLogic(ctx context.Context, svcCtx *svc.ServiceContext) *WalletLogic {
	return &WalletLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func (l *WalletLogic) wallet(userID int64) (*model.Wallet, error) {
	var w model.Wallet
	err := l.svcCtx.DB.Where("user_id = ?", userID).First(&w).Error
	if err == nil {
		return &w, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, status.Error(codes.Internal, "查询钱包失败")
	}
	w = model.Wallet{UserID: userID}
	if err := l.svcCtx.DB.Create(&w).Error; err != nil {
		return nil, status.Error(codes.Internal, "初始化钱包失败")
	}
	return &w, nil
}

func (l *WalletLogic) GetWallet(in *pb.GetWalletReq) (*pb.GetWalletReply, error) {
	if in.UserId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "用户 ID 无效")
	}
	w, err := l.wallet(in.UserId)
	if err != nil {
		return nil, err
	}
	return &pb.GetWalletReply{Wallet: toPbWallet(w)}, nil
}

func (l *WalletLogic) Recharge(in *pb.RechargeReq) (*pb.RechargeReply, error) {
	if in.AmountCents <= 0 || in.AmountCents > 50_000_000 {
		return nil, status.Error(codes.InvalidArgument, "充值金额需在 0.01 ~ 500000 元之间")
	}
	remark := strings.TrimSpace(in.Remark)
	if remark == "" {
		remark = "在线充值(模拟支付)"
	}
	var out model.Wallet
	err := l.svcCtx.DB.Transaction(func(tx *gorm.DB) error {
		w, err := ensureWallet(tx, in.UserId)
		if err != nil {
			return err
		}
		w.BalanceCents += in.AmountCents
		w.TotalRechargeCents += in.AmountCents
		if err := tx.Model(w).Updates(map[string]any{
			"balance_cents":        w.BalanceCents,
			"total_recharge_cents": w.TotalRechargeCents,
		}).Error; err != nil {
			return status.Error(codes.Internal, "更新钱包失败")
		}
		if err := recordTx(tx, w.UserID, "recharge", in.AmountCents, w.BalanceCents, remark, 0); err != nil {
			return err
		}
		out = *w
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pb.RechargeReply{Wallet: toPbWallet(&out)}, nil
}

func (l *WalletLogic) AdjustWallet(in *pb.AdjustWalletReq) (*pb.AdjustWalletReply, error) {
	if in.AmountCents == 0 || in.AmountCents > 50_000_000 || in.AmountCents < -50_000_000 {
		return nil, status.Error(codes.InvalidArgument, "调整金额无效")
	}
	remark := strings.TrimSpace(in.Remark)
	if remark == "" {
		remark = "管理员调整余额"
	}
	var out model.Wallet
	err := l.svcCtx.DB.Transaction(func(tx *gorm.DB) error {
		w, err := ensureWallet(tx, in.UserId)
		if err != nil {
			return err
		}
		newBalance := w.BalanceCents + in.AmountCents
		if newBalance < 0 {
			return status.Errorf(codes.FailedPrecondition, "扣减后余额为负数(当前余额 %.2f 元)", float64(w.BalanceCents)/100)
		}
		if err := tx.Model(w).Update("balance_cents", newBalance).Error; err != nil {
			return status.Error(codes.Internal, "更新钱包失败")
		}
		if err := recordTx(tx, w.UserID, "adjust", in.AmountCents, newBalance, remark, 0); err != nil {
			return err
		}
		w.BalanceCents = newBalance
		out = *w
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &pb.AdjustWalletReply{Wallet: toPbWallet(&out)}, nil
}

func (l *WalletLogic) ListTransactions(in *pb.ListTransactionsReq) (*pb.ListTransactionsReply, error) {
	if in.UserId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "用户 ID 无效")
	}
	limit := int(in.Limit)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	var txs []model.WalletTransaction
	if err := l.svcCtx.DB.Where("user_id = ?", in.UserId).Order("id DESC").Limit(limit).Find(&txs).Error; err != nil {
		return nil, status.Error(codes.Internal, "查询流水失败")
	}
	reply := &pb.ListTransactionsReply{Transactions: make([]*pb.Transaction, 0, len(txs))}
	for i := range txs {
		reply.Transactions = append(reply.Transactions, toPbTransaction(&txs[i]))
	}
	return reply, nil
}
