// Command fake-node-agent 是开发用的假 node-agent：不依赖 Windows/Hyper-V，
// 用内存池模拟“分配 VM → launch → running → release”的完整链路，便于在 macOS
// 上联调控制面。接口与 cloudgame/node-agent 保持一致，详见 README.md。
package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
)

// 业务错误码与 cloudgame/node-agent/internal/api/response.go 保持一致。
const (
	codeOK           = 0
	codeBadRequest   = 40000
	codeUnauthorized = 40100
	codeNotFound     = 40400
	codeConflict     = 40900
	codePoolFull     = 40902
	codeVMBusy       = 40904
	codeInternal     = 50000

	stateReady     = "ready"
	stateAllocated = "allocated"
	stateCreating  = "creating"
	stateResetting = "resetting"
	stateFailed    = "failed"

	cpuPerVM      = 8
	memoryMBPerVM = 16384
)

// config 是命令行参数。
type config struct {
	addr           string
	token          string
	nodeID         string
	nodeName       string
	imageID        string
	gameID         string
	prefix         string
	prewarm        int
	maxVMs         int
	queue          bool
	queueMinSecond int
	queueMaxSecond int
}

// normalize 校验并补齐默认值；参数错误直接拒绝启动。
func (c *config) normalize() error {
	c.addr = strings.TrimSpace(c.addr)
	if c.addr == "" {
		return errors.New("addr 不能为空")
	}
	c.token = strings.TrimSpace(c.token)
	c.nodeID = strings.TrimSpace(c.nodeID)
	if c.nodeID == "" {
		c.nodeID = "fake-node-1"
	}
	c.nodeName = strings.TrimSpace(c.nodeName)
	if c.nodeName == "" {
		c.nodeName = c.nodeID
	}
	c.imageID = strings.TrimSpace(c.imageID)
	if c.imageID == "" {
		c.imageID = "win11-base"
	}
	c.gameID = strings.TrimSpace(c.gameID)
	if c.gameID == "" {
		c.gameID = "default"
	}
	c.prefix = strings.TrimSpace(c.prefix)
	if c.prefix == "" {
		c.prefix = "cg"
	}
	if !validID(c.imageID) {
		return fmt.Errorf("image-id 非法：%q（只允许字母/数字/-/_/.，最长 64）", c.imageID)
	}
	if !validID(c.gameID) {
		return fmt.Errorf("game-id 非法：%q（只允许字母/数字/-/_/.，最长 64）", c.gameID)
	}
	if !validID(c.prefix) {
		return fmt.Errorf("prefix 非法：%q（只允许字母/数字/-/_/.，最长 64）", c.prefix)
	}
	if c.maxVMs < 1 {
		return errors.New("max 必须大于 0")
	}
	if c.prewarm < 0 || c.prewarm > c.maxVMs {
		return fmt.Errorf("prewarm 必须在 0-%d 之间", c.maxVMs)
	}
	if c.queueMinSecond < 1 {
		return errors.New("queue-min 必须大于 0 秒")
	}
	if c.queueMaxSecond < c.queueMinSecond {
		return errors.New("queue-max 不能小于 queue-min")
	}
	if c.queueMaxSecond > 120 {
		return errors.New("queue-max 不能超过 120 秒")
	}
	return nil
}

// server 是内存假节点：状态只在进程内保存，重启后清零。
type server struct {
	cfg       config
	startedAt time.Time

	mu  sync.Mutex
	vms map[string]*vm
	seq uint64
}

// vm 字段与 node-agent 的 pool.VM JSON 对齐；Launch 是 fake 额外提供的观测字段，
// 控制面会忽略未知字段。
type vm struct {
	Name        string        `json:"vmName"`
	ImageID     string        `json:"imageId"`
	GameID      string        `json:"gameId"`
	State       string        `json:"state"`
	DiffPath    string        `json:"diffPath"`
	CreatedAt   time.Time     `json:"createdAt"`
	AllocatedAt *time.Time    `json:"allocatedAt,omitempty"`
	ReadyAt     *time.Time    `json:"readyAt,omitempty"`
	ResetAt     *time.Time    `json:"resetAt,omitempty"`
	SessionID   string        `json:"sessionId,omitempty"`
	Draining    bool          `json:"draining,omitempty"`
	Resets      int           `json:"resets"`
	Failures    int           `json:"failures"`
	LastError   string        `json:"lastError,omitempty"`
	CPUs        int           `json:"cpus,omitempty"`
	MemoryMB    int           `json:"memoryMB,omitempty"`
	Launch      *launchRecord `json:"launch,omitempty"`

	// readyDeadline 只在 -queue 的 creating 阶段使用，不参与 JSON。
	readyDeadline time.Time
}

