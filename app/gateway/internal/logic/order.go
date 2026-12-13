package logic

import (
	"context"
	"strconv"
	"strings"

	containerpb "github.com/hequan2017/go-docker-manage/app/container/rpc/pb"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type OrderLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewOrderLogic(ctx context.Context, svcCtx *svc.ServiceContext) *OrderLogic {
	return &OrderLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func toOrder(o *orderpb.OrderInfo, names map[int64]string) types.Order {
	return types.Order{
		Id:                o.Id,
		OrderNo:           o.OrderNo,
		UserId:            o.UserId,
		PlanId:            o.PlanId,
		PlanName:          o.PlanName,
		GpuModel:          o.GpuModel,
		GpuCount:          int(o.GpuCount),
		CpuCores:          int(o.CpuCores),
		MemoryMb:          o.MemoryMb,
		PricePerHourCents: o.PricePerHourCents,
		Image:             o.Image,
		NodeId:            o.NodeId,
		NodeName:          names[o.NodeId],
		ContainerId:       o.ContainerId,
		Name:              o.Name,
		Status:            o.Status,
		PrepaidCents:      o.PrepaidCents,
		FinalCents:        o.FinalCents,
		UsedSeconds:       o.UsedSeconds,
		StartedAt:         o.StartedAt,
		StoppedAt:         o.StoppedAt,
		CreatedAt:         o.CreatedAt,
		LastError:         o.LastError,
	}
}

func (l *OrderLogic) failOrder(orderID int64, cause error) {
	if _, err := l.svcCtx.OrderRpc.FailOrder(l.ctx, &orderpb.FailOrderReq{
		OrderId: orderID, Reason: cause.Error(),
	}); err != nil {
		l.Errorf("fail order %d: %v", orderID, err)
	}
}

// Create 完整下单链路:扣费/占库存 -> 创建 GPU 容器 -> 标记运行。
// 任一步失败都会回滚订单并退款。
func (l *OrderLogic) Create(in *types.CreateOrderReq) (*types.Order, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.CreateOrder(l.ctx, &orderpb.CreateOrderReq{
		UserId: uid, PlanId: in.PlanId, Name: strings.TrimSpace(in.Name),
	})
	if err != nil {
		return nil, err
	}
	o := resp.Order
	containerName := "gpu-" + strings.ToLower(o.OrderNo)
	labels := map[string]string{
		"gdm.managed":   "true",
		"gdm.order_id":  strconv.FormatInt(o.Id, 10),
		"gdm.order_no":  o.OrderNo,
		"gdm.user_id":   strconv.FormatInt(uid, 10),
		"gdm.plan_id":   strconv.FormatInt(o.PlanId, 10),
		"gdm.gpu_model": o.GpuModel,
		"gdm.gpu_count": strconv.Itoa(int(o.GpuCount)),
	}
	env := []string{
		"ORDER_NO=" + o.OrderNo,
		"ORDER_ID=" + strconv.FormatInt(o.Id, 10),
		"USER_ID=" + strconv.FormatInt(uid, 10),
		"PLAN_NAME=" + o.PlanName,
		"GPU_MODEL=" + o.GpuModel,
		"GPU_COUNT=" + strconv.Itoa(int(o.GpuCount)),
	}
	created, err := l.svcCtx.ContainerRpc.CreateContainer(l.ctx, &containerpb.CreateContainerReq{
		NodeId:   o.NodeId,
		Name:     containerName,
		Image:    o.Image,
		Env:      env,
		CpuCores: float64(o.CpuCores),
		MemoryMb: o.MemoryMb,
		GpuCount: o.GpuCount,
		GpuType:  o.GpuModel,
		Runtime:  "nvidia",
		Labels:   labels,
	})
	if err != nil {
		l.failOrder(o.Id, err)
		st := status.Convert(err)
		return nil, status.Error(st.Code(), "创建 GPU 容器失败: "+st.Message())
	}
	if _, err := l.svcCtx.ContainerRpc.ContainerAction(l.ctx, &containerpb.ContainerActionReq{
		NodeId: o.NodeId, ContainerId: created.ContainerId, Action: "start",
	}); err != nil {
		if _, rmErr := l.svcCtx.ContainerRpc.RemoveContainer(l.ctx, &containerpb.RemoveContainerReq{
			NodeId: o.NodeId, ContainerId: created.ContainerId, Force: true,
		}); rmErr != nil {
			l.Errorf("cleanup container %s: %v", created.ContainerId, rmErr)
		}
		l.failOrder(o.Id, err)
		st := status.Convert(err)
		return nil, status.Error(st.Code(), "启动 GPU 容器失败: "+st.Message())
	}
	mark, err := l.svcCtx.OrderRpc.MarkOrderRunning(l.ctx, &orderpb.MarkOrderRunningReq{
		OrderId: o.Id, ContainerId: created.ContainerId,
	})
	if err != nil {
		if _, rmErr := l.svcCtx.ContainerRpc.RemoveContainer(l.ctx, &containerpb.RemoveContainerReq{
			NodeId: o.NodeId, ContainerId: created.ContainerId, Force: true,
		}); rmErr != nil {
			l.Errorf("cleanup container %s: %v", created.ContainerId, rmErr)
		}
		l.failOrder(o.Id, err)
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	out := toOrder(mark.Order, names)
	l.Infof("gpu instance %s created on node %d, container=%s", out.OrderNo, out.NodeId, out.ContainerId)
	return &out, nil
}

func (l *OrderLogic) get(id, uid int64, admin bool) (*orderpb.OrderInfo, error) {
	resp, err := l.svcCtx.OrderRpc.GetOrder(l.ctx, &orderpb.GetOrderReq{OrderId: id, UserId: uid, Admin: admin})
	if err != nil {
		return nil, err
	}
	return resp.Order, nil
}

func (l *OrderLogic) Get(orderID int64) (*types.Order, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	o, err := l.get(orderID, uid, false)
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	out := toOrder(o, names)
	return &out, nil
}

func (l *OrderLogic) List(in *types.OrderListReq) (*types.OrderListResp, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.ListOrders(l.ctx, &orderpb.ListOrdersReq{
		UserId: uid, Admin: false, Status: in.Status, Limit: int32(in.Limit), Offset: int32(in.Offset),
	})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	items := make([]types.Order, 0, len(resp.Orders))
	for _, o := range resp.Orders {
		items = append(items, toOrder(o, names))
	}
	return &types.OrderListResp{Total: resp.Total, Items: items}, nil
}

func (l *OrderLogic) AdminList(in *types.AdminOrderListReq) (*types.OrderListResp, error) {
	page := in.Page
	if page <= 0 {
		page = 1
	}
	size := in.PageSize
	if size <= 0 {
		size = 20
	}
	resp, err := l.svcCtx.OrderRpc.ListOrders(l.ctx, &orderpb.ListOrdersReq{
		Admin: true, Status: in.Status, Keyword: in.Keyword,
		Limit: int32(size), Offset: int32((page - 1) * size),
	})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	items := make([]types.Order, 0, len(resp.Orders))
	for _, o := range resp.Orders {
		items = append(items, toOrder(o, names))
	}
	return &types.OrderListResp{Total: resp.Total, Items: items}, nil
}

func (l *OrderLogic) Start(orderID int64) (*types.Order, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	o, err := l.get(orderID, uid, false)
	if err != nil {
		return nil, err
	}
	if o.ContainerId == "" {
		return nil, errorx.New(errorx.CodeConflict, "实例容器尚未创建完成")
	}
	if _, err := l.svcCtx.ContainerRpc.ContainerAction(l.ctx, &containerpb.ContainerActionReq{
		NodeId: o.NodeId, ContainerId: o.ContainerId, Action: "start",
	}); err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.StartOrder(l.ctx, &orderpb.StartOrderReq{OrderId: orderID, UserId: uid})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	out := toOrder(resp.Order, names)
	return &out, nil
}

func (l *OrderLogic) Stop(orderID int64) (*types.Order, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	o, err := l.get(orderID, uid, false)
	if err != nil {
		return nil, err
	}
	if o.ContainerId != "" {
		if _, err := l.svcCtx.ContainerRpc.ContainerAction(l.ctx, &containerpb.ContainerActionReq{
			NodeId: o.NodeId, ContainerId: o.ContainerId, Action: "stop",
		}); err != nil && status.Code(err) != codes.NotFound {
			return nil, err
		}
	}
	resp, err := l.svcCtx.OrderRpc.StopOrder(l.ctx, &orderpb.StopOrderReq{OrderId: orderID, UserId: uid})
	if err != nil {
		return nil, err
	}
	names := nodeNameMap(l.ctx, l.svcCtx)
	out := toOrder(resp.Order, names)
	return &out, nil
}

func (l *OrderLogic) removeContainer(nodeID int64, containerID string) string {
	if containerID == "" {
		return ""
	}
	_, err := l.svcCtx.ContainerRpc.RemoveContainer(l.ctx, &containerpb.RemoveContainerReq{
		NodeId: nodeID, ContainerId: containerID, Force: true,
	})
	if err == nil || status.Code(err) == codes.NotFound {
		return ""
	}
	l.Errorf("remove container %s: %v", containerID, err)
	return "实例已结算,但容器删除失败: " + err.Error()
}

func (l *OrderLogic) Delete(orderID int64) (*types.DeleteOrderResp, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	resp, err := l.svcCtx.OrderRpc.DeleteOrder(l.ctx, &orderpb.DeleteOrderReq{
		OrderId: orderID, UserId: uid,
	})
	if err != nil {
		return nil, err
	}
	warning := l.removeContainer(resp.Order.NodeId, resp.Order.ContainerId)
	out := &types.DeleteOrderResp{
		Order:       toOrder(resp.Order, nodeNameMap(l.ctx, l.svcCtx)),
		RefundCents: resp.RefundCents,
		ExtraCents:  resp.ExtraCents,
		Warning:     warning,
	}
	return out, nil
}

func (l *OrderLogic) AdminDelete(orderID int64) (*types.DeleteOrderResp, error) {
	resp, err := l.svcCtx.OrderRpc.DeleteOrder(l.ctx, &orderpb.DeleteOrderReq{
		OrderId: orderID, Admin: true, Force: true,
	})
	if err != nil {
		return nil, err
	}
	warning := l.removeContainer(resp.Order.NodeId, resp.Order.ContainerId)
	out := &types.DeleteOrderResp{
		Order:       toOrder(resp.Order, nodeNameMap(l.ctx, l.svcCtx)),
		RefundCents: resp.RefundCents,
		ExtraCents:  resp.ExtraCents,
		Warning:     warning,
	}
	return out, nil
}

func (l *OrderLogic) Logs(orderID, tail int64) (string, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return "", err
	}
	o, err := l.get(orderID, uid, false)
	if err != nil {
		return "", err
	}
	if o.ContainerId == "" {
		return "", errorx.New(errorx.CodeNotFound, "实例容器尚未创建")
	}
	resp, err := l.svcCtx.ContainerRpc.ContainerLogs(l.ctx, &containerpb.ContainerLogsReq{
		NodeId: o.NodeId, ContainerId: o.ContainerId, Tail: tail, Timestamps: true,
	})
	if err != nil {
		return "", err
	}
	return resp.Logs, nil
}

func (l *OrderLogic) Stats(orderID int64) (*types.ContainerStatsResp, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	o, err := l.get(orderID, uid, false)
	if err != nil {
		return nil, err
	}
	if o.ContainerId == "" {
		return nil, errorx.New(errorx.CodeNotFound, "实例容器尚未创建")
	}
	resp, err := l.svcCtx.ContainerRpc.ContainerStats(l.ctx, &containerpb.ContainerStatsReq{
		NodeId: o.NodeId, ContainerId: o.ContainerId,
	})
	if err != nil {
		return nil, err
	}
	return &types.ContainerStatsResp{
		CpuPercent: resp.CpuPercent,
		MemUsageMb: resp.MemUsageMb,
		MemLimitMb: resp.MemLimitMb,
		NetRxMb:    resp.NetRxMb,
		NetTxMb:    resp.NetTxMb,
		Pids:       resp.Pids,
	}, nil
}
