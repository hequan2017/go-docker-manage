// signaling —— 云游戏信令服务。
//
// 职责：在 Windows 实例 agent 与播放端 player 之间中继 WebSocket 信令（SDP/ICE/统计/输入），
// 同时提供开发令牌签发、健康检查与 ICE 配置下发。它是独立 HTTP 服务，不注册 Nacos。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/hequan2017/go-docker-manage/app/signaling/internal/config"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/handler"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/hub"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logx"
)

var configFile = flag.String("f", "etc/signaling.yaml", "the config file")

func main() {
	flag.Parse()

	var c config.Config
	conf.MustLoad(*configFile, &c)
	logx.MustSetup(c.Log)
	applyEnvOverrides(&c)

	if err := c.Validate(); err != nil {
		fmt.Fprintf(os.Stderr, "signaling 配置错误: %v\n", err)
		os.Exit(1)
	}

	h := hub.New()
	srv := &http.Server{
		Addr:              c.ListenOn,
		Handler:           handler.New(c, h),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		// 不设置 ReadTimeout/WriteTimeout：WebSocket 是长连接，超时由心跳与读超时控制。
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logx.Infof("[signaling] 启动，监听 %s，令牌默认有效期 %d 秒", c.ListenOn, c.Auth.TokenTTLSeconds)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		logx.Errorf("[signaling] HTTP 服务异常退出: %v", err)
		h.Shutdown(hub.CloseReasonShutdown)
		os.Exit(1)
	case <-ctx.Done():
		logx.Infof("[signaling] 收到退出信号，开始优雅退出")
	}

	// 先断开所有房间连接，让 agent/player 立刻收到关闭帧；再关闭 HTTP 服务。
	h.Shutdown(hub.CloseReasonShutdown)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logx.Errorf("[signaling] 优雅退出超时: %v", err)
	}

	logx.Infof("[signaling] 已退出")
}

// applyEnvOverrides 允许用环境变量注入密钥，避免把它们写进仓库配置。
// 生产至少设置 CG_STREAM_SECRET 与 CG_CONTROL_KEY；CG_ENV=production 时拒绝仓库默认值。
func applyEnvOverrides(c *config.Config) {
	if v := strings.TrimSpace(os.Getenv("CG_STREAM_SECRET")); v != "" {
		c.Auth.Secret = v
	}
	if v := strings.TrimSpace(os.Getenv("CG_CONTROL_KEY")); v != "" {
		c.Auth.ControlKey = v
	}
	if os.Getenv("CG_ENV") == "production" && (c.Auth.Secret == "dev-stream-secret" || c.Auth.ControlKey == "dev-control-key") {
		fmt.Fprintln(os.Stderr, "signaling 配置错误：生产环境不允许使用仓库默认密钥，请设置 CG_STREAM_SECRET/CG_CONTROL_KEY")
		os.Exit(1)
	}
	if c.Auth.Secret == "dev-stream-secret" {
		logx.Errorf("[signaling] 正在使用开发默认 Auth.Secret，生产环境请通过 CG_STREAM_SECRET 注入")
	}
}
