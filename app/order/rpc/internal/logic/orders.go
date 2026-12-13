package logic

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

type OrderLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewOrderLogic(ctx context.Context, svcCtx *svc.ServiceContext) *OrderLogic {
	return &OrderLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func (l *OrderLogic) loadOrder(orderID, userID int64, admin bool) (*model.Order, error) {
	if orderID <= 0 {
		return nil, status.Error(codes.InvalidArgument, "订单 ID 无效")
	}
	var o model.Order
	if err := l.svcCtx.DB.First(&o, orderID).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "实例 %d 不存在", orderID)
	}
	if !admin && o.UserID != userID {
		return nil, status.Error(codes.PermissionDenied, "无权访问该实例")
	}
	return &o, nil
}

func (l *OrderLogic) CreateOrder(in *pb.CreateOrderReq) (*pb.CreateOrderReply, error) {
	if in.UserId <= 0 || in.PlanId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "用户或套餐参数无效")
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "gpu-instance"
	}
	if utf8.RuneCountInString(name) > 48 {
		return nil, status.Error(codes.InvalidArgument, "实例名称不能超过 48 个字符")
	}

	var plan model.GPUPlan
	if err := l.svcCtx.DB.First(&plan, in.PlanId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "套餐 %d 不存在", in.PlanId)
	}
	if plan.Status != model.PlanActive {
		return nil, status.Error(codes.FailedPrecondition, "套餐已下线")
	}
	if plan.Stock <= 0 {
		return nil, status.Error(codes.FailedPrecondition, "套餐库存不足")
	}
	if plan.PricePerHourCents <= 0 {
		return nil, status.Error(codes.FailedPrecondition, "套餐价格异常")
	}

	now := time.Now()
	var order model.Order
	err := l.svcCtx.DB.Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&model.GPUPlan{}).
			Where("id = ? AND status = ? AND stock > 0", plan.ID, model.PlanActive).
			UpdateColumn("stock", gorm.Expr("stock - 1"))
		if res.Error != nil {
			return status.Error(codes.Internal, "锁定套餐库存失败")
		}
		if res.RowsAffected == 0 {
			return status.Error(codes.FailedPrecondition, "套餐库存不足或已下线")
		}

		w, err := ensureWallet(tx, in.UserId)
		if err != nil {
			return err
		}
		if w.BalanceCents < plan.PricePerHourCents {
			return status.Errorf(codes.FailedPrecondition, "余额不足,当前余额 ¥%.2f,创建需预扣 1 小时费用 ¥%.2f",
				float64(w.BalanceCents)/100, float64(plan.PricePerHourCents)/100)
		}
		newBalance := w.BalanceCents - plan.PricePerHourCents
		if err := tx.Model(w).Updates(map[string]any{
			"balance_cents":       newBalance,
			"total_consume_cents": w.TotalConsumeCents + plan.PricePerHourCents,
		}).Error; err != nil {
			return status.Error(codes.Internal, "扣减余额失败")
		}

		order = model.Order{
			OrderNo:           newOrderNo(now),
			UserID:            in.UserId,
			PlanID:            plan.ID,
			PlanName:          plan.Name,
			GPUModel:          plan.GPUModel,
			GPUCount:          plan.GPUCount,
			CPUcores:          plan.CPUcores,
			MemoryMB:          plan.MemoryMB,
			PricePerHourCents: plan.PricePerHourCents,
			Image:             plan.Image,
			NodeID:            plan.NodeID,
			Name:              name,
			Status:            model.OrderProvisioning,
			PrepaidCents:      plan.PricePerHourCents,
			CreatedAt:         now,
		}
		if err := tx.Create(&order).Error; err != nil {
			return status.Error(codes.Internal, "创建订单失败")
		}
		if err := recordTx(tx, in.UserId, "consume", -plan.PricePerHourCents, newBalance,
			fmt.Sprintf("创建实例 %s,预扣 1 小时", order.OrderNo), order.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	l.Infof("order %s created: user=%d plan=%d node=%d", order.OrderNo, order.UserID, order.PlanID, order.NodeID)
	return &pb.CreateOrderReply{Order: toPbOrder(&order)}, nil
}

func (l *OrderLogic) MarkOrderRunning(in *pb.MarkOrderRunningReq) (*pb.MarkOrderRunningReply, error) {
	var o model.Order
	if err := l.svcCtx.DB.First(&o, in.OrderId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "订单 %d 不存在", in.OrderId)
	}
	if o.Status == model.OrderRunning && o.ContainerID == in.ContainerId {
		return &pb.MarkOrderRunningReply{Order: toPbOrder(&o)}, nil
	}
	if o.Status != model.OrderProvisioning {
		return nil, status.Errorf(codes.FailedPrecondition, "订单状态为 %s,无法标记运行", o.Status)
	}
	now := time.Now()
	if err := l.svcCtx.DB.Model(&o).Updates(map[string]any{
		"status":       model.OrderRunning,
		"container_id": in.ContainerId,
		"started_at":   now,
		"resumed_at":   now,
		"last_error":   "",
	}).Error; err != nil {
		return nil, status.Error(codes.Internal, "更新订单状态失败")
	}
	o.Status = model.OrderRunning
	o.ContainerID = in.ContainerId
	o.StartedAt = &now
	o.ResumedAt = &now
	o.LastError = ""
	return &pb.MarkOrderRunningReply{Order: toPbOrder(&o)}, nil
}

