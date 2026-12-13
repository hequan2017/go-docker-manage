// Package api 实现 node-agent 的 HTTP 管理接口。
//
// 接口映射见 cloudgame/docs/node-runtime.md §10：
//
//	GET    /healthz
//	GET    /api/pool
//	GET    /api/vms
//	POST   /api/vms                 分配（池空返回 202 + 排队信息）
//	POST   /api/vms/release-by-session 按会话号兜底释放（分配超时/502 时控制面拿不到 vmName）
//	POST   /api/vms/{name}/launch   在已分配的 VM 内启动 cg-agent
//	POST   /api/vms/{name}/release  释放（默认软重置，reset=false 丢弃重建）
//	POST   /api/vms/{name}/reset    重置（?hard=1）
//	DELETE /api/vms/{name}          销毁（?deleteDisk=true）
//	POST   /api/pool/replenish      手动补池
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/hyperv"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
	"github.com/zeromicro/go-zero/core/logx"
)

// AgentLauncher 在 guest 内启动 cg-agent；hyperv.Client 实现该接口。
type AgentLauncher = hyperv.AgentLauncher

// Option 构造 Server 的可选依赖，便于测试注入假 launcher。
type Option func(*Server)

// WithAgentLauncher 注入 guest agent 启动后端。
func WithAgentLauncher(launcher hyperv.AgentLauncher) Option {
	return func(s *Server) { s.launcher = launcher }
}

// Server node-agent HTTP 服务。
type Server struct {
	cfg       config.Config
	pool      *pool.Pool
	startedAt time.Time
	opTimeout time.Duration

	// launcher 在 guest 内启动 cg-agent；未注入时 launch 接口返回 500。
	launcher AgentLauncher
	// launchTimeout 单次 launch 的超时，来自 LaunchTimeoutSeconds。
	launchTimeout time.Duration
	// launchMu/launchGates 按虚拟机串行化 launch，避免并发重复拉起进程。
	// gate 采用引用计数，最后一个使用者释放后从 map 删除，避免虚拟机删除后 map 无限增长。
	launchMu    sync.Mutex
	launchGates map[string]*launchGate
}

// launchGate 单台虚拟机的 launch 互斥锁 + 引用计数。
type launchGate struct {
	mu   sync.Mutex
	refs int
}

// New 构造 HTTP 服务。
func New(cfg config.Config, p *pool.Pool, opTimeout time.Duration, opts ...Option) *Server {
	if opTimeout <= 0 {
		opTimeout = time.Duration(cfg.CommandTimeoutSeconds) * time.Second
	}
	launchTimeout := time.Duration(cfg.LaunchTimeoutSeconds) * time.Second
	if launchTimeout <= 0 {
		launchTimeout = 15 * time.Second
	}
	s := &Server{
		cfg:           cfg,
		pool:          p,
		startedAt:     time.Now(),
		opTimeout:     opTimeout,
		launchTimeout: launchTimeout,
		launchGates:   make(map[string]*launchGate),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Handler 组装路由、共享令牌、日志与 panic 恢复。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/pool", s.handlePool)
	mux.HandleFunc("GET /api/vms", s.handleListVMs)
	mux.HandleFunc("POST /api/vms", s.handleAllocate)
	mux.HandleFunc("POST /api/vms/release-by-session", s.handleReleaseBySession)
	mux.HandleFunc("POST /api/vms/{name}/launch", s.handleLaunch)
	mux.HandleFunc("POST /api/vms/{name}/release", s.handleRelease)
	mux.HandleFunc("POST /api/vms/{name}/reset", s.handleReset)
	mux.HandleFunc("DELETE /api/vms/{name}", s.handleDelete)
	mux.HandleFunc("POST /api/pool/replenish", s.handleReplenish)
	mux.HandleFunc("GET /", s.handleRoot)

	var handler http.Handler = mux
	if s.cfg.APIToken != "" {
		handler = s.requireToken(handler)
	}
	return s.withLog(s.withRecover(handler))
}

// handleRoot 返回服务简介；未注册路径统一 JSON 404。
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeErr(w, CodeNotFound, "接口不存在: "+r.URL.Path)
		return
	}
	writeOK(w, map[string]any{
		"name":     s.cfg.Name,
		"nodeId":   s.cfg.NodeID,
		"nodeName": s.cfg.NodeName,
		"health":   "/healthz",
		"docs":     "cloudgame/node-agent/README.md",
	})
}

