package logic

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	nodepb "github.com/hequan2017/go-docker-manage/app/node/rpc/pb"
	orderpb "github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/core/logx"
)

type NodeLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewNodeLogic(ctx context.Context, svcCtx *svc.ServiceContext) *NodeLogic {
	return &NodeLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func toNode(n *nodepb.NodeInfo) types.Node {
	return types.Node{
		Id:           n.Id,
		Name:         n.Name,
		Host:         n.Host,
		DockerApiUrl: n.DockerApiUrl,
		Status:       n.Status,
		Description:  n.Description,
		GpuModel:     n.GpuModel,
		GpuCount:     int(n.GpuCount),
		CreatedAt:    n.CreatedAt,
	}
}

func (l *NodeLogic) Create(in *types.CreateNodeReq) (*types.Node, error) {
	resp, err := l.svcCtx.NodeRpc.CreateNode(l.ctx, &nodepb.CreateNodeReq{
		Name: in.Name, Host: in.Host, DockerApiUrl: in.DockerApiUrl, Description: in.Description,
		GpuModel: in.GpuModel, GpuCount: int32(in.GpuCount),
	})
	if err != nil {
		return nil, err
	}
	return &types.Node{
		Id: resp.Id, Name: in.Name, Host: in.Host, DockerApiUrl: in.DockerApiUrl,
		Status: "unknown", Description: in.Description, GpuModel: in.GpuModel, GpuCount: in.GpuCount,
	}, nil
}

func (l *NodeLogic) Update(in *types.UpdateNodeReq) (*types.Node, error) {
	resp, err := l.svcCtx.NodeRpc.UpdateNode(l.ctx, &nodepb.UpdateNodeReq{
		Id: in.NodeId, Name: in.Name, Host: in.Host, DockerApiUrl: in.DockerApiUrl,
		Description: in.Description, GpuModel: in.GpuModel, GpuCount: int32(in.GpuCount),
	})
	if err != nil {
		return nil, err
	}
	n := toNode(resp.Node)
	return &n, nil
}

func (l *NodeLogic) List() ([]types.Node, error) {
	resp, err := l.svcCtx.NodeRpc.ListNodes(l.ctx, &nodepb.ListNodesReq{})
	if err != nil {
		return nil, err
	}
	nodes := make([]types.Node, 0, len(resp.Nodes))
	for _, n := range resp.Nodes {
		nodes = append(nodes, toNode(n))
	}
	return nodes, nil
}

func (l *NodeLogic) Health(nodeId int64) (*types.HealthResp, error) {
	resp, err := l.svcCtx.NodeRpc.HealthCheck(l.ctx, &nodepb.HealthCheckReq{Id: nodeId})
	if err != nil {
		return nil, err
	}
	return &types.HealthResp{Ok: resp.Ok, Message: resp.Message, DockerVersion: resp.DockerVersion}, nil
}

func (l *NodeLogic) Delete(nodeId int64) error {
	if nodeId <= 0 {
		return errorx.New(errorx.CodeInvalidParam, "节点 ID 无效")
	}
	plans, err := l.svcCtx.OrderRpc.ListPlans(l.ctx, &orderpb.ListPlansReq{IncludeOffline: true, NodeId: nodeId})
	if err != nil {
		return err
	}
	if len(plans.Plans) > 0 {
		return errorx.Newf(errorx.CodeConflict, "节点仍绑定 %d 个 GPU 套餐,请先删除或迁移套餐", len(plans.Plans))
	}
	_, err = l.svcCtx.NodeRpc.DeleteNode(l.ctx, &nodepb.DeleteNodeReq{Id: nodeId})
	return err
}