// launchRecord 记录最近一次 launch 的参数；Token 只留在内存，不通过接口返回。
type launchRecord struct {
	SessionNo    string    `json:"sessionNo"`
	SignalingURL string    `json:"signalingUrl"`
	Token        string    `json:"-"`
	Width        int       `json:"width"`
	Height       int       `json:"height"`
	FPS          int       `json:"fps"`
	BitrateKbps  int       `json:"bitrateKbps"`
	GameID       string    `json:"gameId"`
	PID          int       `json:"pid"`
	StartedAt    time.Time `json:"startedAt"`
}

// poolSummary 与 node-agent 的 pool.PoolSummary 对齐。
type poolSummary struct {
	ImageID      string `json:"imageId"`
	GameID       string `json:"gameId"`
	PrewarmCount int    `json:"prewarmCount"`
	Ready        int    `json:"ready"`
	Allocated    int    `json:"allocated"`
	Creating     int    `json:"creating"`
	Resetting    int    `json:"resetting"`
	Failed       int    `json:"failed"`
	Draining     bool   `json:"draining"`
}

// poolStats 与 node-agent 的 pool.Stats 对齐。
type poolStats struct {
	NodeID              string        `json:"nodeId"`
	Ready               int           `json:"ready"`
	Allocated           int           `json:"allocated"`
	Creating            int           `json:"creating"`
	Resetting           int           `json:"resetting"`
	Failed              int           `json:"failed"`
	Total               int           `json:"total"`
	Capacity            int           `json:"capacity"`
	PrewarmTarget       int           `json:"prewarmTarget"`
	DrainingPools       int           `json:"drainingPools"`
	Degraded            bool          `json:"degraded"`
	ConsecutiveFailures int           `json:"consecutiveFailures"`
	PoolStatePath       string        `json:"poolStatePath"`
	Pools               []poolSummary `json:"pools"`
}

// poolView 是 GET /api/pool 的响应：Stats 平铺，另带 nodeName/uptime。
type poolView struct {
	NodeName      string `json:"nodeName"`
	UptimeSeconds int64  `json:"uptimeSeconds"`
	poolStats
}

func main() {
	var cfg config
	flag.StringVar(&cfg.addr, "addr", ":18091", "HTTP 监听地址（默认 :18091；不要占用 8090/8443）")
	flag.StringVar(&cfg.token, "token", "", "共享令牌；非空时 /api/* 需要 X-Node-Token 或 Authorization: Bearer")
	flag.StringVar(&cfg.nodeID, "node-id", "fake-node-1", "节点标识，参与 VM 名称与 nodeId 字段")
	flag.StringVar(&cfg.nodeName, "node-name", "", "节点显示名，默认等于 node-id")
	flag.StringVar(&cfg.imageID, "image-id", "win11-base", "默认镜像标识（分配请求未指定时使用）")
	flag.StringVar(&cfg.gameID, "game-id", "default", "默认游戏标识（分配请求未指定时使用）")
	flag.StringVar(&cfg.prefix, "prefix", "cg", "VM 名前缀")
	flag.IntVar(&cfg.prewarm, "prewarm", 2, "启动时预热的 ready VM 数量")
	flag.IntVar(&cfg.maxVMs, "max", 8, "内存池容量上限")
	flag.BoolVar(&cfg.queue, "queue", false, "模拟冷启动排队：分配先返回 202，2-5 秒后再转 allocated")
	flag.IntVar(&cfg.queueMinSecond, "queue-min", 2, "排队最短秒数")
	flag.IntVar(&cfg.queueMaxSecond, "queue-max", 5, "排队最长秒数")
	flag.Parse()

	if err := cfg.normalize(); err != nil {
		fmt.Fprintf(os.Stderr, "fake-node-agent 参数错误：%v\n", err)
		os.Exit(2)
	}
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	srv := newServer(cfg)
	httpSrv := &http.Server{
		Addr:              cfg.addr,
		Handler:           srv.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	errCh := make(chan error, 1)
	go func() {
		log.Printf("fake-node-agent 监听 %s：nodeId=%s nodeName=%s token=%s prewarm=%d max=%d queue=%v",
			cfg.addr, cfg.nodeID, cfg.nodeName, tokenMode(cfg.token), cfg.prewarm, cfg.maxVMs, cfg.queue)
		errCh <- httpSrv.ListenAndServe()
	}()

	var serveErr error
	select {
	case <-ctx.Done():
		log.Printf("收到退出信号，开始优雅退出")
	case serveErr = <-errCh:
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			log.Printf("HTTP 服务异常退出：%v", serveErr)
		}
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("HTTP 服务优雅退出失败：%v", err)
	}
	cancel()
	if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
		os.Exit(1)
	}
	log.Printf("fake-node-agent 已退出")
}

