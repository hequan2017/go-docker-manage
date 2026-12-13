// order-rpc —— GPU 套餐、钱包与订单微服务,SQLite 持久化
package main

import (
	"flag"
	"fmt"

	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/config"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/server"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/order/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/nacosx"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/zrpc"
	"google.golang.org/grpc"
)

var configFile = flag.String("f", "etc/order.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	c.Nacos.OverrideFromEnv()
	nacosx.MustLoadRemote(c.Nacos, c.Name, &c)

	ctx := svc.NewServiceContext(c)
	s := zrpc.MustNewServer(c.RpcServerConf, func(g *grpc.Server) {
		pb.RegisterOrderServer(g, server.NewOrderServer(ctx))
	})
	defer s.Stop()

	deregister := nacosx.MustRegister(c.Nacos, c.Name, c.ListenOn)
	defer deregister()

	fmt.Printf("Starting order-rpc at %s...\n", c.ListenOn)
	s.Start()
}
