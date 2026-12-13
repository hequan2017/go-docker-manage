package logic

import (
	"errors"
	"fmt"
	"time"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04:05")
}

func fmtTimePtr(t *time.Time) string {
	if t == nil {
		return ""
	}
	return fmtTime(*t)
}

func toPbPlan(p *model.GPUPlan) *pb.GpuPlan {
	return &pb.GpuPlan{
		Id:                p.ID,
		Name:              p.Name,
		GpuModel:          p.GPUModel,
		GpuCount:          int32(p.GPUCount),
		CpuCores:          int32(p.CPUcores),
		MemoryMb:          p.MemoryMB,
		PricePerHourCents: p.PricePerHourCents,
		Image:             p.Image,
		Stock:             int32(p.Stock),
		NodeId:            p.NodeID,
		Status:            p.Status,
		Description:       p.Description,
		CreatedAt:         fmtTime(p.CreatedAt),
	}
}

func toPbOrder(o *model.Order) *pb.OrderInfo {
	used := o.UsedSeconds
	if o.Status == model.OrderRunning && o.ResumedAt != nil {
		if diff := int64(time.Since(*o.ResumedAt).Seconds()); diff > 0 {
			used += diff
		}
	}
	return &pb.OrderInfo{
		Id:                o.ID,
		OrderNo:           o.OrderNo,
		UserId:            o.UserID,
		PlanId:            o.PlanID,
		PlanName:          o.PlanName,
		GpuModel:          o.GPUModel,
		GpuCount:          int32(o.GPUCount),
		CpuCores:          int32(o.CPUcores),
		MemoryMb:          o.MemoryMB,
		PricePerHourCents: o.PricePerHourCents,
		Image:             o.Image,
		NodeId:            o.NodeID,
		ContainerId:       o.ContainerID,
		Name:              o.Name,
		Status:            o.Status,
		PrepaidCents:      o.PrepaidCents,
		FinalCents:        o.FinalCents,
		UsedSeconds:       used,
		StartedAt:         fmtTimePtr(o.StartedAt),
		StoppedAt:         fmtTimePtr(o.StoppedAt),
		CreatedAt:         fmtTime(o.CreatedAt),
		LastError:         o.LastError,
	}
}

func toPbWallet(w *model.Wallet) *pb.Wallet {
	return &pb.Wallet{
		UserId:             w.UserID,
		BalanceCents:       w.BalanceCents,
		TotalRechargeCents: w.TotalRechargeCents,
		TotalConsumeCents:  w.TotalConsumeCents,
	}
}

func toPbTransaction(t *model.WalletTransaction) *pb.Transaction {
	return &pb.Transaction{
		Id:                t.ID,
		UserId:            t.UserID,
		Type:              t.Type,
		AmountCents:       t.AmountCents,
		BalanceAfterCents: t.BalanceAfterCents,
		Remark:            t.Remark,
		OrderId:           t.OrderID,
		CreatedAt:         fmtTime(t.CreatedAt),
	}
}

// ensureWallet 取钱包,不存在则创建。调用方需在事务中执行。
func ensureWallet(tx *gorm.DB, userID int64) (*model.Wallet, error) {
	var w model.Wallet
	err := tx.Where("user_id = ?", userID).First(&w).Error
	if err == nil {
		return &w, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, status.Error(codes.Internal, "查询钱包失败")
	}
	w = model.Wallet{UserID: userID}
	if err := tx.Create(&w).Error; err != nil {
		return nil, status.Error(codes.Internal, "初始化钱包失败")
	}
	return &w, nil
}

// recordTx 记录钱包流水。amount 正数入账、负数出账。
func recordTx(tx *gorm.DB, userID int64, kind string, amount, balanceAfter int64, remark string, orderID int64) error {
	t := &model.WalletTransaction{
		UserID:            userID,
		Type:              kind,
		AmountCents:       amount,
		BalanceAfterCents: balanceAfter,
		Remark:            remark,
		OrderID:           orderID,
	}
	if err := tx.Create(t).Error; err != nil {
		return status.Error(codes.Internal, "记录钱包流水失败")
	}
	return nil
}

func newOrderNo(now time.Time) string {
	return fmt.Sprintf("GPU%s%06d", now.Format("20060102150405"), now.UnixNano()%1_000_000)
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
