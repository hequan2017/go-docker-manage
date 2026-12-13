package logic

import (
	"context"
	"strconv"
	"time"

	containerpb "github.com/hequan2017/go-docker-manage/app/container/rpc/pb"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	imagepb "github.com/hequan2017/go-docker-manage/app/image/rpc/pb"
	nodepb "github.com/hequan2017/go-docker-manage/app/node/rpc/pb"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/mr"
)

// MonitorLogic 聚合节点 Docker 实时资源、GPU 配额与订单状态,供监控中心展示。
type MonitorLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewMonitorLogic(ctx context.Context, svcCtx *svc.ServiceContext) *MonitorLogic {
	return &MonitorLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func pct(used, total int) float64 {
	if total <= 0 {
		return 0
	}
	v := float64(used) / float64(total) * 100
	if v > 100 {
		return 100
	}
	return v
}

func (l *MonitorLogic) Stats() (*types.MonitorResp, error) {
	nodesResp, err := l.svcCtx.NodeRpc.ListNodes(l.ctx, &nodepb.ListNodesReq{})
	if err != nil {
		return nil, err
	}

	orderMon, orderErr := l.svcCtx.OrderRpc.OrderMonitor(l.ctx, &orderpb.OrderMonitorReq{})
	usage := map[int64]*orderpb.NodeUsage{}
	if orderMon != nil {
		for _, u := range orderMon.NodeUsage {
			usage[u.NodeId] = u
		}
	}

	plans, planErr := l.svcCtx.OrderRpc.ListPlans(l.ctx, &orderpb.ListPlansReq{IncludeOffline: false})

	nodeCount := len(nodesResp.Nodes)
	stats := make([]*containerpb.NodeStatsReply, nodeCount)
	nodeErr := make([]string, nodeCount)
	images := make([]int, nodeCount)
	tasks := make([]func(), 0, 2*nodeCount)
	for i, n := range nodesResp.Nodes {
		idx, nodeID := i, n.Id
		tasks = append(tasks,
			func() {
				reply, err := l.svcCtx.ContainerRpc.NodeStats(l.ctx, &containerpb.NodeStatsReq{NodeId: nodeID})
				if err != nil {
					nodeErr[idx] = "容器监控数据获取失败: " + err.Error()
					return
				}
				stats[idx] = reply
			},
			func() {
				reply, err := l.svcCtx.ImageRpc.ListImages(l.ctx, &imagepb.ListImagesReq{NodeId: nodeID})
				if err != nil {
					if nodeErr[idx] == "" {
						nodeErr[idx] = "镜像数量获取失败"
					}
					return
				}
				images[idx] = len(reply.Images)
			},
		)
	}
	mr.FinishVoid(tasks...)

	out := &types.MonitorResp{
		GeneratedAt: time.Now().Format("2006-01-02 15:04:05"),
		Nodes:       make([]types.NodeMonitor, 0, nodeCount),
		Alerts:      make([]types.MonitorAlert, 0),
	}
	cluster := &out.Cluster
	if plans != nil {
		cluster.PlanTotal = len(plans.Plans)
	}

	var cpuWeighted, cpuCoresTotal float64
	for i, n := range nodesResp.Nodes {
		nm := types.NodeMonitor{
			Id: n.Id, Name: n.Name, Status: n.Status,
			GpuModel: n.GpuModel, GpuCount: int(n.GpuCount),
			Images: images[i], Error: nodeErr[i],
		}
		if u := usage[n.Id]; u != nil {
			nm.GpuAllocated = int(u.GpuAllocated)
		}
		nm.GpuUtilizationPercent = pct(nm.GpuAllocated, nm.GpuCount)

		if s := stats[i]; s != nil {
			nm.CpuPercent = s.CpuPercent
			nm.CpuCores = int(s.CpuCores)
			nm.MemUsedMb = s.MemUsedMb
			nm.MemTotalMb = s.MemTotalMb
			nm.NetRxMb = s.NetRxMb
			nm.NetTxMb = s.NetTxMb
			nm.Pids = s.Pids
			nm.ContainersTotal = int(s.ContainersTotal)
			nm.ContainersRunning = int(s.ContainersRunning)
			nm.DockerVersion = s.DockerVersion
			cluster.ContainerTotal += nm.ContainersTotal
			cluster.ContainerRunning += nm.ContainersRunning
			cluster.MemUsedMb += nm.MemUsedMb
			cluster.MemTotalMb += nm.MemTotalMb
			if nm.CpuCores > 0 {
				cpuWeighted += nm.CpuPercent * float64(nm.CpuCores)
				cpuCoresTotal += float64(nm.CpuCores)
				cluster.CpuCores += nm.CpuCores
			}
		}
		cluster.ImageTotal += nm.Images
		cluster.GpuTotal += nm.GpuCount
		cluster.GpuAllocated += nm.GpuAllocated
		cluster.NodeTotal++

		switch n.Status {
		case "healthy":
			cluster.NodeHealthy++
		case "unhealthy":
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "critical", Title: "节点不可用",
				Message: "节点 " + n.Name + " 的 Docker API 健康检查失败",
				Target:  "node:" + n.Name,
			})
		default:
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "warning", Title: "节点状态未知",
				Message: "节点 " + n.Name + " 尚未执行健康检查",
				Target:  "node:" + n.Name,
			})
		}
		if nm.Error != "" {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "warning", Title: "节点监控异常",
				Message: n.Name + ": " + nm.Error,
				Target:  "node:" + n.Name,
			})
		}
		if nm.GpuCount > 0 && nm.GpuAllocated > nm.GpuCount {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "critical", Title: "GPU 超卖",
				Message: n.Name + " 已分配 " + strconv.Itoa(nm.GpuAllocated) + " 卡,超过节点登记数量 " + strconv.Itoa(nm.GpuCount),
				Target:  "node:" + n.Name,
			})
		} else if nm.GpuCount > 0 && nm.GpuAllocated == nm.GpuCount {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "info", Title: "GPU 已分配完",
				Message: n.Name + " 的 GPU 配额已全部被实例占用",
				Target:  "node:" + n.Name,
			})
		}
		if nm.CpuPercent >= 85 {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "warning", Title: "节点 CPU 负载过高",
				Message: n.Name + " CPU 使用率 " + strconv.FormatFloat(nm.CpuPercent, 'f', 1, 64) + "%,建议关注运行中的训练任务",
				Target:  "node:" + n.Name,
			})
		}
		if nm.MemTotalMb > 0 && nm.MemUsedMb/nm.MemTotalMb >= 0.9 {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "warning", Title: "节点内存压力",
				Message: n.Name + " 内存使用率超过 90%,可能出现 OOM 风险",
				Target:  "node:" + n.Name,
			})
		}
		out.Nodes = append(out.Nodes, nm)
	}

	if cpuCoresTotal > 0 {
		cluster.CpuPercent = cpuWeighted / cpuCoresTotal
		if cluster.CpuPercent > 100 {
			cluster.CpuPercent = 100
		}
	}
	cluster.GpuUtilizationPercent = pct(cluster.GpuAllocated, cluster.GpuTotal)

	if orderMon != nil {
		cluster.OrderRunning = orderMon.RunningOrders
		cluster.OrderStopped = orderMon.StoppedOrders
		cluster.OrderProvisioning = orderMon.ProvisioningOrders
		if orderMon.ProvisioningOrders > 0 {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "info", Title: "实例创建中",
				Message: strconv.FormatInt(orderMon.ProvisioningOrders, 10) + " 个 GPU 实例正在创建,请关注是否长时间停留",
			})
		}
	} else if orderErr != nil {
		out.Alerts = append(out.Alerts, types.MonitorAlert{
			Level: "warning", Title: "订单监控不可用", Message: orderErr.Error(),
		})
	}

	if planErr != nil {
		out.Alerts = append(out.Alerts, types.MonitorAlert{
			Level: "warning", Title: "套餐数据不可用", Message: planErr.Error(),
		})
	} else if plans != nil {
		if len(plans.Plans) == 0 {
			out.Alerts = append(out.Alerts, types.MonitorAlert{
				Level: "warning", Title: "暂无在售套餐", Message: "GPU 市场没有可售套餐,请在套餐管理中上架",
			})
		} else {
			for _, p := range plans.Plans {
				if p.Stock <= 0 {
					out.Alerts = append(out.Alerts, types.MonitorAlert{
						Level: "info", Title: "套餐库存不足",
						Message: p.Name + " 已售罄,可考虑补充库存",
						Target:  "plan:" + strconv.FormatInt(p.Id, 10),
					})
				}
			}
		}
	}
	if cluster.NodeTotal == 0 {
		out.Alerts = append(out.Alerts, types.MonitorAlert{
			Level: "warning", Title: "尚未接入节点", Message: "请在节点管理中接入 Docker 节点",
		})
	}
	if len(out.Alerts) == 0 {
		out.Alerts = append(out.Alerts, types.MonitorAlert{
			Level: "info", Title: "运行状态良好", Message: "所有节点健康,资源余量充足",
		})
	}
	return out, nil
}