// poolView 池接口响应：Stats 字段平铺，另带 nodeName/uptime。
type poolView struct {
	NodeName      string `json:"nodeName"`
	UptimeSeconds int64  `json:"uptimeSeconds"`
	pool.Stats
}

func (s *Server) view() poolView {
	return poolView{
		NodeName:      s.cfg.NodeName,
		UptimeSeconds: int64(time.Since(s.startedAt).Seconds()),
		Stats:         s.pool.Stats(),
	}
}

// handleHealth 进程/池健康检查；degraded 时仍返回 200，由 status 字段区分。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	stats := s.pool.Stats()
	status := "ok"
	if stats.Degraded {
		status = "degraded"
	}
	writeOK(w, map[string]any{
		"status":        status,
		"name":          s.cfg.Name,
		"nodeId":        s.cfg.NodeID,
		"nodeName":      s.cfg.NodeName,
		"version":       "v1",
		"uptimeSeconds": int64(time.Since(s.startedAt).Seconds()),
		"ready":         stats.Ready,
		"allocated":     stats.Allocated,
		"capacity":      stats.Capacity,
		"degraded":      stats.Degraded,
		"time":          time.Now(),
	})
}

func (s *Server) handlePool(w http.ResponseWriter, r *http.Request) {
	writeOK(w, s.view())
}

func (s *Server) handleListVMs(w http.ResponseWriter, r *http.Request) {
	items := s.pool.List()
	writeOK(w, map[string]any{
		"items": items,
		"total": len(items),
		"pool":  s.pool.Stats(),
	})
}

type allocateRequest struct {
	SessionID string `json:"sessionId"`
	ImageID   string `json:"imageId"`
	Image     string `json:"image"`
	GameID    string `json:"gameId"`
}

func (s *Server) handleAllocate(w http.ResponseWriter, r *http.Request) {
	var req allocateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		respondError(w, errBadRequest("解析分配请求失败：%v", err))
		return
	}
	req.SessionID = strings.TrimSpace(req.SessionID)
	if req.SessionID == "" {
		respondError(w, errBadRequest("sessionId 不能为空"))
		return
	}
	imageID := firstNonEmpty(req.ImageID, req.Image, s.cfg.ImageID)
	gameID := firstNonEmpty(req.GameID, s.cfg.GameID)
	ctx, cancel := s.detachedContext(r, 30*time.Second)
	defer cancel()
	alloc, err := s.pool.Allocate(ctx, req.SessionID, imageID, gameID)
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	data := map[string]any{
		"vm":         alloc.VM,
		"vmName":     alloc.VM.Name,
		"sessionId":  req.SessionID,
		"reused":     alloc.Reused,
		"queued":     alloc.Queued,
		"guestHost":  alloc.GuestHost,
		"resetCount": alloc.VM.Resets,
		"elapsedMs":  alloc.Elapsed.Milliseconds(),
		"pool":       s.pool.Stats(),
	}
	if alloc.EstimatedReadySeconds > 0 {
		data["estimatedReadySeconds"] = alloc.EstimatedReadySeconds
	}
	if alloc.Queued {
		writeAccepted(w, data)
		return
	}
	writeOK(w, data)
}

// launchRequest POST /api/vms/{name}/launch 请求体，字段见 cloudgame/docs/integration.md §2。
type launchRequest struct {
	// SessionNo 会话号，作为 cg-agent 的 --session，并用于幂等判断。
	SessionNo string `json:"sessionNo"`
	// SignalingURL 信令地址（ws:// 或 wss://）。
	SignalingURL string `json:"signalingUrl"`
	// Token 会话级 agent 令牌。
	Token string `json:"token"`
	// Width/Height 编码分辨率，缺省 1920x1080。
	Width  int `json:"width"`
	Height int `json:"height"`
	// FPS 目标帧率，缺省 60。
	FPS int `json:"fps"`
	// BitrateKbps 目标码率（kbps），缺省 15000。
	BitrateKbps int `json:"bitrateKbps"`
	// GameID 游戏标识，仅用于日志（cg-agent 不接收 --game）。
	GameID string `json:"gameId"`
	// Force true 表示先结束 guest 内已有 cg-agent 再启动。
	Force bool `json:"force"`
}

