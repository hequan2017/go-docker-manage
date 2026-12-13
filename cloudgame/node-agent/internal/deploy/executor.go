// Package deploy 轮询控制面部署任务并在本节点串行执行。
//
// 接口契约见 cloudgame/docs/pc-farm-api.md「节点代理接口」：
//
//	GET  {ControlURL}/api/node-agent/tasks          X-Node-Token: <节点令牌>
//	POST {ControlURL}/api/node-agent/tasks/{id}/result {status,progress,message}
//
// 执行语义（与 internal/pool 的部署方法对应）：
//
//	reset     所有 ready 实例软重置（guest 脚本），allocated 跳过，软重置失败转硬重置；
//	reinstall 销毁所有 ready 实例并按当前池配置重建，allocated 标记 drain，释放后销毁不复用；
//	update    同 reinstall，但只处理 task.imageId 对应的池；无匹配池直接 failed。
//
// 轮询失败按 5s → 10s → 20s → 30s 指数退避；空任务、任务执行完成都回到正常间隔。
// ctx 取消后停止轮询；正在执行的任务会尽量用独立超时回报 failed，便于管理员在后台重试。
package deploy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// tasksPath 领取任务的接口路径。
	tasksPath = "/api/node-agent/tasks"
	// resultPathPrefix 回报结果的接口前缀，拼接 {id}/result。
	resultPathPrefix = "/api/node-agent/tasks/"

	// 部署动作，与控制面 store.DeployAction* 一致。
	ActionReset     = "reset"
	ActionReinstall = "reinstall"
	ActionUpdate    = "update"

	// 部署任务终态，与控制面 store.DeploySuccess / DeployFailed 一致。
	StatusSuccess = "success"
	StatusFailed  = "failed"

	// messageMaxRunes 控制面 message 字段上限 255 字符。
	messageMaxRunes = 255

	// pollTimeout 单次轮询 HTTP 超时。
	pollTimeout = 10 * time.Second
	// reportTimeout 单次结果回报 HTTP 超时。
	reportTimeout = 10 * time.Second
	// reportAttempts 结果回报最大尝试次数；控制面要求任务处于 running 才能回报，重试窗口要短。
	reportAttempts = 3
)

// Pool 执行器依赖的池能力；生产实现是 *pool.Pool，测试可注入假实现。
type Pool interface {
	// SoftResetReady 对 ready 实例执行软重置，allocated 跳过，失败转硬重置。
	SoftResetReady(ctx context.Context, imageID string) (*pool.SoftResetResult, error)
	// RecycleReady 销毁 ready 实例并按池配置触发重建。
	RecycleReady(ctx context.Context, imageID string) (*pool.RecycleResult, error)
	// DrainAllocated 把 allocated 实例标记为释放后销毁。
	DrainAllocated(imageID string) (*pool.DrainResult, error)
	// Stats 返回池汇总，用于 update 匹配镜像对应的活动池。
	Stats() pool.Stats
}

// Config 部署任务执行器配置。
type Config struct {
	// BaseURL 控制面地址，例如 http://10.0.0.5:8090；为空表示关闭。
	BaseURL string
	// NodeID 节点标识；为纯数字时作为 query nodeId 带上（仅全局令牌回退模式需要），
	// 配置了独立节点令牌时控制面以令牌为准，忽略该参数。
	NodeID string
	// Token 节点独立令牌，请求头 X-Node-Token。
	Token string
	// Interval 空闲轮询间隔，默认 5 秒。
	Interval time.Duration
	// BackoffMin 轮询失败后的首次退避，默认 5 秒。
	BackoffMin time.Duration
	// BackoffMax 轮询失败退避上限，默认 30 秒。
	BackoffMax time.Duration
	// Pool 虚拟机池，不能为空。
	Pool Pool
	// HTTPClient 可注入测试客户端。
	HTTPClient *http.Client
}

// Executor 串行执行控制面部署任务；同一节点同一时间只处理一个任务。
type Executor struct {
	cfg    Config
	client *http.Client
}

// Task 控制面下发的部署任务视图，只使用执行所需字段。
type Task struct {
	ID        int64  `json:"id"`
	NodeID    int64  `json:"nodeId"`
	NodeName  string `json:"nodeName"`
	ImageID   int64  `json:"imageId"`
	ImageName string `json:"imageName"`
	Action    string `json:"action"`
	Status    string `json:"status"`
	Progress  int    `json:"progress"`
	Message   string `json:"message"`
}

// apiEnvelope 控制面统一响应 {code,msg,data}。
type apiEnvelope struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

// resultPayload 结果回报请求体。
type resultPayload struct {
	Status   string `json:"status"`
	Progress int    `json:"progress"`
	Message  string `json:"message"`
}

