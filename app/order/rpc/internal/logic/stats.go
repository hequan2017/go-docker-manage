package logic

import (
	"context"
	"time"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type StatsLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewStatsLogic(ctx context.Context, svcCtx *svc.ServiceContext) *StatsLogic {
	return &StatsLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func (l *StatsLogic) OrderStats(_ *pb.OrderStatsReq) (*pb.OrderStatsReply, error) {
	db := l.svcCtx.DB
	var planTotal, orderTotal, running int64
	if err := db.Model(&model.GPUPlan{}).Where("status = ?", model.PlanActive).Count(&planTotal).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计套餐失败")
	}
	if err := db.Model(&model.Order{}).Count(&orderTotal).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计订单失败")
	}
	if err := db.Model(&model.Order{}).Where("status = ?", model.OrderRunning).Count(&running).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计运行实例失败")
	}

	// 收入 = 所有未失败订单的预扣费用 + 已结算的补扣费用
	var prepaid, extras int64
	if err := db.Model(&model.Order{}).Where("status <> ?", model.OrderFailed).
		Select("COALESCE(SUM(prepaid_cents),0)").Scan(&prepaid).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计收入失败")
	}
	if err := db.Model(&model.Order{}).Where("final_cents > prepaid_cents").
		Select("COALESCE(SUM(final_cents - prepaid_cents),0)").Scan(&extras).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计结算收入失败")
	}

	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var todayPrepaid, todayExtras int64
	if err := db.Model(&model.Order{}).Where("status <> ? AND created_at >= ?", model.OrderFailed, today).
		Select("COALESCE(SUM(prepaid_cents),0)").Scan(&todayPrepaid).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计今日收入失败")
	}
	if err := db.Model(&model.Order{}).Where("final_cents > prepaid_cents AND closed_at >= ?", today).
		Select("COALESCE(SUM(final_cents - prepaid_cents),0)").Scan(&todayExtras).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计今日结算失败")
	}

	return &pb.OrderStatsReply{
		PlanTotal:         planTotal,
		OrderTotal:        orderTotal,
		RunningOrders:     running,
		TotalRevenueCents: prepaid + extras,
		TodayRevenueCents: todayPrepaid + todayExtras,
	}, nil
}