// handleLaunch 在已分配的虚拟机内通过 PowerShell Direct 启动 cg-agent。
//
// 幂等由 guest 内进程命令行判断：同一 sessionNo 已在运行返回 already=true；
// force=true 时先 Stop-Process 再启动。VM 不存在返回 404，未分配返回 409，
// guest 凭据缺失返回 412。
func (s *Server) handleLaunch(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		respondError(w, errBadRequest("虚拟机名不能为空"))
		return
	}
	var req launchRequest
	if err := decodeJSON(w, r, &req); err != nil {
		respondError(w, errBadRequest("解析 launch 请求失败：%v", err))
		return
	}
	if err := normalizeLaunchRequest(&req); err != nil {
		respondError(w, err)
		return
	}

	vm, ok := s.pool.Get(name)
	if !ok {
		respondError(w, errNotFound("虚拟机不存在：%s", name))
		return
	}
	if vm.State != pool.StateAllocated {
		respondError(w, errConflict(CodeConflict, "虚拟机 %s 当前状态为 %s，未分配给会话，不能启动 cg-agent", name, vm.State))
		return
	}
	if s.launcher == nil {
		respondError(w, errInternal("未配置 guest agent 启动后端（hyperv.Client）"))
		return
	}
	guestUser, guestPassword, err := s.cfg.GuestCredential()
	if err != nil {
		respondError(w, errInternal("读取 guest 凭据失败：%v", err))
		return
	}
	if guestUser == "" || guestPassword == "" {
		respondError(w, errPreconditionFailed("未配置 guest 凭据：请设置 GuestCredentialFile 或 GuestUser/GuestPassword 后重试"))
		return
	}

	// 同一台 VM 的 launch 串行执行，避免并发请求各拉起一个进程；
	// 是否重复由 guest 内的进程命令行检测兜底（进程可能在上次请求超时后才起来）。
	gate := s.acquireLaunchGate(name)
	gate.mu.Lock()
	defer func() {
		gate.mu.Unlock()
		s.releaseLaunchGate(name, gate)
	}()

	// 等待锁期间虚拟机可能已被释放/重置：以加锁后的快照为准，避免向已回收实例拉起进程。
	vm, ok = s.pool.Get(name)
	if !ok {
		respondError(w, errNotFound("虚拟机不存在：%s", name))
		return
	}
	if vm.State != pool.StateAllocated {
		respondError(w, errConflict(CodeConflict, "虚拟机 %s 当前状态为 %s，未分配给会话，不能启动 cg-agent", name, vm.State))
		return
	}
	if vm.SessionID != "" && vm.SessionID != req.SessionNo {
		// 控制面分配的 sessionId 与 launch 的 sessionNo 一致；不一致通常意味着请求串了会话，只记日志便于排查。
		logx.Errorf("launch 会话不一致：虚拟机 %s 绑定会话 %s，请求 sessionNo=%s", name, vm.SessionID, req.SessionNo)
	}

	ctx, cancel := s.detachedContext(r, s.launchTimeout)
	defer cancel()
	result, err := s.launcher.LaunchAgent(ctx, hyperv.LaunchRequest{
		VMName:        name,
		AgentExe:      s.cfg.AgentExe,
		SessionNo:     req.SessionNo,
		SignalingURL:  req.SignalingURL,
		Token:         req.Token,
		Width:         req.Width,
		Height:        req.Height,
		FPS:           req.FPS,
		BitrateKbps:   req.BitrateKbps,
		Force:         req.Force,
		GuestUser:     guestUser,
		GuestPassword: guestPassword,
	})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			respondError(w, errGatewayTimeout("在虚拟机 %s 内启动 cg-agent 超时（%s）：%v", name, s.launchTimeout, err))
			return
		}
		logx.Errorf("在虚拟机 %s 内启动 cg-agent 失败：%v", name, err)
		respondError(w, errInternal("在虚拟机 %s 内启动 cg-agent 失败：%v", name, err))
		return
	}
	logx.Infof("已在虚拟机 %s 内启动 cg-agent：session=%s game=%s pid=%d already=%v force=%v",
		name, req.SessionNo, req.GameID, result.PID, result.Already, req.Force)
	writeOK(w, map[string]any{
		"ok":        true,
		"vmName":    name,
		"sessionNo": req.SessionNo,
		"pid":       result.PID,
		"already":   result.Already,
	})
}

