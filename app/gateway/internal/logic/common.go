package logic

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	nodepb "github.com/hequan2017/go-docker-manage/app/node/rpc/pb"
)

// nodeNameMap 返回 nodeId -> name。节点服务异常时退化为空表,不影响主流程。
func nodeNameMap(ctx context.Context, svcCtx *svc.ServiceContext) map[int64]string {
	names := map[int64]string{}
	resp, err := svcCtx.NodeRpc.ListNodes(ctx, &nodepb.ListNodesReq{})
	if err != nil {
		return names
	}
	for _, n := range resp.Nodes {
		names[n.Id] = n.Name
	}
	return names
}
