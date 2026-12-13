package logic

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/hequan2017/go-docker-manage/app/container/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/container/rpc/pb"
	"github.com/hequan2017/go-docker-manage/app/node/rpc/nodeclient/nodetest"
	nodepb "github.com/hequan2017/go-docker-manage/app/node/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/dockerx/dockertest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func newLogic(nodeCli nodepb.NodeClient) *ContainerLogic {
	return NewContainerLogic(context.Background(), &svc.ServiceContext{NodeCli: nodeCli})
}

func TestContainerActionAcceptsShortID(t *testing.T) {
	addr := dockertest.NewServer(t, map[string]http.HandlerFunc{
		"POST /containers/web/start": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	l := newLogic(nodetest.At(addr))

	reply, err := l.ContainerAction(&pb.ContainerActionReq{NodeId: 1, ContainerId: "web", Action: "start"})
	if err != nil {
		t.Fatalf("ContainerAction: %v", err)
	}
	if !reply.Ok || !strings.Contains(reply.Message, "web") {
		t.Fatalf("unexpected reply: %+v", reply)
	}
}

func TestNodeRpcUnavailableIsNotReportedAsNotFound(t *testing.T) {
	l := newLogic(&nodetest.Client{Err: status.Error(codes.Unavailable, "connection refused")})

	_, err := l.ListContainers(&pb.ListContainersReq{NodeId: 1})
	if got := status.Code(err); got != codes.Unavailable {
		t.Fatalf("code = %v, want Unavailable (err=%v)", got, err)
	}
}

func TestNodeMissingIsNotFound(t *testing.T) {
	l := newLogic(&nodetest.Client{Err: status.Error(codes.NotFound, "节点 9 不存在")})

	_, err := l.ListContainers(&pb.ListContainersReq{NodeId: 9})
	if got := status.Code(err); got != codes.NotFound {
		t.Fatalf("code = %v, want NotFound (err=%v)", got, err)
	}
}

func TestDockerNotFoundMapsToNotFound(t *testing.T) {
	l := newLogic(nodetest.At(dockertest.NewServer(t, nil))) // 所有容器端点都返回 404

	_, err := l.RemoveContainer(&pb.RemoveContainerReq{NodeId: 1, ContainerId: "nope"})
	if got := status.Code(err); got != codes.NotFound {
		t.Fatalf("code = %v, want NotFound (err=%v)", got, err)
	}
}

func TestDockerConflictMapsToFailedPrecondition(t *testing.T) {
	addr := dockertest.NewServer(t, map[string]http.HandlerFunc{
		"DELETE /containers/web": func(w http.ResponseWriter, _ *http.Request) {
			dockertest.Error(w, http.StatusConflict, "You cannot remove a running container")
		},
	})
	l := newLogic(nodetest.At(addr))

	_, err := l.RemoveContainer(&pb.RemoveContainerReq{NodeId: 1, ContainerId: "web"})
	if got := status.Code(err); got != codes.FailedPrecondition {
		t.Fatalf("code = %v, want FailedPrecondition (err=%v)", got, err)
	}
}
func TestNodeStatsAggregatesRunningContainers(t *testing.T) {
	addr := dockertest.NewServer(t, map[string]http.HandlerFunc{
		"GET /info": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"NCPU":4,"MemTotal":8589934592,"ServerVersion":"27.5.1","Containers":1,"ContainersRunning":1}`))
		},
		"GET /containers/json": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"Id":"c1","Names":["/gpu-1"],"Image":"pytorch:test","State":"running","Status":"Up","Created":1700000000}]`))
		},
		"GET /containers/c1/stats": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"read":"2026-01-01T00:00:00Z","preread":"2025-12-31T23:59:59Z",
				"pids_stats":{"current":5},
				"cpu_stats":{"cpu_usage":{"total_usage":2000000000},"system_cpu_usage":8000000000,"online_cpus":4},
				"precpu_stats":{"cpu_usage":{"total_usage":1000000000},"system_cpu_usage":4000000000},
				"memory_stats":{"usage":104857600,"limit":8589934592},
				"networks":{"eth0":{"rx_bytes":10485760,"tx_bytes":2097152}}
			}`))
		},
	})
	l := newLogic(nodetest.At(addr))
	reply, err := l.NodeStats(&pb.NodeStatsReq{NodeId: 1})
	if err != nil {
		t.Fatalf("NodeStats: %v", err)
	}
	if reply.ContainersTotal != 1 || reply.ContainersRunning != 1 {
		t.Fatalf("containers = %d/%d", reply.ContainersRunning, reply.ContainersTotal)
	}
	if reply.CpuCores != 4 || reply.CpuPercent < 24 || reply.CpuPercent > 26 {
		t.Fatalf("cpu = %.2f%% / %d cores", reply.CpuPercent, reply.CpuCores)
	}
	if reply.MemUsedMb != 100 || reply.MemTotalMb != 8192 {
		t.Fatalf("memory = %.1f/%.1f MB", reply.MemUsedMb, reply.MemTotalMb)
	}
	if reply.NetRxMb != 10 || reply.NetTxMb != 2 || reply.Pids != 5 {
		t.Fatalf("net/pids = rx %.1f tx %.1f pids %d", reply.NetRxMb, reply.NetTxMb, reply.Pids)
	}
	if reply.DockerVersion != "27.5.1" {
		t.Fatalf("version = %q", reply.DockerVersion)
	}
}