func tokenMode(token string) string {
	if token == "" {
		return "未启用（/api/* 不鉴权）"
	}
	return "已启用"
}

// newServer 构造内存池并完成预热。
func newServer(cfg config) *server {
	s := &server{cfg: cfg, startedAt: time.Now(), vms: make(map[string]*vm)}
	names := make([]string, 0, cfg.prewarm)
	for len(s.vms) < cfg.prewarm {
		v := s.newVMLocked(cfg.imageID, cfg.gameID, "", stateReady)
		now := time.Now()
		v.ReadyAt = &now
		names = append(names, v.Name)
	}
	log.Printf("内存池初始化：ready=%d 台%s", len(names), prewarmNames(names))
	if cfg.queue {
		if cfg.queueMinSecond == cfg.queueMaxSecond {
			log.Printf("排队模式：每次分配先返回 202，%d 秒后转 allocated", cfg.queueMinSecond)
		} else {
			log.Printf("排队模式：每次分配先返回 202，%d-%d 秒后转 allocated", cfg.queueMinSecond, cfg.queueMaxSecond)
		}
	}
	return s
}

func prewarmNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return "（" + strings.Join(names, ", ") + "）"
}

// handler 组装路由、共享令牌、访问日志与 panic 恢复。
func (s *server) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/pool", s.handlePool)
	mux.HandleFunc("GET /api/vms", s.handleListVMs)
	mux.HandleFunc("POST /api/vms", s.handleAllocate)
	mux.HandleFunc("POST /api/vms/{name}/launch", s.handleLaunch)
	mux.HandleFunc("POST /api/vms/{name}/release", s.handleRelease)
	mux.HandleFunc("DELETE /api/vms/{name}", s.handleDelete)
	mux.HandleFunc("POST /api/pool/replenish", s.handleReplenish)
	mux.HandleFunc("/", s.handleRoot)

	var handler http.Handler = mux
	if s.cfg.token != "" {
		handler = s.requireToken(handler)
	}
	return s.withLog(s.withRecover(handler))
}

// handleRoot 返回服务简介；未注册路径统一 JSON 404。
func (s *server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeErr(w, codeNotFound, "接口不存在: "+r.URL.Path)
		return
	}
	writeOK(w, map[string]any{
		"name":     "fake-node-agent",
		"mode":     "fake",
		"nodeId":   s.cfg.nodeID,
		"nodeName": s.cfg.nodeName,
		"health":   "/healthz",
		"docs":     "cloudgame/tools/fake-node-agent/README.md",
		"queue":    s.cfg.queue,
	})
}

// handleHealth 进程/池健康检查，与 node-agent 一样始终返回 200。
func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	stats := s.stats()
	status := "ok"
	if stats.Degraded {
		status = "degraded"
	}
	writeOK(w, map[string]any{
		"status":        status,
		"name":          "fake-node-agent",
		"nodeId":        s.cfg.nodeID,
		"nodeName":      s.cfg.nodeName,
		"version":       "v1-fake",
		"uptimeSeconds": int64(time.Since(s.startedAt).Seconds()),
		"ready":         stats.Ready,
		"allocated":     stats.Allocated,
		"capacity":      stats.Capacity,
		"degraded":      stats.Degraded,
		"time":          time.Now(),
	})
}

func (s *server) handlePool(w http.ResponseWriter, r *http.Request) {
	writeOK(w, poolView{
		NodeName:      s.cfg.nodeName,
		UptimeSeconds: int64(time.Since(s.startedAt).Seconds()),
		poolStats:     s.stats(),
	})
}

func (s *server) handleListVMs(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	items := s.listLocked()
	stats := s.statsLocked()
	s.mu.Unlock()
	writeOK(w, map[string]any{
		"items": items,
		"total": len(items),
		"pool":  stats,
	})
}

type allocateRequest struct {
	SessionID string `json:"sessionId"`
	ImageID   string `json:"imageId"`
	Image     string `json:"image"`
	GameID    string `json:"gameId"`
}