// New 构造执行器并补齐默认值；BaseURL/Token 为空时 Run 会记录日志后直接返回。
func New(cfg Config) *Executor {
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	cfg.NodeID = strings.TrimSpace(cfg.NodeID)
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Interval <= 0 {
		cfg.Interval = 5 * time.Second
	}
	if cfg.BackoffMin <= 0 {
		cfg.BackoffMin = 5 * time.Second
	}
	if cfg.BackoffMax <= 0 {
		cfg.BackoffMax = 30 * time.Second
	}
	if cfg.BackoffMax < cfg.BackoffMin {
		cfg.BackoffMax = cfg.BackoffMin
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &Executor{cfg: cfg, client: client}
}

// Enabled 是否具备轮询条件：ControlURL 与节点令牌都非空。
func (e *Executor) Enabled() bool {
	return e != nil && e.cfg.BaseURL != "" && e.cfg.Token != ""
}

// Run 阻塞运行轮询循环，由调用方用 goroutine 启动；ctx 取消后退出。
func (e *Executor) Run(ctx context.Context) {
	if e == nil || e.cfg.Pool == nil {
		logx.Errorf("部署任务执行器未配置虚拟机池，跳过轮询")
		return
	}
	if e.cfg.BaseURL == "" {
		logx.Infof("未配置 ControlURL，部署任务轮询已关闭")
		return
	}
	if e.cfg.Token == "" {
		logx.Errorf("已配置 ControlURL 但缺少节点 Token，部署任务轮询已关闭（控制面会返回 401）")
		return
	}
	logx.Infof("部署任务轮询已启动：%s（间隔 %s，退避 %s→%s）", e.tasksURL(), e.cfg.Interval, e.cfg.BackoffMin, e.cfg.BackoffMax)

	backoff := e.cfg.BackoffMin
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			logx.Infof("部署任务轮询已停止")
			return
		case <-timer.C:
		}

		task, err := e.pollOnce(ctx)
		wait := e.cfg.Interval
		switch {
		case err != nil:
			if ctx.Err() != nil {
				logx.Infof("部署任务轮询已停止")
				return
			}
			logx.Errorf("领取部署任务失败（%s）：%v；%s 后重试", e.tasksURL(), err, backoff)
			wait = backoff
			backoff *= 2
			if backoff > e.cfg.BackoffMax {
				backoff = e.cfg.BackoffMax
			}
		case task != nil:
			// 失败退避只在“领取失败”时生效；任务执行成功或失败都是正常业务结果。
			backoff = e.cfg.BackoffMin
			e.runTask(ctx, task)
			if ctx.Err() != nil {
				logx.Infof("部署任务轮询已停止")
				return
			}
		default:
			backoff = e.cfg.BackoffMin
		}
		timer.Reset(wait)
	}
}

