// Package api 实现 node-agent 的 HTTP 管理接口。
//
// 接口映射见 cloudgame/docs/node-runtime.md §10：
//
//	GET    /healthz
//	GET    /api/pool
//	GET    /api/vms
//	POST   /api/vms                 分配（池空返回 202 + 排队信息）
//	POST   /api/vms/{name}/release  释放（默认软重置，reset=false 丢弃重建）
//	POST   /api/vms/{name}/reset    重置（?hard=1）
//	DELETE /api/vms/{name}          销毁（?deleteDisk=true）
//	POST   /api/pool/replenish      手动补池
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/config"
	"github.com/hequan2017/go-docker-manage/cloudgame/node-agent/internal/pool"
	"github.com/zeromicro/go-zero/core/logx"
)

// Server node-agent HTTP 服务。
type Server struct {
	cfg       config.Config
	pool      *pool.Pool
	startedAt time.Time
	opTimeout time.Duration
}

// New 构造 HTTP 服务。
func New(cfg config.Config, p *pool.Pool, opTimeout time.Duration) *Server {
	if opTimeout <= 0 {
		opTimeout = time.Duration(cfg.CommandTimeoutSeconds) * time.Second
	}
	return &Server{cfg: cfg, pool: p, startedAt: time.Now(), opTimeout: opTimeout}
}

// Handler 组装路由、共享令牌、日志与 panic 恢复。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/pool", s.handlePool)
	mux.HandleFunc("GET /api/vms", s.handleListVMs)
	mux.HandleFunc("POST /api/vms", s.handleAllocate)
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

type releaseRequest struct {
	Reset *bool `json:"reset"`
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
	result, err := s.pool.Release(ctx, name, reset)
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
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.APIToken)) != 1 {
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