// handleAllocate 分配一台虚拟机。默认 200 直接 allocated；-queue 时先返回 202，
// 2-5 秒后由后台协程把 creating 转为 allocated（未绑定会话则转 ready）。
func (s *server) handleAllocate(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	var req allocateRequest
	if err := decodeJSON(w, r, &req); err != nil {
		respondError(w, errBadRequest("解析分配请求失败：%v", err))
		return
	}
	sessionID := strings.TrimSpace(req.SessionID)
	if sessionID == "" {
		respondError(w, errBadRequest("sessionId 不能为空"))
		return
	}
	if len(sessionID) > 128 {
		respondError(w, errBadRequest("sessionId 长度不能超过 128"))
		return
	}
	imageID := firstNonEmpty(req.ImageID, req.Image, s.cfg.imageID)
	gameID := firstNonEmpty(req.GameID, s.cfg.gameID)
	if !validID(imageID) {
		respondError(w, errBadRequest("imageId 非法：%q", imageID))
		return
	}
	if !validID(gameID) {
		respondError(w, errBadRequest("gameId 非法：%q", gameID))
		return
	}

	s.mu.Lock()
	// 同一 sessionId 的重试必须幂等，避免控制面超时重试分配出多台实例。
	for _, v := range s.vms {
		if v.SessionID != sessionID {
			continue
		}
		switch v.State {
		case stateAllocated:
			snap := s.copyVM(v)
			stats := s.statsLocked()
			s.mu.Unlock()
			log.Printf("分配复用：%s → session=%s（已分配）", snap.Name, sessionID)
			writeOK(w, allocationData(snap, sessionID, true, false, time.Since(start), stats))
			return
		case stateCreating:
			estimated := remainingReadySeconds(v.readyDeadline)
			snap := s.copyVM(v)
			stats := s.statsLocked()
			s.mu.Unlock()
			log.Printf("分配复用：%s → session=%s（排队中，预计 %ds）", snap.Name, sessionID, estimated)
			data := allocationData(snap, sessionID, true, true, time.Since(start), stats)
			data["estimatedReadySeconds"] = estimated
			writeAccepted(w, data)
			return
		default:
			name, state := v.Name, v.State
			s.mu.Unlock()
			respondError(w, errConflict(codeVMBusy, "sessionId %s 已绑定到状态为 %s 的虚拟机 %s", sessionID, state, name))
			return
		}
	}
	// 优先复用 ready 实例；fake 不校验 imageId/gameId 是否一致，便于任意游戏联调。
	var best *vm
	for _, v := range s.vms {
		if v.State != stateReady || v.Draining {
			continue
		}
		if best == nil {
			best = v
			continue
		}
		vt, bt := readyTime(v), readyTime(best)
		if vt.Before(bt) || vt.Equal(bt) && v.Name < best.Name {
			best = v
		}
	}
	if best == nil && len(s.vms) >= s.cfg.maxVMs {
		occupied := len(s.vms)
		s.mu.Unlock()
		respondError(w, errConflict(codePoolFull, "虚拟机池已满（当前占用 %d/%d）", occupied, s.cfg.maxVMs))
		return
	}
	now := time.Now()
	if best != nil {
		name := best.Name
		best.SessionID = sessionID
		best.ReadyAt = nil
		best.LastError = ""
		best.readyDeadline = time.Time{}
		if s.cfg.queue {
			delay := s.queueDelay()
			best.State = stateCreating
			best.AllocatedAt = nil
			best.readyDeadline = now.Add(delay)
			snap := s.copyVM(best)
			stats := s.statsLocked()
			s.mu.Unlock()
			go s.finishAllocation(name, delay)
			log.Printf("分配排队：%s → session=%s（预计 %s 后就绪）", name, sessionID, delay)
			data := allocationData(snap, sessionID, false, true, time.Since(start), stats)
			data["estimatedReadySeconds"] = int(delay / time.Second)
			writeAccepted(w, data)
			return
		}
		best.State = stateAllocated
		best.AllocatedAt = &now
		snap := s.copyVM(best)
		stats := s.statsLocked()
		s.mu.Unlock()
		log.Printf("池命中分配：%s → session=%s（耗时 %s）", name, sessionID, time.Since(start).Round(time.Millisecond))
		writeOK(w, allocationData(snap, sessionID, false, false, time.Since(start), stats))
		return
	}

	// 没有 ready 实例：默认直接补一台并返回 200；-queue 时模拟冷启动。
	if s.cfg.queue {
		delay := s.queueDelay()
		v := s.newVMLocked(imageID, gameID, sessionID, stateCreating)
		v.readyDeadline = now.Add(delay)
		name := v.Name
		snap := s.copyVM(v)
		stats := s.statsLocked()
		s.mu.Unlock()
		go s.finishAllocation(name, delay)
		log.Printf("池空，模拟冷启动：%s → session=%s（预计 %s 后就绪）", name, sessionID, delay)
		data := allocationData(snap, sessionID, false, true, time.Since(start), stats)
		data["estimatedReadySeconds"] = int(delay / time.Second)
		writeAccepted(w, data)
		return
	}
	v := s.newVMLocked(imageID, gameID, sessionID, stateAllocated)
	v.AllocatedAt = &now
	v.ReadyAt = &now
	snap := s.copyVM(v)
	stats := s.statsLocked()
	s.mu.Unlock()
	log.Printf("池空，fake 立即分配：%s → session=%s（耗时 %s）", snap.Name, sessionID, time.Since(start).Round(time.Millisecond))
	writeOK(w, allocationData(snap, sessionID, false, false, time.Since(start), stats))
}

