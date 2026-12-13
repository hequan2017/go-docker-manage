package logic

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/core/logx"
)

type PlanLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewPlanLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PlanLogic {
	return &PlanLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func toPlan(p *orderpb.GpuPlan, names map[int64]string) types.Plan {
	return types.Plan{
		Id:                p.Id,
		Name:              p.Name,
		GpuModel:          p.GpuModel,
		GpuCount:          int(p.GpuCount),
		CpuCores:          int(p.CpuCores),
		MemoryMb:          p.MemoryMb,
		PricePerHourCents: p.PricePerHourCents,
		Image:             p.Image,
		Stock:             int(p.Stock),
		NodeId:            p.NodeId,
		NodeName:          names[p.NodeId],
		Status:            p.Status,
		Description:       p.Description,
		CreatedAt:         p.CreatedAt,
	}
}

func (l *PlanLogic) List(includeOffline bool) ([]types.Plan, error) {
	resp, err := l.svcCtx.OrderRpc.ListPlans(l.ctx, &orderpb.ListPlansReq{IncludeOffline: includeOffline})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	plans := make([]types.Plan, 0, len(resp.Plans))
	for _, p := range resp.Plans {
		plans = append(plans, toPlan(p, names))
	}
	return plans, nil
}

func (l *PlanLogic) Get(planID int64) (*types.Plan, error) {
	resp, err := l.svcCtx.OrderRpc.GetPlan(l.ctx, &orderpb.GetPlanReq{Id: planID})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	p := toPlan(resp.Plan, names)
	return &p, nil
}

func (l *PlanLogic) Create(in *types.CreatePlanReq) (*types.Plan, error) {
	resp, err := l.svcCtx.OrderRpc.CreatePlan(l.ctx, &orderpb.CreatePlanReq{
		Name:              in.Name,
		GpuModel:          in.GpuModel,
		GpuCount:          int32(in.GpuCount),
		CpuCores:          int32(in.CpuCores),
		MemoryMb:          in.MemoryMb,
		PricePerHourCents: in.PricePerHourCents,
		Image:             in.Image,
		Stock:             int32(in.Stock),
		NodeId:            in.NodeId,
		Status:            in.Status,
		Description:       in.Description,
	})
	if err != nil {
		return nil, err
	}
	return l.Get(resp.Id)
}

func (l *PlanLogic) Update(in *types.UpdatePlanReq) (*types.Plan, error) {
	_, err := l.svcCtx.OrderRpc.UpdatePlan(l.ctx, &orderpb.UpdatePlanReq{
		Id:                in.PlanId,
		Name:              in.Name,
		GpuModel:          in.GpuModel,
		GpuCount:          int32(in.GpuCount),
		CpuCores:          int32(in.CpuCores),
		MemoryMb:          in.MemoryMb,
		PricePerHourCents: in.PricePerHourCents,
		Image:             in.Image,
		Stock:             int32(in.Stock),
		NodeId:            in.NodeId,
		Status:            in.Status,
		Description:       in.Description,
	})
	if err != nil {
		return nil, err
	}
	return l.Get(in.PlanId)
}

func (l *PlanLogic) Delete(planID int64) error {
	if planID <= 0 {
		return errorx.New(errorx.CodeInvalidParam, "套餐 ID 无效")
	}
	_, err := l.svcCtx.OrderRpc.DeletePlan(l.ctx, &orderpb.DeletePlanReq{Id: planID})
	return err
}
