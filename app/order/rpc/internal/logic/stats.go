package logic

import (
	"context"
	"sort"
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

// OrderMonitor 按节点聚合未结束实例数量与已占用的 GPU 卡数,供监控中心展示。
func (l *StatsLogic) OrderMonitor(_ *pb.OrderMonitorReq) (*pb.OrderMonitorReply, error) {
	type row struct {
		NodeID int64
		Status string
		Count  int64
		GPU    int64
	}
	var rows []row
	err := l.svcCtx.DB.Model(&model.Order{}).
		Select("node_id, status, COUNT(*) AS count, COALESCE(SUM(gpu_count),0) AS gpu").
		Where("status IN ?", []string{model.OrderProvisioning, model.OrderRunning, model.OrderStopped}).
		Group("node_id, status").Scan(&rows).Error
	if err != nil {
		return nil, status.Error(codes.Internal, "统计实例监控数据失败")
	}
	reply := &pb.OrderMonitorReply{}
	usage := map[int64]*pb.NodeUsage{}
	for _, r := range rows {
		u := usage[r.NodeID]
		if u == nil {
			u = &pb.NodeUsage{NodeId: r.NodeID}
			usage[r.NodeID] = u
		}
		switch r.Status {
		case model.OrderRunning:
			u.RunningOrders += r.Count
			reply.RunningOrders += r.Count
		case model.OrderStopped:
			u.StoppedOrders += r.Count
			reply.StoppedOrders += r.Count
		case model.OrderProvisioning:
			u.ProvisioningOrders += r.Count
			reply.ProvisioningOrders += r.Count
		}
		u.GpuAllocated += r.GPU
	}
	ids := make([]int64, 0, len(usage))
	for id := range usage {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		reply.NodeUsage = append(reply.NodeUsage, usage[id])
	}
	return reply, nil
}