// finishAllocation 模拟创建耗时：到点后把 creating 转 allocated/ready。
func (s *server) finishAllocation(name string, delay time.Duration) {
	time.Sleep(delay)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.vms[name]
	if !ok || v.State != stateCreating {
		return
	}
	now := time.Now()
	v.ReadyAt = &now
	v.readyDeadline = time.Time{}
	if v.SessionID != "" {
		v.State = stateAllocated
		v.AllocatedAt = &now
	} else {
		v.State = stateReady
		v.AllocatedAt = nil
	}
	log.Printf("排队完成：%s → %s（等待 %s）", name, v.State, delay.Round(time.Millisecond))
}

func (s *server) queueDelay() time.Duration {
	lo, hi := s.cfg.queueMinSecond, s.cfg.queueMaxSecond
	seconds := lo
	if hi > lo {
		seconds = lo + rand.IntN(hi-lo+1)
	}
	return time.Duration(seconds) * time.Second
}

func remainingReadySeconds(deadline time.Time) int {
	if deadline.IsZero() {
		return 1
	}
	d := time.Until(deadline)
	if d <= 0 {
		return 1
	}
	return int((d + time.Second - 1) / time.Second)
}

func readyTime(v *vm) time.Time {
	if v.ReadyAt != nil {
		return *v.ReadyAt
	}
	return v.CreatedAt
}

func allocationData(v vm, sessionID string, reused, queued bool, elapsed time.Duration, stats poolStats) map[string]any {
	return map[string]any{
		"vm":         v,
		"vmName":     v.Name,
		"sessionId":  sessionID,
		"reused":     reused,
		"queued":     queued,
		"guestHost":  "",
		"resetCount": v.Resets,
		"elapsedMs":  elapsed.Milliseconds(),
		"pool":       stats,
	}
}