func (l *OrderLogic) FailOrder(in *pb.FailOrderReq) (*pb.FailOrderReply, error) {
	var o model.Order
	if err := l.svcCtx.DB.First(&o, in.OrderId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "订单 %d 不存在", in.OrderId)
	}
	if o.Status == model.OrderFailed || o.Status == model.OrderClosed {
		return &pb.FailOrderReply{}, nil
	}
	err := l.svcCtx.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&model.GPUPlan{}).Where("id = ?", o.PlanID).
			UpdateColumn("stock", gorm.Expr("stock + 1")).Error; err != nil {
			return status.Error(codes.Internal, "回滚套餐库存失败")
		}
		if o.PrepaidCents > 0 {
			w, err := ensureWallet(tx, o.UserID)
			if err != nil {
				return err
			}
			newBalance := w.BalanceCents + o.PrepaidCents
			consume := maxInt64(0, w.TotalConsumeCents-o.PrepaidCents)
			if err := tx.Model(w).Updates(map[string]any{
				"balance_cents":       newBalance,
				"total_consume_cents": consume,
			}).Error; err != nil {
				return status.Error(codes.Internal, "退款失败")
			}
			if err := recordTx(tx, o.UserID, "refund", o.PrepaidCents, newBalance,
				"实例创建失败,退还预扣费用", o.ID); err != nil {
				return err
			}
		}
		return tx.Model(&o).Updates(map[string]any{
			"status":     model.OrderFailed,
			"last_error": strings.TrimSpace(in.Reason),
			"resumed_at": nil,
		}).Error
	})
	if err != nil {
		return nil, err
	}
	l.Infof("order %s failed and refunded: %s", o.OrderNo, in.Reason)
	return &pb.FailOrderReply{}, nil
}

func (l *OrderLogic) StartOrder(in *pb.StartOrderReq) (*pb.StartOrderReply, error) {
	o, err := l.loadOrder(in.OrderId, in.UserId, false)
	if err != nil {
		return nil, err
	}
	if o.Status == model.OrderRunning {
		return &pb.StartOrderReply{Order: toPbOrder(o)}, nil
	}
	if o.Status != model.OrderStopped {
		return nil, status.Errorf(codes.FailedPrecondition, "订单状态为 %s,无法启动", o.Status)
	}
	now := time.Now()
	updates := map[string]any{
		"status":     model.OrderRunning,
		"resumed_at": now,
		"stopped_at": nil,
	}
	if err := l.svcCtx.DB.Model(o).Updates(updates).Error; err != nil {
		return nil, status.Error(codes.Internal, "更新订单状态失败")
	}
	o.Status = model.OrderRunning
	o.ResumedAt = &now
	o.StoppedAt = nil
	if o.StartedAt == nil {
		o.StartedAt = &now
	}
	return &pb.StartOrderReply{Order: toPbOrder(o)}, nil
}

func (l *OrderLogic) StopOrder(in *pb.StopOrderReq) (*pb.StopOrderReply, error) {
	o, err := l.loadOrder(in.OrderId, in.UserId, false)
	if err != nil {
		return nil, err
	}
	if o.Status == model.OrderStopped {
		return &pb.StopOrderReply{Order: toPbOrder(o)}, nil
	}
	if o.Status != model.OrderRunning {
		return nil, status.Errorf(codes.FailedPrecondition, "订单状态为 %s,无法停止", o.Status)
	}
	now := time.Now()
	used := o.UsedSeconds
	if o.ResumedAt != nil {
		diff := int64(now.Sub(*o.ResumedAt).Seconds())
		if diff > 0 {
			used += diff
		}
	}
	if err := l.svcCtx.DB.Model(o).Updates(map[string]any{
		"status":       model.OrderStopped,
		"used_seconds": used,
		"resumed_at":   nil,
		"stopped_at":   now,
	}).Error; err != nil {
		return nil, status.Error(codes.Internal, "更新订单状态失败")
	}
	o.Status = model.OrderStopped
	o.UsedSeconds = used
	o.ResumedAt = nil
	o.StoppedAt = &now
	return &pb.StopOrderReply{Order: toPbOrder(o)}, nil
}