// normalizeLaunchRequest 校验并补齐 launch 参数；错误码统一为 400。
func normalizeLaunchRequest(req *launchRequest) error {
	req.SessionNo = strings.TrimSpace(req.SessionNo)
	req.SignalingURL = strings.TrimSpace(req.SignalingURL)
	req.Token = strings.TrimSpace(req.Token)
	req.GameID = strings.TrimSpace(req.GameID)

	if req.SessionNo == "" {
		return errBadRequest("sessionNo 不能为空")
	}
	if len(req.SessionNo) > 128 || hasUnsafeLaunchArg(req.SessionNo) {
		return errBadRequest("sessionNo 非法：长度不能超过 128，且不能包含空白、引号或控制字符")
	}
	if req.SignalingURL == "" {
		return errBadRequest("signalingUrl 不能为空")
	}
	if len(req.SignalingURL) > 4096 || hasUnsafeLaunchArg(req.SignalingURL) {
		return errBadRequest("signalingUrl 非法：长度不能超过 4096，且不能包含空白、引号或控制字符")
	}
	u, err := url.Parse(req.SignalingURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return errBadRequest("signalingUrl 必须是 ws:// 或 wss:// 地址，当前为 %q", req.SignalingURL)
	}
	if req.Token == "" {
		return errBadRequest("token 不能为空")
	}
	if len(req.Token) > 8192 || hasUnsafeLaunchArg(req.Token) {
		return errBadRequest("token 非法：长度不能超过 8192，且不能包含空白、引号或控制字符")
	}
	if len(req.GameID) > 64 || strings.ContainsAny(req.GameID, "\r\n\x00") {
		return errBadRequest("gameId 非法：长度不能超过 64，且不能包含换行或空字符")
	}

	if req.Width == 0 {
		req.Width = 1920
	}
	if req.Height == 0 {
		req.Height = 1080
	}
	if req.FPS == 0 {
		req.FPS = 60
	}
	if req.BitrateKbps == 0 {
		req.BitrateKbps = 15000
	}
	if req.Width < 2 || req.Width > 16384 || req.Width%2 != 0 {
		return errBadRequest("width 必须是 2-16384 之间的偶数，当前为 %d", req.Width)
	}
	if req.Height < 2 || req.Height > 16384 || req.Height%2 != 0 {
		return errBadRequest("height 必须是 2-16384 之间的偶数，当前为 %d", req.Height)
	}
	if req.FPS < 1 || req.FPS > 240 {
		return errBadRequest("fps 必须在 1-240 之间，当前为 %d", req.FPS)
	}
	if req.BitrateKbps < 500 || req.BitrateKbps > 200000 {
		return errBadRequest("bitrateKbps 必须在 500-200000 之间，当前为 %d", req.BitrateKbps)
	}
	return nil
}

