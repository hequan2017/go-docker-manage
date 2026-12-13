// Command node-agent 是 Windows GPU-P 节点代理：管理预热虚拟机池、差分盘、
// 软/硬重置，并向控制面上报心跳。
//
// 单实例部署：
//
//	cg-node-agent.exe -f etc/node-agent.yaml
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/api"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/control"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/deploy"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
	"github.com/zeromicro/go-zero/core/conf"
	"github.com/zeromicro/go-zero/core/logx"
)

func main() {
	configFile := flag.String("f", "etc/node-agent.yaml", "配置文件路径")
	flag.Parse()

	var c config.Config
	// UseEnv 允许在 yaml 中用 ${CG_GUEST_PASSWORD} 之类注入 guest 凭据，避免明文落盘。
	conf.MustLoad(*configFile, &c, conf.UseEnv())
	if err := c.Normalize(); err != nil {
		fmt.Fprintf(os.Stderr, "node-agent 配置错误：%v\n", err)
		os.Exit(1)
	}
	logx.MustSetup(c.Log)
	logx.Infof("启动 %s：nodeId=%s nodeName=%s listen=%s", c.Name, c.NodeID, c.NodeName, c.ListenOn)
	logx.Infof("数据目录：VMRoot=%s ImagesRoot=%s SessionsRoot=%s PoolState=%s", c.VMRoot, c.ImagesRoot, c.SessionsRoot, c.PoolStatePath)
	logx.Infof("默认池：image=%s game=%s prewarm=%d maxVMs=%d GPU-P=%v", c.ImageID, c.GameID, *c.PrewarmCount, c.MaxVMs, *c.EnableGpuPartition)
	logx.Infof("guest agent：AgentExe=%s launchTimeout=%ds", c.AgentExe, c.LaunchTimeoutSeconds)

	guestUser, guestPassword, err := c.GuestCredential()
	if err != nil {
		log.Fatalf("加载 guest 凭据失败：%v", err)
	}
	if guestUser == "" {
		logx.Infof("未配置 GuestUser/GuestCredentialFile：释放将直接走硬重置（功能不受影响，耗时更长）")
	}

	backend := hyperv.New(hyperv.ClientOptions{
		PowerShellPath: c.PowerShellPath,
		CommandTimeout: time.Duration(c.CommandTimeoutSeconds) * time.Second,
		BootTimeout:    time.Duration(c.BootTimeoutSeconds) * time.Second,
	})

	pools := make([]pool.PoolConfig, 0, len(c.Pools))
	for _, pc := range c.Pools {
		pools = append(pools, pool.PoolConfig{ImageID: pc.ImageID, GameID: pc.GameID, PrewarmCount: pc.PrewarmCount})
	}
	p, err := pool.New(pool.Options{
		NodeID:               c.NodeID,
		Prefix:               c.VMPrefix,
		VMRoot:               c.VMRoot,
		ImagesRoot:           c.ImagesRoot,
		SessionsRoot:         c.SessionsRoot,
		StatePath:            c.PoolStatePath,
		GoldenImage:          c.GoldenImage,
		DefaultImageID:       c.ImageID,
		Pools:                pools,
		MaxVMs:               c.MaxVMs,
		CPUs:                 c.CPUs,
		MemoryMB:             c.MemoryMB,
		SwitchName:           c.SwitchName,
		EnableGPU:            *c.EnableGpuPartition,
		AutoCreateGameDisk:   *c.AutoCreateGameDisk,
		ReconcileInterval:    time.Duration(c.ReconcileSeconds) * time.Second,
		HealthInterval:       time.Duration(c.HealthCheckSeconds) * time.Second,
		OpTimeout:            time.Duration(c.CommandTimeoutSeconds) * time.Second,
		BootTimeout:          time.Duration(c.BootTimeoutSeconds) * time.Second,
		SoftResetTimeout:     time.Duration(c.SoftResetTimeoutSeconds) * time.Second,
		SoftResetAllUserTemp: *c.SoftResetAllUserTemp,
		MaxConcurrentCreates: c.MaxConcurrentCreates,
		HardResetEvery:       c.HardResetEvery,
		HardResetSessionAge:  time.Duration(c.HardResetSessionSeconds) * time.Second,
		ColdStartEstimate:    time.Duration(c.ColdStartEstimateSeconds) * time.Second,
		GuestUser:            guestUser,
		GuestPassword:        guestPassword,
		GuestScriptPath:      c.ResetScriptPath,
	}, backend)
	if err != nil {
		log.Fatalf("初始化虚拟机池失败：%v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := p.Start(ctx); err != nil {
		logx.Errorf("启动虚拟机池失败：%v", err)
		p.Close()
		os.Exit(1)
	}
	defer p.Close()

	reporter := control.New(control.Config{
		BaseURL:        c.ControlURL,
		NodeID:         c.NodeID,
		Token:          c.Token,
		Interval:       time.Duration(c.HeartbeatSeconds) * time.Second,
		ActiveSessions: func() int { return p.Stats().Allocated },
		Capacity:       func() int { return c.MaxVMs },
		Status: func() string {
			if p.Stats().Degraded {
				return "degraded"
			}
			return "online"
		},
	})
	go reporter.Run(ctx)

	// 部署任务轮询：与心跳共用 ControlURL/Token，但独立串行执行，
	// 同一节点同一时间只处理一个 reset/reinstall/update。
	var execDone chan struct{}
	if c.TaskEnabled != nil && *c.TaskEnabled {
		executor := deploy.New(deploy.Config{
			BaseURL:  c.ControlURL,
			NodeID:   c.NodeID,
			Token:    c.Token,
			Interval: time.Duration(c.TaskPollSeconds) * time.Second,
			Pool:     p,
		})
		execDone = make(chan struct{})
		go func() {
			defer close(execDone)
			executor.Run(ctx)
		}()
		logx.Infof("部署任务轮询配置：enabled=%v interval=%ds（ControlURL/Token 为空时自动关闭）", executor.Enabled(), c.TaskPollSeconds)
	} else {
		logx.Infof("TaskEnabled=false，部署任务轮询已关闭")
	}

	server := &http.Server{
		Addr:              c.ListenOn,
		Handler:           api.New(c, p, time.Duration(c.CommandTimeoutSeconds)*time.Second, api.WithAgentLauncher(backend)).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	errCh := make(chan error, 1)
	go func() {
		logx.Infof("node-agent HTTP 接口监听 %s", c.ListenOn)
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logx.Infof("收到退出信号，开始优雅退出")
	case serveErr := <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			logx.Errorf("HTTP 服务异常退出：%v", serveErr)
		}
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	if err := server.Shutdown(shutdownCtx); err != nil {
		logx.Errorf("HTTP 服务优雅退出失败：%v", err)
	}
	cancel()
	// 给执行器留出回报终态的时间；超时后继续关闭池，未回报的任务会停留在 running。
	if execDone != nil {
		select {
		case <-execDone:
		case <-time.After(10 * time.Second):
			logx.Errorf("部署任务执行器未在 10s 内退出，继续关闭虚拟机池")
		}
	}
	p.Close()
	logx.Infof("node-agent 已退出")
}
