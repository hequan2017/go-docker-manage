package logic

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newTestCtx(t *testing.T) *svc.ServiceContext {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "order.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&model.GPUPlan{}, &model.Wallet{}, &model.WalletTransaction{}, &model.Order{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return &svc.ServiceContext{DB: db}
}

func seedPlan(t *testing.T, svcCtx *svc.ServiceContext, stock int) *pb.CreatePlanReply {
	t.Helper()
	resp, err := NewPlanLogic(context.Background(), svcCtx).CreatePlan(&pb.CreatePlanReq{
		Name: "RTX 4090 单卡", GpuModel: "RTX 4090", GpuCount: 1, CpuCores: 8,
		MemoryMb: 32768, PricePerHourCents: 500, Image: "pytorch:test",
		Stock: int32(stock), NodeId: 1,
	})
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	return resp
}

func TestOrderLifecycleBilling(t *testing.T) {
	svcCtx := newTestCtx(t)
	ctx := context.Background()
	plan := seedPlan(t, svcCtx, 2)

	if _, err := NewWalletLogic(ctx, svcCtx).Recharge(&pb.RechargeReq{UserId: 7, AmountCents: 10000}); err != nil {
		t.Fatalf("recharge: %v", err)
	}

	resp, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 7, PlanId: plan.Id, Name: "train"})
	if err != nil {
		t.Fatalf("create order: %v", err)
	}
	o := resp.Order
	if o.Status != model.OrderProvisioning || o.PrepaidCents != 500 {
		t.Fatalf("unexpected order: %+v", o)
	}
	w, _ := NewWalletLogic(ctx, svcCtx).GetWallet(&pb.GetWalletReq{UserId: 7})
	if w.Wallet.BalanceCents != 9500 {
		t.Fatalf("balance = %d, want 9500", w.Wallet.BalanceCents)
	}
	var p model.GPUPlan
	svcCtx.DB.First(&p, plan.Id)
	if p.Stock != 1 {
		t.Fatalf("stock = %d, want 1", p.Stock)
	}

	running, err := NewOrderLogic(ctx, svcCtx).MarkOrderRunning(&pb.MarkOrderRunningReq{OrderId: o.Id, ContainerId: "c1"})
	if err != nil || running.Order.Status != model.OrderRunning {
		t.Fatalf("mark running: %v %+v", err, running)
	}
	// 模拟已运行 2 小时 10 分钟(跨 3 个计费小时)
	past := time.Now().Add(-2*time.Hour - 10*time.Minute)
	if err := svcCtx.DB.Model(&model.Order{}).Where("id = ?", o.Id).Update("resumed_at", past).Error; err != nil {
		t.Fatalf("backdate: %v", err)
	}
	stopped, err := NewOrderLogic(ctx, svcCtx).StopOrder(&pb.StopOrderReq{OrderId: o.Id, UserId: 7})
	if err != nil || stopped.Order.Status != model.OrderStopped {
		t.Fatalf("stop: %v %+v", err, stopped)
	}
	if stopped.Order.UsedSeconds < 7800 {
		t.Fatalf("used seconds = %d", stopped.Order.UsedSeconds)
	}

	restarted, err := NewOrderLogic(ctx, svcCtx).StartOrder(&pb.StartOrderReq{OrderId: o.Id, UserId: 7})
	if err != nil || restarted.Order.Status != model.OrderRunning {
		t.Fatalf("start: %v %+v", err, restarted)
	}
	// 将 resumed_at 再回拨,确保释放时补扣
	if err := svcCtx.DB.Model(&model.Order{}).Where("id = ?", o.Id).Update("resumed_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatalf("backdate 2: %v", err)
	}
	del, err := NewOrderLogic(ctx, svcCtx).DeleteOrder(&pb.DeleteOrderReq{OrderId: o.Id, UserId: 7})
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if del.Order.Status != model.OrderClosed {
		t.Fatalf("status = %s", del.Order.Status)
	}
	// 3 小时 + 1 小时 = 4 小时,应付 2000,预扣 500,补扣 1500
	if del.ExtraCents != 1500 || del.RefundCents != 0 {
		t.Fatalf("settlement extra=%d refund=%d", del.ExtraCents, del.RefundCents)
	}
	w, _ = NewWalletLogic(ctx, svcCtx).GetWallet(&pb.GetWalletReq{UserId: 7})
	if w.Wallet.BalanceCents != 8000 {
		t.Fatalf("balance after settle = %d, want 8000", w.Wallet.BalanceCents)
	}
	var p2 model.GPUPlan
	svcCtx.DB.First(&p2, plan.Id)
	if p2.Stock != 2 {
		t.Fatalf("stock restored = %d, want 2", p2.Stock)
	}
}