// pollOnce 领取一条 pending 任务并置 running；没有任务返回 (nil, nil)。
func (e *Executor) pollOnce(ctx context.Context) (*Task, error) {
	reqCtx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, e.tasksURL(), nil)
	if err != nil {
		return nil, fmt.Errorf("构造领取任务请求失败：%w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Node-Token", e.cfg.Token)

	resp, err := e.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("请求控制面失败：%w", err)
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if readErr != nil {
		return nil, fmt.Errorf("读取控制面响应失败：%w", readErr)
	}
	var env apiEnvelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("控制面响应不是合法 JSON（HTTP %d）：%w", resp.StatusCode, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || env.Code != 0 {
		return nil, fmt.Errorf("控制面返回 HTTP %d（code=%d）：%s", resp.StatusCode, env.Code, strings.TrimSpace(env.Msg))
	}
	var data struct {
		Task *Task `json:"task"`
	}
	if len(env.Data) == 0 || string(env.Data) == "null" {
		return nil, nil
	}
	if err := json.Unmarshal(env.Data, &data); err != nil {
		return nil, fmt.Errorf("解析部署任务失败：%w", err)
	}
	if data.Task == nil || data.Task.ID <= 0 {
		return nil, nil
	}
	return data.Task, nil
}

// runTask 执行任务并回报终态；即使 ctx 已取消也会用独立超时尽量回报。
func (e *Executor) runTask(ctx context.Context, task *Task) {
	start := time.Now()
	status, progress, message := e.execute(ctx, task)
	logx.Infof("部署任务 %d（%s action=%s image=%s）执行结束：status=%s message=%s 耗时=%s",
		task.ID, task.NodeName, task.Action, taskImageName(task), status, message, time.Since(start).Round(time.Millisecond))

	reportCtx, cancel := context.WithTimeout(context.Background(), reportTimeout)
	defer cancel()
	if err := e.reportWithRetry(reportCtx, task.ID, status, progress, message); err != nil {
		logx.Errorf("部署任务 %d 结果回报失败：%v；任务可能停留在 running，请管理员检查后重试", task.ID, err)
		return
	}
	logx.Infof("部署任务 %d 已回报控制面：status=%s progress=%d", task.ID, status, progress)
}

// execute 执行单个任务并返回终态、进度与中文说明。
func (e *Executor) execute(ctx context.Context, task *Task) (string, int, string) {
	if ctx.Err() != nil {
		return StatusFailed, 0, "节点代理正在退出，任务未完成，请重试"
	}
	switch strings.ToLower(strings.TrimSpace(task.Action)) {
	case ActionReset:
		return e.executeReset(ctx)
	case ActionReinstall:
		return e.executeReinstall(ctx)
	case ActionUpdate:
		return e.executeUpdate(ctx, task)
	default:
		return StatusFailed, 0, fmt.Sprintf("不支持的部署动作：%s", strings.TrimSpace(task.Action))
	}
}

// executeReset 对所有 ready 实例软重置，allocated 跳过；软重置失败由池转硬重置。
func (e *Executor) executeReset(ctx context.Context) (string, int, string) {
	res, err := e.cfg.Pool.SoftResetReady(ctx, "")
	if err != nil {
		if ctx.Err() != nil {
			return StatusFailed, 0, "节点代理正在退出，reset 任务未完成，请重试"
		}
		return StatusFailed, 0, "reset 失败：" + err.Error()
	}
	summary := fmt.Sprintf("软重置 %d 台，软重置失败转硬重置 %d 台，allocated 跳过 %d 台", res.SoftReset, res.HardReset, res.SkippedAllocated)
	if res.Failed > 0 {
		return StatusFailed, 0, fmt.Sprintf("reset 失败：%d 台重置失败（%s）；%s",
			res.Failed, strings.Join(res.FailedVMs, ","), summary)
	}
	if ctx.Err() != nil {
		return StatusFailed, 0, "节点代理正在退出，reset 任务未完成，请重试"
	}
	return StatusSuccess, 100, "reset 完成：" + summary
}

// executeReinstall 销毁所有 ready 实例并按当前池配置重建，allocated 标记释放后销毁。
func (e *Executor) executeReinstall(ctx context.Context) (string, int, string) {
	drain, err := e.cfg.Pool.DrainAllocated("")
	if err != nil {
		if ctx.Err() != nil {
			return StatusFailed, 0, "节点代理正在退出，reinstall 任务未完成，请重试"
		}
		return StatusFailed, 0, "reinstall 失败：标记 allocated 实例失败：" + err.Error()
	}
	res, err := e.cfg.Pool.RecycleReady(ctx, "")
	if err != nil {
		if ctx.Err() != nil {
			return StatusFailed, 0, "节点代理正在退出，reinstall 任务未完成，请重试"
		}
		return StatusFailed, 0, "reinstall 失败：" + err.Error()
	}
	if res.Failed > 0 {
		return StatusFailed, 0, fmt.Sprintf("reinstall 失败：%d 台 ready 实例销毁失败（%s）；已销毁 %d 台，%d 台 allocated 已标记释放后销毁",
			res.Failed, strings.Join(res.FailedVMs, ","), res.Destroyed, drain.Marked)
	}
	if ctx.Err() != nil {
		return StatusFailed, 0, "节点代理正在退出，reinstall 任务未完成，请重试"
	}
	return StatusSuccess, 100, fmt.Sprintf("reinstall 完成：销毁 %d 台 ready，%d 台 allocated 已标记释放后销毁，已按池配置触发重建 %d 台",
		res.Destroyed, drain.Marked, res.Rebuilding)
}

// executeUpdate 只重建 task.imageId 对应的池；无匹配池直接 failed。
func (e *Executor) executeUpdate(ctx context.Context, task *Task) (string, int, string) {
	image, ok := matchPoolImage(e.cfg.Pool.Stats(), task)
	if !ok {
		return StatusFailed, 0, fmt.Sprintf("update 失败：节点没有与镜像 %s 匹配的活动预热池，请检查 Pools 配置", taskImageName(task))
	}
	drain, err := e.cfg.Pool.DrainAllocated(image)
	if err != nil {
		if ctx.Err() != nil {
			return StatusFailed, 0, "节点代理正在退出，update 任务未完成，请重试"
		}
		return StatusFailed, 0, "update 失败：标记 allocated 实例失败：" + err.Error()
	}
	res, err := e.cfg.Pool.RecycleReady(ctx, image)
	if err != nil {
		if ctx.Err() != nil {
			return StatusFailed, 0, "节点代理正在退出，update 任务未完成，请重试"
		}
		return StatusFailed, 0, "update 失败：" + err.Error()
	}
	if res.Failed > 0 {
		return StatusFailed, 0, fmt.Sprintf("update 失败：镜像 %s 有 %d 台 ready 实例销毁失败（%s）；已销毁 %d 台，%d 台 allocated 已标记释放后销毁",
			image, res.Failed, strings.Join(res.FailedVMs, ","), res.Destroyed, drain.Marked)
	}
	if ctx.Err() != nil {
		return StatusFailed, 0, "节点代理正在退出，update 任务未完成，请重试"
	}
	return StatusSuccess, 100, fmt.Sprintf("update 完成：镜像 %s 销毁 %d 台 ready，%d 台 allocated 已标记释放后销毁，已按池配置触发重建 %d 台",
		image, res.Destroyed, drain.Marked, res.Rebuilding)
}

// matchPoolImage 把控制面镜像映射到节点活动池：
// 优先匹配 task.imageName 与 Pools[].ImageID（推荐配置方式），
// 其次匹配数字 task.imageId 的字符串形式（节点用控制面镜像主键配置池时）。
// draining 池不参与匹配（无 VM 的已配置池仍会出现在 Stats.Pools 中）。
func matchPoolImage(stats pool.Stats, task *Task) (string, bool) {
	name := strings.TrimSpace(task.ImageName)
	if name != "" {
		for _, ps := range stats.Pools {
			if ps.Draining {
				continue
			}
			if strings.EqualFold(strings.TrimSpace(ps.ImageID), name) {
				return ps.ImageID, true
			}
		}
	}
	if task.ImageID > 0 {
		id := strconv.FormatInt(task.ImageID, 10)
		for _, ps := range stats.Pools {
			if ps.Draining {
				continue
			}
			if strings.TrimSpace(ps.ImageID) == id {
				return ps.ImageID, true
			}
		}
	}
	return "", false
}

// taskImageName 任务镜像的可读标识：优先 name，缺失时退回 imageId。
func taskImageName(task *Task) string {
	if name := strings.TrimSpace(task.ImageName); name != "" {
		return name
	}
	if task.ImageID > 0 {
		return fmt.Sprintf("imageId=%d", task.ImageID)
	}
	return "未知镜像"
}

// tasksURL 领取任务地址；NodeID 为纯正整数时附带 query nodeId（全局令牌回退模式需要）。
func (e *Executor) tasksURL() string {
	u := e.cfg.BaseURL + tasksPath
	if id, err := strconv.ParseInt(e.cfg.NodeID, 10, 64); err == nil && id > 0 {
		u += "?nodeId=" + strconv.FormatInt(id, 10)
	}
	return u
}

// report 回报任务终态；成功固定 progress=100 由调用方保证。
func (e *Executor) report(ctx context.Context, taskID int64, status string, progress int, message string) error {
	payload := resultPayload{Status: status, Progress: progress, Message: truncateRunes(strings.TrimSpace(message), messageMaxRunes)}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化任务结果失败：%w", err)
	}
	url := fmt.Sprintf("%s%s%d/result", e.cfg.BaseURL, resultPathPrefix, taskID)
	reqCtx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("构造结果回报请求失败：%w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Node-Token", e.cfg.Token)

	resp, err := e.client.Do(req)
	if err != nil {
		return fmt.Errorf("请求控制面失败：%w", err)
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if readErr != nil {
		return fmt.Errorf("读取控制面响应失败：%w", readErr)
	}
	var env apiEnvelope
	_ = json.Unmarshal(respBody, &env)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || env.Code != 0 {
		return fmt.Errorf("控制面返回 HTTP %d（code=%d）：%s", resp.StatusCode, env.Code, strings.TrimSpace(env.Msg))
	}
	return nil
}

// reportWithRetry 短重试回报结果；控制面只接受 running 任务回报，重试窗口不宜过长。
func (e *Executor) reportWithRetry(ctx context.Context, taskID int64, status string, progress int, message string) error {
	var lastErr error
	for attempt := 0; attempt < reportAttempts; attempt++ {
		if err := e.report(ctx, taskID, status, progress, message); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if attempt == reportAttempts-1 {
			break
		}
		wait := time.Duration(attempt+1) * time.Second
		select {
		case <-ctx.Done():
			return lastErr
		case <-time.After(wait):
		}
	}
	return lastErr
}

// truncateRunes 按字符截断，避免中文被截成半个字（与控制面 message 上限一致）。
func truncateRunes(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max])
}