// launchRequest 与 docs/integration.md §2 一致。
type launchRequest struct {
	SessionNo    string `json:"sessionNo"`
	SignalingURL string `json:"signalingUrl"`
	Token        string `json:"token"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FPS          int    `json:"fps"`
	BitrateKbps  int    `json:"bitrateKbps"`
	GameID       string `json:"gameId"`
	Force        bool   `json:"force"`
}

// handleLaunch 记录 launch 参数并返回伪造 PID；同一 VM + sessionNo 幂等。
func (s *server) handleLaunch(w http.ResponseWriter, r *http.Request) {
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

	s.mu.Lock()
	v, ok := s.vms[name]
	if !ok {
		s.mu.Unlock()
		respondError(w, errNotFound("虚拟机不存在：%s", name))
		return
	}
	if v.State != stateAllocated {
		state := v.State
		s.mu.Unlock()
		respondError(w, errConflict(codeVMBusy, "虚拟机 %s 当前状态为 %s，未分配给会话，不能启动 cg-agent", name, state))
		return
	}
	if v.SessionID != "" && v.SessionID != req.SessionNo {
		log.Printf("launch 会话不一致：虚拟机 %s 绑定会话 %s，请求 sessionNo=%s", name, v.SessionID, req.SessionNo)
	}
	if v.Launch != nil && v.Launch.SessionNo == req.SessionNo && !req.Force {
		pid := v.Launch.PID
		s.mu.Unlock()
		log.Printf("launch 幂等：vm=%s session=%s pid=%d already=true", name, req.SessionNo, pid)
		writeOK(w, map[string]any{
			"ok":        true,
			"vmName":    name,
			"sessionNo": req.SessionNo,
			"pid":       pid,
			"already":   true,
		})
		return
	}
	pid := 1000 + rand.IntN(9000)
	v.Launch = &launchRecord{
		SessionNo:    req.SessionNo,
		SignalingURL: req.SignalingURL,
		Token:        req.Token,
		Width:        req.Width,
		Height:       req.Height,
		FPS:          req.FPS,
		BitrateKbps:  req.BitrateKbps,
		GameID:       req.GameID,
		PID:          pid,
		StartedAt:    time.Now(),
	}
	s.mu.Unlock()
	log.Printf("launch：vm=%s session=%s game=%s pid=%d %dx%d@%dfps bitrate=%dkbps tokenLen=%d already=false",
		name, req.SessionNo, req.GameID, pid, req.Width, req.Height, req.FPS, req.BitrateKbps, len(req.Token))
	writeOK(w, map[string]any{
		"ok":        true,
		"vmName":    name,
		"sessionNo": req.SessionNo,
		"pid":       pid,
		"already":   false,
	})
}

// normalizeLaunchRequest 校验并补齐 launch 参数，规则与 node-agent 一致。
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
	if len(req.GameID) > 64 || containsControlChar(req.GameID) {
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

func hasUnsafeLaunchArg(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f || r == 0x22 || unicode.IsSpace(r) {
			return true
		}
	}
	return false
}

func containsControlChar(value string) bool {
	for _, r := range value {
		if r == 13 || r == 10 || r == 0 {
			return true
		}
	}
	return false
}

type releaseRequest struct {
	// Reset 缺省 true：软重置回池；false 表示丢弃并删除。
	Reset *bool `json:"reset"`
	// SessionID 非空时校验归属，避免延迟释放误伤已经复用该实例的新会话。
	SessionID string `json:"sessionId"`
}

// handleRelease 释放虚拟机：默认回池为 ready；重复释放幂等返回 noop。
func (s *server) handleRelease(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		respondError(w, errBadRequest("虚拟机名不能为空"))
		return
	}
	reset := true
	var req releaseRequest
	if _, err := decodeOptionalJSON(w, r, &req); err != nil {
		respondError(w, errBadRequest("解析释放请求失败：%v", err))
		return
	}
	if req.Reset != nil {
		reset = *req.Reset
	}
	expected := strings.TrimSpace(req.SessionID)

	s.mu.Lock()
	v, ok := s.vms[name]
	if !ok {
		s.mu.Unlock()
		respondError(w, errNotFound("虚拟机不存在：%s", name))
		return
	}
	if expected != "" && v.SessionID != "" && v.SessionID != expected {
		current := v.SessionID
		s.mu.Unlock()
		respondError(w, errConflict(codeConflict, "虚拟机 %s 当前属于会话 %s，请求的是 %s", name, current, expected))
		return
	}
	switch v.State {
	case stateFailed:
		s.mu.Unlock()
		respondError(w, errConflict(codeVMBusy, "虚拟机 %s 已处于 failed，请调用 DELETE 销毁重建", name))
		return
	case stateCreating:
		if v.SessionID == "" {
			snap := s.copyVM(v)
			stats := s.statsLocked()
			s.mu.Unlock()
			log.Printf("释放：%s 正在创建且未绑定会话，返回 noop", name)
			writeOK(w, releaseData(snap, "noop", false, time.Since(start), stats))
			return
		}
		v.SessionID = ""
		v.LastError = ""
		snap := s.copyVM(v)
		stats := s.statsLocked()
		s.mu.Unlock()
		log.Printf("释放创建中的虚拟机 %s：已解除会话绑定，稍后回到 ready", name)
		writeAccepted(w, releaseData(snap, "cancel_create", true, time.Since(start), stats))
		return
	case stateResetting:
		snap := s.copyVM(v)
		stats := s.statsLocked()
		s.mu.Unlock()
		writeAccepted(w, releaseData(snap, "reset_in_progress", true, time.Since(start), stats))
		return
	case stateReady:
		snap := s.copyVM(v)
		stats := s.statsLocked()
		s.mu.Unlock()
		log.Printf("释放：%s 已回到池中，返回 noop", name)
		writeOK(w, releaseData(snap, "noop", false, time.Since(start), stats))
		return
	case stateAllocated:
		if !reset {
			v.State = stateFailed
			v.SessionID = ""
			v.LastError = "会话释放：跳过重置，直接丢弃"
			snap := s.copyVM(v)
			delete(s.vms, name)
			stats := s.statsLocked()
			s.mu.Unlock()
			log.Printf("释放：%s reset=false，已从内存池删除", name)
			writeAccepted(w, releaseData(snap, "destroy", true, time.Since(start), stats))
			return
		}
		now := time.Now()
		v.State = stateReady
		v.SessionID = ""
		v.AllocatedAt = nil
		v.ReadyAt = &now
		v.ResetAt = nil
		v.LastError = ""
		v.Launch = nil
		v.Resets++
		snap := s.copyVM(v)
		stats := s.statsLocked()
		s.mu.Unlock()
		log.Printf("软重置完成：%s 回池 ready（resetCount=%d，耗时 %s）", name, snap.Resets, time.Since(start).Round(time.Millisecond))
		writeOK(w, releaseData(snap, "soft_reset", false, time.Since(start), stats))
		return
	default:
		state := v.State
		s.mu.Unlock()
		respondError(w, errConflict(codeConflict, "虚拟机 %s 当前状态为 %s，无法释放", name, state))
		return
	}
}

func releaseData(v vm, action string, accepted bool, elapsed time.Duration, stats poolStats) map[string]any {
	return map[string]any{
		"vm":        v,
		"action":    action,
		"accepted":  accepted,
		"elapsedMs": elapsed.Milliseconds(),
		"pool":      stats,
	}
}

// handleDelete 从内存池删除虚拟机；fake 允许任意状态删除。
func (s *server) handleDelete(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	name := strings.TrimSpace(r.PathValue("name"))
	if name == "" {
		respondError(w, errBadRequest("虚拟机名不能为空"))
		return
	}
	deleteDisk := true
	if raw := r.URL.Query().Get("deleteDisk"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			respondError(w, errBadRequest("deleteDisk 参数必须是 true/false/1/0，当前为 %q", raw))
			return
		}
		deleteDisk = parsed
	}

	s.mu.Lock()
	if _, ok := s.vms[name]; !ok {
		s.mu.Unlock()
		respondError(w, errNotFound("虚拟机不存在：%s", name))
		return
	}
	delete(s.vms, name)
	stats := s.statsLocked()
	s.mu.Unlock()
	log.Printf("已删除虚拟机：%s（deleteDisk=%v，耗时 %s）", name, deleteDisk, time.Since(start).Round(time.Millisecond))
	writeOK(w, map[string]any{
		"vmName":     name,
		"deleteDisk": deleteDisk,
		"elapsedMs":  time.Since(start).Milliseconds(),
		"pool":       stats,
	})
}

type replenishRequest struct {
	Count int `json:"count"`
}

// handleReplenish 手动补池：count=0 补到 prewarm 水位；count>0 最多补 count 台。
func (s *server) handleReplenish(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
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

	s.mu.Lock()
	readyUnbound := 0
	for _, v := range s.vms {
		if v.State == stateReady && v.SessionID == "" {
			readyUnbound++
		}
	}
	target := req.Count
	if target == 0 {
		target = s.cfg.prewarm - readyUnbound
		if target < 0 {
			target = 0
		}
	}
	capacity := s.cfg.maxVMs - len(s.vms)
	started := target
	if started > capacity {
		started = capacity
	}
	if started < 0 {
		started = 0
	}
	names := make([]string, 0, started)
	for i := 0; i < started; i++ {
		v := s.newVMLocked(s.cfg.imageID, s.cfg.gameID, "", stateReady)
		now := time.Now()
		v.ReadyAt = &now
		names = append(names, v.Name)
	}
	stats := s.statsLocked()
	s.mu.Unlock()
	log.Printf("补池：requested=%d started=%d capacityLimited=%v（耗时 %s）", req.Count, len(names), req.Count > 0 && len(names) < req.Count, time.Since(start).Round(time.Millisecond))
	writeAccepted(w, map[string]any{
		"requested":       req.Count,
		"started":         len(names),
		"capacityLimited": req.Count > 0 && len(names) < req.Count,
		"pool":            stats,
	})
}

func (s *server) stats() poolStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statsLocked()
}

func (s *server) statsLocked() poolStats {
	stats := poolStats{
		NodeID:        s.cfg.nodeID,
		Capacity:      s.cfg.maxVMs,
		PrewarmTarget: s.cfg.prewarm,
		PoolStatePath: "memory",
		Pools:         []poolSummary{},
	}
	summaries := map[string]*poolSummary{
		s.cfg.imageID + "/" + s.cfg.gameID: {
			ImageID:      s.cfg.imageID,
			GameID:       s.cfg.gameID,
			PrewarmCount: s.cfg.prewarm,
		},
	}
	for _, v := range s.vms {
		key := v.ImageID + "/" + v.GameID
		summary, ok := summaries[key]
		if !ok {
			summary = &poolSummary{ImageID: v.ImageID, GameID: v.GameID}
			summaries[key] = summary
		}
		stats.Total++
		switch v.State {
		case stateReady:
			stats.Ready++
			summary.Ready++
		case stateAllocated:
			stats.Allocated++
			summary.Allocated++
		case stateCreating:
			stats.Creating++
			summary.Creating++
		case stateResetting:
			stats.Resetting++
			summary.Resetting++
		case stateFailed:
			stats.Failed++
			summary.Failed++
		}
	}
	keys := make([]string, 0, len(summaries))
	for key := range summaries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		stats.Pools = append(stats.Pools, *summaries[key])
	}
	return stats
}

func (s *server) listLocked() []vm {
	items := make([]vm, 0, len(s.vms))
	for _, v := range s.vms {
		items = append(items, s.copyVM(v))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	return items
}

func (s *server) copyVM(v *vm) vm {
	out := *v
	if v.Launch != nil {
		launch := *v.Launch
		out.Launch = &launch
	}
	return out
}

// newVMLocked 新建一条内存记录；调用方必须持有 s.mu（或处于启动前的单协程阶段）。
func (s *server) newVMLocked(imageID, gameID, sessionID, state string) *vm {
	name := s.nextNameLocked()
	now := time.Now()
	v := &vm{
		Name:      name,
		ImageID:   imageID,
		GameID:    gameID,
		State:     state,
		DiffPath:  fmt.Sprintf("memory://sessions/%s/disk.vhdx", name),
		CreatedAt: now,
		SessionID: sessionID,
		CPUs:      cpuPerVM,
		MemoryMB:  memoryMBPerVM,
	}
	s.vms[name] = v
	return v
}

func (s *server) nextNameLocked() string {
	slug := slugify(s.cfg.nodeID)
	for {
		s.seq++
		name := fmt.Sprintf("%s-%s-%04d", s.cfg.prefix, slug, s.seq)
		if _, exists := s.vms[name]; !exists {
			return name
		}
	}
}

// requireToken 与 node-agent 一致：仅保护 /api/*；先 SHA-256 再常量时间比较。
func (s *server) requireToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		if token == "" {
			token = strings.TrimSpace(r.Header.Get("X-Node-Token"))
		}
		got := sha256.Sum256([]byte(token))
		want := sha256.Sum256([]byte(s.cfg.token))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			writeErr(w, codeUnauthorized, "缺少或错误的共享令牌")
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

func (s *server) withLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		log.Printf("%s %s %d %s", r.Method, r.URL.RequestURI(), rec.status, time.Since(start).Round(time.Millisecond))
	})
}

func (s *server) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("接口 panic: %v\n%s", rec, debug.Stack())
				writeErr(w, codeInternal, "服务器内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// 统一响应格式 {code,msg,data}，与 node-agent 一致。
type response struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data"`
}

