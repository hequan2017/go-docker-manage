package logic

import (
	"context"
	"strings"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type PlanLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewPlanLogic(ctx context.Context, svcCtx *svc.ServiceContext) *PlanLogic {
	return &PlanLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func validatePlan(name, gpuModel, image, planStatus string, gpuCount, cpuCores int, memoryMB, price, stock, nodeID int64) error {
	if strings.TrimSpace(name) == "" {
		return status.Error(codes.InvalidArgument, "套餐名称不能为空")
	}
	if strings.TrimSpace(gpuModel) == "" {
		return status.Error(codes.InvalidArgument, "GPU 型号不能为空")
	}
	if gpuCount <= 0 || cpuCores <= 0 || memoryMB <= 0 {
		return status.Error(codes.InvalidArgument, "GPU/CPU/内存规格必须大于 0")
	}
	if price <= 0 {
		return status.Error(codes.InvalidArgument, "每小时价格必须大于 0")
	}
	if stock < 0 {
		return status.Error(codes.InvalidArgument, "库存不能为负数")
	}
	if nodeID <= 0 {
		return status.Error(codes.InvalidArgument, "必须绑定一个 Docker 节点")
	}
	if strings.TrimSpace(image) == "" {
		return status.Error(codes.InvalidArgument, "镜像不能为空")
	}
	if planStatus != "" && planStatus != model.PlanActive && planStatus != model.PlanOffline {
		return status.Error(codes.InvalidArgument, "状态只能是 active 或 offline")
	}
	return nil
}

func (l *PlanLogic) ListPlans(in *pb.ListPlansReq) (*pb.ListPlansReply, error) {
	q := l.svcCtx.DB.Model(&model.GPUPlan{})
	if !in.IncludeOffline {
		q = q.Where("status = ?", model.PlanActive)
	}
	if in.NodeId > 0 {
		q = q.Where("node_id = ?", in.NodeId)
	}
	var plans []model.GPUPlan
	if err := q.Order("id DESC").Find(&plans).Error; err != nil {
		return nil, status.Error(codes.Internal, "查询套餐失败")
	}
	reply := &pb.ListPlansReply{Plans: make([]*pb.GpuPlan, 0, len(plans))}
	for i := range plans {
		reply.Plans = append(reply.Plans, toPbPlan(&plans[i]))
	}
	return reply, nil
}

func (l *PlanLogic) GetPlan(in *pb.GetPlanReq) (*pb.GetPlanReply, error) {
	var p model.GPUPlan
	if err := l.svcCtx.DB.First(&p, in.Id).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "套餐 %d 不存在", in.Id)
	}
	return &pb.GetPlanReply{Plan: toPbPlan(&p)}, nil
}

func (l *PlanLogic) CreatePlan(in *pb.CreatePlanReq) (*pb.CreatePlanReply, error) {
	planStatus := in.Status
	if planStatus == "" {
		planStatus = model.PlanActive
	}
	if err := validatePlan(in.Name, in.GpuModel, in.Image, planStatus, int(in.GpuCount), int(in.CpuCores), in.MemoryMb, in.PricePerHourCents, int64(in.Stock), in.NodeId); err != nil {
		return nil, err
	}
	p := model.GPUPlan{
		Name:              strings.TrimSpace(in.Name),
		GPUModel:          strings.TrimSpace(in.GpuModel),
		GPUCount:          int(in.GpuCount),
		CPUcores:          int(in.CpuCores),
		MemoryMB:          in.MemoryMb,
		PricePerHourCents: in.PricePerHourCents,
		Image:             strings.TrimSpace(in.Image),
		Stock:             int(in.Stock),
		NodeID:            in.NodeId,
		Status:            planStatus,
		Description:       in.Description,
	}
	if err := l.svcCtx.DB.Create(&p).Error; err != nil {
		return nil, status.Error(codes.Internal, "创建套餐失败")
	}
	l.Infof("gpu plan %q created, id=%d node=%d", p.Name, p.ID, p.NodeID)
	return &pb.CreatePlanReply{Id: p.ID}, nil
}

func (l *PlanLogic) UpdatePlan(in *pb.UpdatePlanReq) (*pb.UpdatePlanReply, error) {
	var p model.GPUPlan
	if err := l.svcCtx.DB.First(&p, in.Id).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "套餐 %d 不存在", in.Id)
	}
	planStatus := in.Status
	if planStatus == "" {
		planStatus = p.Status
	}
	if err := validatePlan(in.Name, in.GpuModel, in.Image, planStatus, int(in.GpuCount), int(in.CpuCores), in.MemoryMb, in.PricePerHourCents, int64(in.Stock), in.NodeId); err != nil {
		return nil, err
	}
	p.Name = strings.TrimSpace(in.Name)
	p.GPUModel = strings.TrimSpace(in.GpuModel)
	p.GPUCount = int(in.GpuCount)
	p.CPUcores = int(in.CpuCores)
	p.MemoryMB = in.MemoryMb
	p.PricePerHourCents = in.PricePerHourCents
	p.Image = strings.TrimSpace(in.Image)
	p.Stock = int(in.Stock)
	p.NodeID = in.NodeId
	p.Status = planStatus
	p.Description = in.Description
	if err := l.svcCtx.DB.Save(&p).Error; err != nil {
		return nil, status.Error(codes.Internal, "更新套餐失败")
	}
	return &pb.UpdatePlanReply{}, nil
}

func (l *PlanLogic) DeletePlan(in *pb.DeletePlanReq) (*pb.DeletePlanReply, error) {
	var active int64
	if err := l.svcCtx.DB.Model(&model.Order{}).
		Where("plan_id = ? AND status IN ?", in.Id, []string{model.OrderProvisioning, model.OrderRunning, model.OrderStopped}).
		Count(&active).Error; err != nil {
		return nil, status.Error(codes.Internal, "检查套餐订单失败")
	}
	if active > 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "套餐仍有 %d 个未释放实例,请先下线并等待用户释放", active)
	}
	res := l.svcCtx.DB.Delete(&model.GPUPlan{}, in.Id)
	if res.Error != nil {
		return nil, status.Error(codes.Internal, "删除套餐失败")
	}
	if res.RowsAffected == 0 {
		return nil, status.Errorf(codes.NotFound, "套餐 %d 不存在", in.Id)
	}
	return &pb.DeletePlanReply{}, nil
}
