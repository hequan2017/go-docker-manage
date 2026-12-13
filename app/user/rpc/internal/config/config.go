package config

import (
	"github.com/hequan2017/go-docker-manage/pkg/nacosx"
	"github.com/zeromicro/go-zero/zrpc"
)

type Config struct {
	zrpc.RpcServerConf
	Nacos nacosx.Config `json:",optional"`
	DB    struct {
		Path string `json:",default=data/user.db"`
	} `json:",optional"`
	// BootstrapAdmin 启动时确保该管理员账号存在(开源演示默认 admin/admin123)
	BootstrapAdmin struct {
		Username string `json:",default=admin"`
		Password string `json:",default=admin123"`
		Nickname string `json:",default=Administrator"`
	} `json:",optional"`
}