// hasUnsafeLaunchArg 拒绝会破坏 PowerShell 单引号字符串或进程命令行的字符。
// Start-Process 用空格拼接 -ArgumentList 且不会自动加引号，所以值里不能有空白。
func hasUnsafeLaunchArg(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || r == '"' || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

// acquireLaunchGate 返回虚拟机对应的互斥锁并增加引用计数。
func (s *Server) acquireLaunchGate(name string) *launchGate {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	if s.launchGates == nil {
		s.launchGates = make(map[string]*launchGate)
	}
	gate, ok := s.launchGates[name]
	if !ok {
		gate = &launchGate{}
		s.launchGates[name] = gate
	}
	gate.refs++
	return gate
}

// releaseLaunchGate 减少引用计数；最后一个使用者离开后删除条目。
func (s *Server) releaseLaunchGate(name string, gate *launchGate) {
	s.launchMu.Lock()
	defer s.launchMu.Unlock()
	gate.refs--
	if gate.refs <= 0 {
		if cur, ok := s.launchGates[name]; ok && cur == gate {
			delete(s.launchGates, name)
		}
	}
}

type releaseRequest struct {
	// Reset 缺省 true：软重置回池；false 表示丢弃重建。
	Reset *bool `json:"reset"`
	// SessionID 可选：期望释放的会话标识；非空时节点校验归属，避免延迟/重复请求误伤已复用该实例的新会话。
	SessionID string `json:"sessionId"`
}

func (s *Server) handleRelease(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		respondError(w, errBadRequest("虚拟机名不能为空"))
		return
	}
	reset := true
	var req releaseRequest
	provided, err := decodeOptionalJSON(w, r, &req)
	if err != nil {
		respondError(w, errBadRequest("解析释放请求失败：%v", err))
		return
	}
	if provided && req.Reset != nil {
		reset = *req.Reset
	}
	ctx, cancel := s.detachedContext(r, s.opTimeout)
	defer cancel()
	var result *pool.ReleaseResult
	if expected := strings.TrimSpace(req.SessionID); expected != "" {
		result, err = s.pool.ReleaseSession(ctx, name, reset, expected)
	} else {
		result, err = s.pool.Release(ctx, name, reset)
	}
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	data := map[string]any{
		"vm":        result.VM,
		"action":    result.Action,
		"accepted":  result.Accepted,
		"elapsedMs": result.Elapsed.Milliseconds(),
		"pool":      s.pool.Stats(),
	}
	if result.Warning != "" {
		data["warning"] = result.Warning
	}
	if result.Accepted {
		writeAccepted(w, data)
		return
	}
	writeOK(w, data)
}

// releaseBySessionRequest POST /api/vms/release-by-session 请求体。
type releaseBySessionRequest struct {
	// SessionID 控制面分配 VM 时使用的会话号（VM.SessionID）。
	SessionID string `json:"sessionId"`
	// Reset 缺省 true：软重置回池；false 表示丢弃重建。
	Reset *bool `json:"reset"`
}

// handleReleaseBySession 按会话号释放虚拟机，供控制面在分配请求超时/5xx 时兜底回收。
//
// 控制面此时没有 vmName，只能凭 sessionNo 查找；节点按 VM.SessionID 定位实例。
// 幂等：找不到返回 404；已 ready 返回 200 + action=noop；重置中返回 202 + reset_in_progress。
func (s *Server) handleReleaseBySession(w http.ResponseWriter, r *http.Request) {
	var req releaseBySessionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		respondError(w, errBadRequest("解析按会话释放请求失败：%v", err))
		return
	}
	req.SessionID = strings.TrimSpace(req.SessionID)
	reset := true
	if req.Reset != nil {
		reset = *req.Reset
	}
	ctx, cancel := s.detachedContext(r, s.opTimeout)
	defer cancel()
	result, err := s.pool.ReleaseBySession(ctx, req.SessionID, reset)
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	data := map[string]any{
		"sessionId": req.SessionID,
		"vmName":    result.VM.Name,
		"vm":        result.VM,
		"action":    result.Action,
		"accepted":  result.Accepted,
		// noop 表示实例已回池或已被其他会话复用，本次没有改变状态，控制面无需重试。
		"released":  result.Action != "noop",
		"elapsedMs": result.Elapsed.Milliseconds(),
		"pool":      s.pool.Stats(),
	}
	if result.Warning != "" {
		data["warning"] = result.Warning
	}
	if result.Accepted {
		writeAccepted(w, data)
		return
	}
	writeOK(w, data)
}

