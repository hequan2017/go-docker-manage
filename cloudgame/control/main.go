// 云游戏控制面入口：加载配置、初始化 SQLite（迁移 + 幂等种子）、启动 HTTP 服务与超时回收协程。
package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/api"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logx"
)

func main() {
	configFile := flag.String("f", "etc/control.yaml", "配置文件路径")
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	if err := c.Normalize(); err != nil {
		logx.Must(err)
	}
	// 密钥优先取环境变量（CG_JWT_SECRET/CG_STREAM_SECRET/CG_NODE_TOKEN）；
	// 生产环境仍是仓库默认值直接退出，非生产环境打 WARN 继续启动。
	warnings, err := c.ApplyEnvOverrides()
	if err != nil {
		// 生产环境密钥校验失败必须阻止启动：只留一行原因，不打印调用栈。
		logx.Error(err)
		os.Exit(1)
	}
	for _, warning := range warnings {
		logx.Errorf("[安全警告] %s", warning)
	}

	db, err := store.Open(c.DB.Path)
	if err != nil {
		logx.Must(err)
	}
	defer func() {
		if err := store.Close(db); err != nil {
			logx.Errorf("关闭数据库失败: %v", err)
		}
	}()

	if err := store.Seed(db, store.SeedOptions{
		AdminUsername:    c.BootstrapAdmin.Username,
		AdminPassword:    c.BootstrapAdmin.Password,
		EnableDemo:       c.Seed.EnableDemo,
		DemoUsername:     c.Seed.DemoUsername,
		DemoPassword:     c.Seed.DemoPassword,
		DemoBalanceCents: c.Seed.DemoBalanceCents,
	}); err != nil {
		logx.Must(err)
	}
	// 每节点独立令牌：启动时统计未配置 agentToken 的节点并打安全告警。
	api.WarnNodesWithoutAgentToken(db)

	logx.Infof("控制面配置：监听=%s 数据库=%s 信令=%s 播放页目录=%s 预授权=%d 分钟",
		c.ListenOn, c.DB.Path, c.Signaling.BaseURL, c.WebPlayer.Dir, c.Stream.PreAuthorizeMinutes)

	srv := api.New(c, db)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv.StartJanitor(ctx)

	httpServer := &http.Server{
		Addr:              c.ListenOn,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	listenErr := make(chan error, 1)
	go func() {
		logx.Infof("%s %s 已启动，监听 %s", c.Name, api.Version, c.ListenOn)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			listenErr <- err
		}
	}()

	select {
	case <-ctx.Done():
		logx.Infof("收到退出信号，开始优雅关闭")
	case err := <-listenErr:
		logx.Errorf("HTTP 服务异常退出: %v", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logx.Errorf("优雅关闭失败: %v", err)
	}
	logx.Infof("控制面已退出")
}
