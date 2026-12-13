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
	"github.com/zeromicro/go-zero/core/proc"
)

var configFile = flag.String("f", "etc/signaling.yaml", "the config file")

// shutdownDrainWait 优雅退出时等待各连接写协程发出 4003 关闭帧的最长时间。
// 正常连接会在毫秒级完成；只有阻塞在写上的慢客户端才会接近这个上限。
const shutdownDrainWait = 3 * time.Second

func main() {
	flag.Parse()

	// go-zero 的 proc 默认在 5.5s 后向自身补发 SIGTERM 强杀；本服务 HTTP 关停上限 10s，
	// 再叠加连接排空时间，放宽到 15s，避免优雅退出被提前打断。
	proc.SetTimeToForceQuit(15 * time.Second)

	var c config.Config
	conf.MustLoad(*configFile, &c)
	logx.MustSetup(c.Log)
	// 先清洗文件配置，再用环境变量覆盖，最后校验必填密钥：
	// 这样只通过 CG_STREAM_SECRET/CG_CONTROL_KEY 注入的部署也能启动。
	c.Normalize()
	if err := applyEnvOverrides(&c); err != nil {
		fmt.Fprintf(os.Stderr, "signaling 配置错误: %v\n", err)
		os.Exit(1)
	}

	if err := c.Check(); err != nil {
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
		// 恢复默认信号处理：若后续退出流程卡住，go-zero proc 的超时强杀能生效，
		// 用户再按一次 Ctrl+C 也能立即结束进程。
		stop()
	}

	// 先断开所有房间连接，让 agent/player 立刻收到关闭帧；再关闭 HTTP 服务。
	h.Shutdown(hub.CloseReasonShutdown)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logx.Errorf("[signaling] 优雅退出超时: %v", err)
	}
	// http.Server.Shutdown 不管已劫持的 WebSocket；再等写协程把 4003 关闭帧发出去。
	if !h.WaitDrained(shutdownDrainWait) {
		logx.Errorf("[signaling] 仍有连接未在 %s 内关闭，强制退出", shutdownDrainWait)
	}

	logx.Infof("[signaling] 已退出")
}

// applyEnvOverrides 允许用环境变量注入密钥与 ICE 列表，避免把它们写进仓库配置。
// 生产至少设置 CG_STREAM_SECRET 与 CG_CONTROL_KEY；CG_ENV=production 时拒绝仓库默认值。
// CG_ICE_SERVERS 为空表示不覆盖 YAML；非空时按 JSON 数组解析，非法值返回错误由 main 退出。
func applyEnvOverrides(c *config.Config) error {
	if v := strings.TrimSpace(os.Getenv("CG_STREAM_SECRET")); v != "" {
		c.Auth.Secret = v
	}
	if v := strings.TrimSpace(os.Getenv("CG_CONTROL_KEY")); v != "" {
		c.Auth.ControlKey = v
	}
	if os.Getenv("CG_ENV") == "production" && (c.Auth.Secret == "dev-stream-secret" || c.Auth.ControlKey == "dev-control-key") {
		return errors.New("生产环境不允许使用仓库默认密钥，请设置 CG_STREAM_SECRET/CG_CONTROL_KEY")
	}
	if c.Auth.Secret == "dev-stream-secret" {
		logx.Errorf("[signaling] 正在使用开发默认 Auth.Secret，生产环境请通过 CG_STREAM_SECRET 注入")
	}
	// ICE 列表用 JSON 数组注入，覆盖后 ready 消息与 /api/ice 都下发同一份配置。
	if raw := strings.TrimSpace(os.Getenv(config.EnvIceServers)); raw != "" {
		servers, err := config.ParseIceServersEnv(raw)
		if err != nil {
			return err
		}
		c.IceServers = servers
	}
	return nil
}