func (s *Server) handleReset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	hard := false
	if raw := r.URL.Query().Get("hard"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			respondError(w, errBadRequest("hard 参数必须是 true/false/1/0，当前为 %q", raw))
			return
		}
		hard = parsed
	}
	ctx, cancel := s.detachedContext(r, s.opTimeout)
	defer cancel()
	result, err := s.pool.Reset(ctx, name, hard)
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	data := map[string]any{
		"vm":        result.VM,
		"action":    result.Action,
		"accepted":  result.Accepted,
		"elapsedMs": result.Elapsed.Milliseconds(),
		"pool":      s.pool.Stats(),
	}
	if result.Warning != "" {
		data["warning"] = result.Warning
	}
	if result.Accepted {
		writeAccepted(w, data)
		return
	}
	writeOK(w, data)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	deleteDisk := true
	if raw := r.URL.Query().Get("deleteDisk"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			respondError(w, errBadRequest("deleteDisk 参数必须是 true/false/1/0，当前为 %q", raw))
			return
		}
		deleteDisk = parsed
	}
	ctx, cancel := s.detachedContext(r, s.opTimeout)
	defer cancel()
	result, err := s.pool.Delete(ctx, name, deleteDisk)
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	writeOK(w, map[string]any{
		"vmName":     result.Name,
		"deleteDisk": result.DeleteDisk,
		"elapsedMs":  result.Elapsed.Milliseconds(),
		"pool":       s.pool.Stats(),
	})
}

type replenishRequest struct {
	Count int `json:"count"`
}

func (s *Server) handleReplenish(w http.ResponseWriter, r *http.Request) {
	var req replenishRequest
	if r.ContentLength != 0 {
		if _, err := decodeOptionalJSON(w, r, &req); err != nil {
			respondError(w, errBadRequest("解析补池请求失败：%v", err))
			return
		}
	}
	if req.Count < 0 {
		respondError(w, errBadRequest("count 不能为负数"))
		return
	}
	ctx, cancel := s.detachedContext(r, 30*time.Second)
	defer cancel()
	result, err := s.pool.Replenish(ctx, req.Count)
	if err != nil {
		respondError(w, mapPoolError(err))
		return
	}
	writeAccepted(w, map[string]any{
		"requested":       result.Requested,
		"started":         result.Started,
		"capacityLimited": result.CapacityLimited,
		"pool":            s.pool.Stats(),
	})
}

func (s *Server) detachedContext(r *http.Request, timeout time.Duration) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(r.Context())
	return context.WithTimeout(base, timeout)
}

// decodeJSON 限制 1MB，并拒绝多余 JSON 内容。
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("请求体包含多余内容")
	}
	return nil
}

// decodeOptionalJSON 允许请求体为空（用于 release 默认 reset=true）。
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) (bool, error) {
	if r.ContentLength == 0 {
		return false, nil
	}
	err := decodeJSON(w, r, dst)
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// mapPoolError 把 pool 的哨兵错误映射成 HTTP 业务错误码。
func mapPoolError(err error) error {
	switch {
	case errors.Is(err, pool.ErrVMNotFound):
		return errNotFound("%s", err.Error())
	case errors.Is(err, pool.ErrPoolFull):
		return errConflict(CodePoolFull, "%s", err.Error())
	case errors.Is(err, pool.ErrPoolNotConfigured):
		return errConflict(CodePoolNotConfigured, "%s", err.Error())
	case errors.Is(err, pool.ErrVMBusy):
		return errConflict(CodeVMBusy, "%s", err.Error())
	case errors.Is(err, pool.ErrSessionMismatch):
		return errConflict(CodeConflict, "%s", err.Error())
	case errors.Is(err, pool.ErrInvalidArgument):
		return errBadRequest("%s", err.Error())
	default:
		return err
	}
}

func (s *Server) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if token == "" {
			token = strings.TrimSpace(r.Header.Get("X-Node-Token"))
		}
		// 先做 SHA-256 摘要再常量时间比较，避免按长度提前返回泄露令牌长度。
		got := sha256.Sum256([]byte(token))
		want := sha256.Sum256([]byte(s.cfg.APIToken))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			writeErr(w, CodeUnauthorized, "缺少或错误的共享令牌")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) withLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		logx.Infof("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Millisecond))
	})
}

func (s *Server) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logx.Errorf("接口 panic: %v\n%s", rec, debug.Stack())
				writeErr(w, CodeInternal, "服务器内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// 保证 mapPoolError 的 default 分支总是返回 apiError 之外的原始错误时也能正确 500。
var _ = fmt.Sprintf