func writeJSON(w http.ResponseWriter, httpStatus, code int, msg string, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(httpStatus)
	_ = json.NewEncoder(w).Encode(response{Code: code, Msg: msg, Data: data})
}

func writeOK(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusOK, codeOK, "ok", data)
}

func writeAccepted(w http.ResponseWriter, data any) {
	writeJSON(w, http.StatusAccepted, codeOK, "accepted", data)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	status := code / 100
	if status < 400 || status > 599 {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, code, msg, nil)
}

type apiError struct {
	code int
	msg  string
}

func (e *apiError) Error() string { return e.msg }

func errBadRequest(format string, args ...any) error {
	return &apiError{code: codeBadRequest, msg: fmt.Sprintf(format, args...)}
}

func errNotFound(format string, args ...any) error {
	return &apiError{code: codeNotFound, msg: fmt.Sprintf(format, args...)}
}

func errConflict(code int, format string, args ...any) error {
	return &apiError{code: code, msg: fmt.Sprintf(format, args...)}
}

func respondError(w http.ResponseWriter, err error) {
	if err == nil {
		writeErr(w, codeInternal, "服务器内部错误")
		return
	}
	var ae *apiError
	if errors.As(err, &ae) {
		writeErr(w, ae.code, ae.msg)
		return
	}
	log.Printf("请求处理失败: %v", err)
	writeErr(w, codeInternal, "虚拟机操作失败："+err.Error())
}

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

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func validID(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 64 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return true
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
		if b.Len() >= 24 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "node"
	}
	return out
}