func (l *OrderLogic) DeleteOrder(in *pb.DeleteOrderReq) (*pb.DeleteOrderReply, error) {
	o, err := l.loadOrder(in.OrderId, in.UserId, in.Admin)
	if err != nil {
		return nil, err
	}
	if o.Status == model.OrderClosed {
		return &pb.DeleteOrderReply{Order: toPbOrder(o)}, nil
	}
	if o.Status == model.OrderFailed {
		return nil, status.Error(codes.FailedPrecondition, "实例创建失败,无需释放")
	}

	now := time.Now()
	used := o.UsedSeconds
	if o.Status == model.OrderRunning && o.ResumedAt != nil {
		if diff := int64(now.Sub(*o.ResumedAt).Seconds()); diff > 0 {
			used += diff
		}
	}
	hours := (used + 3599) / 3600
	if hours < 1 {
		hours = 1
	}
	final := o.PricePerHourCents * hours
	diff := final - o.PrepaidCents

	var refundCents, extraCents int64
	err = l.svcCtx.DB.Transaction(func(tx *gorm.DB) error {
		w, err := ensureWallet(tx, o.UserID)
		if err != nil {
			return err
		}
		newBalance := w.BalanceCents
		newConsume := w.TotalConsumeCents

		if diff > 0 {
			charge := diff
			if w.BalanceCents < diff {
				if !in.Force {
					return status.Errorf(codes.FailedPrecondition,
						"余额不足,释放需补扣 ¥%.2f(当前余额 ¥%.2f),请先充值",
						float64(diff)/100, float64(w.BalanceCents)/100)
				}
				charge = w.BalanceCents
			}
			newBalance -= charge
			newConsume += charge
			extraCents = charge
			if err := recordTx(tx, o.UserID, "consume", -charge, newBalance,
				fmt.Sprintf("释放实例 %s,补扣 %d 小时费用", o.OrderNo, hours), o.ID); err != nil {
				return err
			}
		} else if diff < 0 {
			refundCents = -diff
			newBalance += refundCents
			newConsume = maxInt64(0, newConsume-refundCents)
			if err := recordTx(tx, o.UserID, "refund", refundCents, newBalance,
				fmt.Sprintf("释放实例 %s,退还多扣费用", o.OrderNo), o.ID); err != nil {
				return err
			}
		}

		if newBalance != w.BalanceCents || newConsume != w.TotalConsumeCents {
			if err := tx.Model(w).Updates(map[string]any{
				"balance_cents":       newBalance,
				"total_consume_cents": newConsume,
			}).Error; err != nil {
				return status.Error(codes.Internal, "钱包结算失败")
			}
		}

		if err := tx.Model(&model.GPUPlan{}).Where("id = ?", o.PlanID).
			UpdateColumn("stock", gorm.Expr("stock + 1")).Error; err != nil {
			return status.Error(codes.Internal, "回滚套餐库存失败")
		}
		lastErr := o.LastError
		if in.Force && diff > extraCents {
			lastErr = fmt.Sprintf("管理员强制释放,余额不足少扣 ¥%.2f", float64(diff-extraCents)/100)
		}
		updates := map[string]any{
			"status":       model.OrderClosed,
			"final_cents":  final,
			"used_seconds": used,
			"resumed_at":   nil,
			"closed_at":    now,
			"last_error":   lastErr,
		}
		if o.StoppedAt == nil {
			updates["stopped_at"] = now
		}
		return tx.Model(o).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	l.Infof("order %s closed: used=%ds hours=%d final=%d extra=%d refund=%d", o.OrderNo, used, hours, final, extraCents, refundCents)
	o.Status = model.OrderClosed
	o.FinalCents = final
	o.UsedSeconds = used
	o.ResumedAt = nil
	o.ClosedAt = &now
	if o.StoppedAt == nil {
		o.StoppedAt = &now
	}
	return &pb.DeleteOrderReply{Order: toPbOrder(o), RefundCents: refundCents, ExtraCents: extraCents}, nil
}

func (l *OrderLogic) GetOrder(in *pb.GetOrderReq) (*pb.GetOrderReply, error) {
	o, err := l.loadOrder(in.OrderId, in.UserId, in.Admin)
	if err != nil {
		return nil, err
	}
	return &pb.GetOrderReply{Order: toPbOrder(o)}, nil
}

func (l *OrderLogic) ListOrders(in *pb.ListOrdersReq) (*pb.ListOrdersReply, error) {
	limit := int(in.Limit)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := int(in.Offset)
	if offset < 0 {
		offset = 0
	}
	q := l.svcCtx.DB.Model(&model.Order{})
	if !in.Admin {
		if in.UserId <= 0 {
			return nil, status.Error(codes.InvalidArgument, "用户 ID 无效")
		}
		q = q.Where("user_id = ?", in.UserId)
	}
	if in.Status != "" {
		q = q.Where("status = ?", in.Status)
	}
	if kw := strings.TrimSpace(in.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("order_no LIKE ? OR name LIKE ? OR container_id LIKE ?", like, like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计订单失败")
	}
	var orders []model.Order
	if err := q.Order("id DESC").Limit(limit).Offset(offset).Find(&orders).Error; err != nil {
		return nil, status.Error(codes.Internal, "查询订单失败")
	}
	reply := &pb.ListOrdersReply{Total: total, Orders: make([]*pb.OrderInfo, 0, len(orders))}
	for i := range orders {
		reply.Orders = append(reply.Orders, toPbOrder(&orders[i]))
	}
	return reply, nil
}