func TestOrderInsufficientBalanceAndFailureRefund(t *testing.T) {
	svcCtx := newTestCtx(t)
	ctx := context.Background()
	plan := seedPlan(t, svcCtx, 1)
	if _, err := NewWalletLogic(ctx, svcCtx).Recharge(&pb.RechargeReq{UserId: 8, AmountCents: 100}); err != nil {
		t.Fatalf("recharge: %v", err)
	}
	_, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 8, PlanId: plan.Id, Name: "x"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want insufficient balance, got %v", err)
	}
	var p model.GPUPlan
	svcCtx.DB.First(&p, plan.Id)
	if p.Stock != 1 {
		t.Fatalf("stock should stay 1 after failed create, got %d", p.Stock)
	}
	var count int64
	svcCtx.DB.Model(&model.Order{}).Count(&count)
	if count != 0 {
		t.Fatalf("orders = %d, want 0", count)
	}

	// 充值后创建,再模拟容器创建失败 → 自动退款、库存回滚
	if _, err := NewWalletLogic(ctx, svcCtx).Recharge(&pb.RechargeReq{UserId: 8, AmountCents: 1000}); err != nil {
		t.Fatalf("recharge: %v", err)
	}
	resp, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 8, PlanId: plan.Id, Name: "y"})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := NewOrderLogic(ctx, svcCtx).FailOrder(&pb.FailOrderReq{OrderId: resp.Order.Id, Reason: "image pull failed"}); err != nil {
		t.Fatalf("fail order: %v", err)
	}
	w, _ := NewWalletLogic(ctx, svcCtx).GetWallet(&pb.GetWalletReq{UserId: 8})
	if w.Wallet.BalanceCents != 1100 {
		t.Fatalf("refunded balance = %d, want 1100", w.Wallet.BalanceCents)
	}
	svcCtx.DB.First(&p, plan.Id)
	if p.Stock != 1 {
		t.Fatalf("stock = %d, want 1", p.Stock)
	}
}

func TestPlanCannotDeleteWithActiveOrder(t *testing.T) {
	svcCtx := newTestCtx(t)
	ctx := context.Background()
	plan := seedPlan(t, svcCtx, 1)
	if _, err := NewWalletLogic(ctx, svcCtx).Recharge(&pb.RechargeReq{UserId: 1, AmountCents: 1000}); err != nil {
		t.Fatalf("recharge: %v", err)
	}
	if _, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 1, PlanId: plan.Id, Name: "x"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	_, err := NewPlanLogic(ctx, svcCtx).DeletePlan(&pb.DeletePlanReq{Id: plan.Id})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("want conflict, got %v", err)
	}
}
func TestOrderMonitorAggregatesNodesAndStatuses(t *testing.T) {
	svcCtx := newTestCtx(t)
	ctx := context.Background()
	plan := seedPlan(t, svcCtx, 3)
	if _, err := NewWalletLogic(ctx, svcCtx).Recharge(&pb.RechargeReq{UserId: 9, AmountCents: 10000}); err != nil {
		t.Fatalf("recharge: %v", err)
	}
	o1, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 9, PlanId: plan.Id, Name: "one"})
	if err != nil {
		t.Fatalf("create o1: %v", err)
	}
	o2, err := NewOrderLogic(ctx, svcCtx).CreateOrder(&pb.CreateOrderReq{UserId: 9, PlanId: plan.Id, Name: "two"})
	if err != nil {
		t.Fatalf("create o2: %v", err)
	}
	if _, err := NewOrderLogic(ctx, svcCtx).MarkOrderRunning(&pb.MarkOrderRunningReq{OrderId: o1.Order.Id, ContainerId: "c1"}); err != nil {
		t.Fatalf("running o1: %v", err)
	}
	if _, err := NewOrderLogic(ctx, svcCtx).StopOrder(&pb.StopOrderReq{OrderId: o2.Order.Id, UserId: 9}); err == nil {
		t.Fatal("stopping a provisioning order should fail")
	}
	mon, err := NewStatsLogic(ctx, svcCtx).OrderMonitor(&pb.OrderMonitorReq{})
	if err != nil {
		t.Fatalf("monitor: %v", err)
	}
	if mon.RunningOrders != 1 || mon.ProvisioningOrders != 1 {
		t.Fatalf("counts = running %d provisioning %d", mon.RunningOrders, mon.ProvisioningOrders)
	}
	if len(mon.NodeUsage) != 1 || mon.NodeUsage[0].GpuAllocated != 2 || mon.NodeUsage[0].NodeId != 1 {
		t.Fatalf("node usage = %+v", mon.NodeUsage)
	}
}
