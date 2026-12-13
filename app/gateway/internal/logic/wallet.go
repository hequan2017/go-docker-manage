package logic

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/core/logx"
)

type WalletLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewWalletLogic(ctx context.Context, svcCtx *svc.ServiceContext) *WalletLogic {
	return &WalletLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func toWallet(w *orderpb.Wallet) types.Wallet {
	return types.Wallet{
		UserId:             w.UserId,
		BalanceCents:       w.BalanceCents,
		TotalRechargeCents: w.TotalRechargeCents,
		TotalConsumeCents:  w.TotalConsumeCents,
	}
}

func (l *WalletLogic) Get() (*types.Wallet, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.GetWallet(l.ctx, &orderpb.GetWalletReq{UserId: uid})
	if err != nil {
		return nil, err
	}
	w := toWallet(resp.Wallet)
	return &w, nil
}

func (l *WalletLogic) Recharge(in *types.RechargeReq) (*types.Wallet, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.Recharge(l.ctx, &orderpb.RechargeReq{UserId: uid, AmountCents: in.AmountCents})
	if err != nil {
		return nil, err
	}
	w := toWallet(resp.Wallet)
	return &w, nil
}

func (l *WalletLogic) Transactions(limit int) ([]types.Transaction, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.ListTransactions(l.ctx, &orderpb.ListTransactionsReq{UserId: uid, Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]types.Transaction, 0, len(resp.Transactions))
	for _, t := range resp.Transactions {
		out = append(out, types.Transaction{
			Id:                t.Id,
			UserId:            t.UserId,
			Type:              t.Type,
			AmountCents:       t.AmountCents,
			BalanceAfterCents: t.BalanceAfterCents,
			Remark:            t.Remark,
			OrderId:           t.OrderId,
			CreatedAt:         t.CreatedAt,
		})
	}
	return out, nil
}

func (l *WalletLogic) AdminAdjust(userID int64, amount int64, remark string) (*types.Wallet, error) {
	if userID <= 0 {
		return nil, errorx.New(errorx.CodeInvalidParam, "用户 ID 无效")
	}
	resp, err := l.svcCtx.OrderRpc.AdjustWallet(l.ctx, &orderpb.AdjustWalletReq{
		UserId: userID, AmountCents: amount, Remark: remark,
	})
	if err != nil {
		return nil, err
	}
	w := toWallet(resp.Wallet)
	return &w, nil
}
