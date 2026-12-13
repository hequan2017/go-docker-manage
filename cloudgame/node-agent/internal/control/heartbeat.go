// Package control 向云游戏控制面上报节点心跳。
//
// 接口：POST {ControlURL}/api/admin/nodes/{nodeId}/heartbeat
// 请求体：{activeSessions, capacity, status}；Token 非空时带 Authorization: Bearer。
// 未配置 ControlURL 时完全关闭；任何失败只记日志，不阻塞虚拟机池。
package control

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/zeromicro/go-zero/core/logx"
)

// Config 心跳上报配置。
type Config struct {
	// BaseURL 控制面地址，例如 http://10.0.0.5:8090；为空表示关闭。
	BaseURL string
	// NodeID 节点标识。
	NodeID string
	// Token 访问控制面的 Bearer Token，可为空。
	Token string
	// Interval 上报间隔，默认 10 秒。
	Interval time.Duration
	// ActiveSessions 当前占用路数。
	ActiveSessions func() int
	// Capacity 节点容量。
	Capacity func() int
	// Status 节点状态（online/degraded）。
	Status func() string
	// HTTPClient 可注入测试客户端。
	HTTPClient *http.Client
}

// heartbeatPayload 与控制面约定一致，不额外塞字段。
type heartbeatPayload struct {
	ActiveSessions int    `json:"activeSessions"`
	Capacity       int    `json:"capacity"`
	Status         string `json:"status"`
}

// Reporter 周期上报节点心跳。
type Reporter struct {
	cfg     Config
	client  *http.Client
	failing bool
}

// New 构造 Reporter；BaseURL/NodeID 会去空白和末尾斜杠。
func New(cfg Config) *Reporter {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Interval <= 0 {
		cfg.Interval = 10 * time.Second
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Reporter{cfg: cfg, client: client}
}

// Enabled 是否配置了控制面。
func (r *Reporter) Enabled() bool {
	return r != nil && r.cfg.BaseURL != ""
}

// Run 阻塞运行心跳循环，由调用方用 goroutine 启动；ctx 取消后退出。
func (r *Reporter) Run(ctx context.Context) {
	if !r.Enabled() {
		logx.Infof("未配置 ControlURL，节点心跳上报已关闭")
		return
	}
	logx.Infof("节点心跳上报已启动：%s（间隔 %s）", r.URL(), r.cfg.Interval)
	r.sendAndLog(ctx)
	ticker := time.NewTicker(r.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			logx.Infof("节点心跳上报已停止")
			return
		case <-ticker.C:
			r.sendAndLog(ctx)
		}
	}
}

func (r *Reporter) sendAndLog(ctx context.Context) {
	if err := r.sendOnce(ctx); err != nil {
		if ctx.Err() == nil {
			logx.Errorf("节点心跳上报失败（%s）：%v", r.URL(), err)
		}
		r.failing = true
		return
	}
	if r.failing {
		logx.Infof("节点心跳上报恢复：%s", r.URL())
		r.failing = false
	}
}

// sendOnce 立即上报一次；测试直接调用。
func (r *Reporter) sendOnce(ctx context.Context) error {
	if !r.Enabled() {
		return nil
	}
	payload := heartbeatPayload{Status: "online"}
	if r.cfg.ActiveSessions != nil {
		payload.ActiveSessions = r.cfg.ActiveSessions()
	}
	if r.cfg.Capacity != nil {
		payload.Capacity = r.cfg.Capacity()
	}
	if r.cfg.Status != nil && r.cfg.Status() != "" {
		payload.Status = r.cfg.Status()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化心跳失败：%w", err)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, r.URL(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("构造心跳请求失败：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if r.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.cfg.Token)
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return fmt.Errorf("请求控制面失败：%w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("控制面返回 HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// URL 返回完整心跳地址。
func (r *Reporter) URL() string {
	if r == nil || r.cfg.BaseURL == "" {
		return ""
	}
	return r.cfg.BaseURL + "/api/admin/nodes/" + url.PathEscape(r.cfg.NodeID) + "/heartbeat"
}
