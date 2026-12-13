package logic

import (
	"context"
	"errors"
	"testing"

	containerpb "github.com/hequan2017/go-docker-manage/app/container/rpc/pb"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	nodepb "github.com/hequan2017/go-docker-manage/app/node/rpc/pb"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"google.golang.org/grpc"
)

type fakeMonitorContainers struct {
	containerpb.ContainerClient
	failNode int64
}

func (f fakeMonitorContainers) NodeStats(_ context.Context, in *containerpb.NodeStatsReq, _ ...grpc.CallOption) (*containerpb.NodeStatsReply, error) {
	if in.NodeId == f.failNode {
		return nil, errors.New("docker refused")
	}
	return &containerpb.NodeStatsReply{
		ContainersTotal: 5, ContainersRunning: 2,
		CpuPercent: 50, CpuCores: 4,
		MemUsedMb: 1000, MemTotalMb: 8000,
		NetRxMb: 20, NetTxMb: 10, Pids: 7, DockerVersion: "27.5.1",
	}, nil
}

type fakeMonitorOrders struct{ orderpb.OrderClient }

func (fakeMonitorOrders) OrderMonitor(context.Context, *orderpb.OrderMonitorReq, ...grpc.CallOption) (*orderpb.OrderMonitorReply, error) {
	return &orderpb.OrderMonitorReply{
		RunningOrders: 2, StoppedOrders: 1, ProvisioningOrders: 1,
		NodeUsage: []*orderpb.NodeUsage{
			{NodeId: 1, RunningOrders: 2, GpuAllocated: 3},
			{NodeId: 2, StoppedOrders: 1, GpuAllocated: 1},
		},
	}, nil
}

func (fakeMonitorOrders) ListPlans(context.Context, *orderpb.ListPlansReq, ...grpc.CallOption) (*orderpb.ListPlansReply, error) {
	return &orderpb.ListPlansReply{Plans: []*orderpb.GpuPlan{{Id: 1, Name: "RTX 4090", Stock: 0}}}, nil
}

func TestMonitorStatsAggregatesAndBuildsAlerts(t *testing.T) {
	nodes := []*nodepb.NodeInfo{
		{Id: 1, Name: "n1", Status: "healthy", GpuModel: "RTX 4090", GpuCount: 8},
		{Id: 2, Name: "n2", Status: "unhealthy", GpuModel: "A100", GpuCount: 4},
	}
	svcCtx := &svc.ServiceContext{
		NodeRpc:      &fakeNodes{nodes: nodes},
		ContainerRpc: fakeMonitorContainers{failNode: 2},
		ImageRpc:     fakeImages{},
		OrderRpc:     fakeMonitorOrders{},
	}
	got, err := NewMonitorLogic(context.Background(), svcCtx).Stats()
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if got.Cluster.NodeTotal != 2 || got.Cluster.NodeHealthy != 1 {
		t.Fatalf("nodes = %d/%d", got.Cluster.NodeHealthy, got.Cluster.NodeTotal)
	}
	if got.Cluster.GpuTotal != 12 || got.Cluster.GpuAllocated != 4 {
		t.Fatalf("gpu = %d/%d", got.Cluster.GpuAllocated, got.Cluster.GpuTotal)
	}
	if got.Cluster.ContainerTotal != 5 || got.Cluster.ContainerRunning != 2 {
		t.Fatalf("containers = %d/%d", got.Cluster.ContainerRunning, got.Cluster.ContainerTotal)
	}
	if got.Cluster.CpuPercent != 50 || got.Cluster.CpuCores != 4 {
		t.Fatalf("cpu = %.1f / %d", got.Cluster.CpuPercent, got.Cluster.CpuCores)
	}
	if got.Cluster.OrderRunning != 2 || got.Cluster.OrderStopped != 1 || got.Cluster.OrderProvisioning != 1 {
		t.Fatalf("orders = %+v", got.Cluster)
	}
	if got.Cluster.GpuUtilizationPercent < 33 || got.Cluster.GpuUtilizationPercent > 34 {
		t.Fatalf("gpu utilization = %.2f", got.Cluster.GpuUtilizationPercent)
	}
	if got.Nodes[1].Error == "" {
		t.Fatal("node 2 should carry monitoring error")
	}
	var unhealthy, soldout, provisioning bool
	for _, a := range got.Alerts {
		switch a.Title {
		case "节点不可用":
			unhealthy = true
		case "套餐库存不足":
			soldout = true
		case "实例创建中":
			provisioning = true
		}
	}
	if !unhealthy || !soldout || !provisioning {
		t.Fatalf("alerts = %+v", got.Alerts)
	}
}
