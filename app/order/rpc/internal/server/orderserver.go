package server

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/logic"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
)

type OrderServer struct {
	pb.UnimplementedOrderServer
	svcCtx *svc.ServiceContext
}

func NewOrderServer(svcCtx *svc.ServiceContext) *OrderServer {
	return &OrderServer{svcCtx: svcCtx}
}

func (s *OrderServer) ListPlans(ctx context.Context, in *pb.ListPlansReq) (*pb.ListPlansReply, error) {
	return logic.NewPlanLogic(ctx, s.svcCtx).ListPlans(in)
}
func (s *OrderServer) GetPlan(ctx context.Context, in *pb.GetPlanReq) (*pb.GetPlanReply, error) {
	return logic.NewPlanLogic(ctx, s.svcCtx).GetPlan(in)
}
func (s *OrderServer) CreatePlan(ctx context.Context, in *pb.CreatePlanReq) (*pb.CreatePlanReply, error) {
	return logic.NewPlanLogic(ctx, s.svcCtx).CreatePlan(in)
}
func (s *OrderServer) UpdatePlan(ctx context.Context, in *pb.UpdatePlanReq) (*pb.UpdatePlanReply, error) {
	return logic.NewPlanLogic(ctx, s.svcCtx).UpdatePlan(in)
}
func (s *OrderServer) DeletePlan(ctx context.Context, in *pb.DeletePlanReq) (*pb.DeletePlanReply, error) {
	return logic.NewPlanLogic(ctx, s.svcCtx).DeletePlan(in)
}

func (s *OrderServer) GetWallet(ctx context.Context, in *pb.GetWalletReq) (*pb.GetWalletReply, error) {
	return logic.NewWalletLogic(ctx, s.svcCtx).GetWallet(in)
}
func (s *OrderServer) Recharge(ctx context.Context, in *pb.RechargeReq) (*pb.RechargeReply, error) {
	return logic.NewWalletLogic(ctx, s.svcCtx).Recharge(in)
}
func (s *OrderServer) AdjustWallet(ctx context.Context, in *pb.AdjustWalletReq) (*pb.AdjustWalletReply, error) {
	return logic.NewWalletLogic(ctx, s.svcCtx).AdjustWallet(in)
}
func (s *OrderServer) ListTransactions(ctx context.Context, in *pb.ListTransactionsReq) (*pb.ListTransactionsReply, error) {
	return logic.NewWalletLogic(ctx, s.svcCtx).ListTransactions(in)
}

func (s *OrderServer) CreateOrder(ctx context.Context, in *pb.CreateOrderReq) (*pb.CreateOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).CreateOrder(in)
}
func (s *OrderServer) MarkOrderRunning(ctx context.Context, in *pb.MarkOrderRunningReq) (*pb.MarkOrderRunningReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).MarkOrderRunning(in)
}
func (s *OrderServer) FailOrder(ctx context.Context, in *pb.FailOrderReq) (*pb.FailOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).FailOrder(in)
}
func (s *OrderServer) StartOrder(ctx context.Context, in *pb.StartOrderReq) (*pb.StartOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).StartOrder(in)
}
func (s *OrderServer) StopOrder(ctx context.Context, in *pb.StopOrderReq) (*pb.StopOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).StopOrder(in)
}
func (s *OrderServer) DeleteOrder(ctx context.Context, in *pb.DeleteOrderReq) (*pb.DeleteOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).DeleteOrder(in)
}
func (s *OrderServer) GetOrder(ctx context.Context, in *pb.GetOrderReq) (*pb.GetOrderReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).GetOrder(in)
}
func (s *OrderServer) ListOrders(ctx context.Context, in *pb.ListOrdersReq) (*pb.ListOrdersReply, error) {
	return logic.NewOrderLogic(ctx, s.svcCtx).ListOrders(in)
}
func (s *OrderServer) OrderStats(ctx context.Context, in *pb.OrderStatsReq) (*pb.OrderStatsReply, error) {
	return logic.NewStatsLogic(ctx, s.svcCtx).OrderStats(in)
}

func (s *OrderServer) OrderMonitor(ctx context.Context, in *pb.OrderMonitorReq) (*pb.OrderMonitorReply, error) {
	return logic.NewStatsLogic(ctx, s.svcCtx).OrderMonitor(in)
}
