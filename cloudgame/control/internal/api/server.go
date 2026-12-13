// Package api 实现云游戏控制面的 HTTP 接口：认证、游戏库、会话、钱包与管理后台。
//
// 路由使用 Go 1.22 的 "METHOD /path/{id}" 语法，全部基于标准库 net/http，
// 不引入额外 Web 框架；响应格式与错误码见 response.go。
package api

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/config"
	"github.com/zeromicro/go-zero/core/logx"
	"gorm.io/gorm"
)

// Version 控制面版本号，仅用于健康检查与根路径信息。
const Version = "v1"

// Server 控制面 HTTP 服务，持有配置与数据库连接。
type Server struct {
	cfg       config.Config
	db        *gorm.DB
	startedAt time.Time
}

// New 构造控制面服务，并检查 Web 播放器目录（缺失时只提示，不影响其他接口）。
func New(cfg config.Config, db *gorm.DB) *Server {
	s := &Server{cfg: cfg, db: db, startedAt: time.Now()}
	if dir, err := filepath.Abs(cfg.WebPlayer.Dir); err == nil {
		if _, statErr := os.Stat(dir); statErr != nil {
			logx.Errorf("Web 播放器目录不存在: %s（GET /player/ 将返回 404；请先构建 cloudgame/web-player）", dir)
		} else {
			logx.Infof("Web 播放器目录: %s", dir)
		}
	}
	return s
}

// Handler 组装路由与中间件。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// 基础信息与静态播放页。
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /", s.handleRoot)
	mux.HandleFunc("GET /player", s.handlePlayerRedirect)
	mux.HandleFunc("GET /player/", s.handlePlayerFile)

	// 认证。
	mux.HandleFunc("POST /api/auth/register", s.handleRegister)
	mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	mux.HandleFunc("GET /api/me", s.auth(s.handleMe))

	// 游戏库（公开只读）。
	mux.HandleFunc("GET /api/games", s.handleListGames)
	mux.HandleFunc("GET /api/games/{id}", s.handleGetGame)

	// 会话。
	mux.HandleFunc("POST /api/sessions", s.auth(s.handleCreateSession))
	mux.HandleFunc("GET /api/sessions", s.auth(s.handleListSessions))
	mux.HandleFunc("GET /api/sessions/{id}", s.auth(s.handleGetSession))
	mux.HandleFunc("POST /api/sessions/{id}/heartbeat", s.auth(s.handleHeartbeat))
	mux.HandleFunc("POST /api/sessions/{id}/stop", s.auth(s.handleStopSession))
	mux.HandleFunc("POST /api/sessions/{id}/ticket", s.auth(s.handleSessionTicket))

	// 钱包。
	mux.HandleFunc("GET /api/wallet", s.auth(s.handleWallet))
	mux.HandleFunc("POST /api/wallet/recharge", s.auth(s.handleRecharge))

	// 管理后台。
	mux.HandleFunc("GET /api/admin/stats", s.admin(s.handleAdminStats))
	mux.HandleFunc("GET /api/admin/games", s.admin(s.handleAdminListGames))
	mux.HandleFunc("POST /api/admin/games", s.admin(s.handleAdminCreateGame))
	mux.HandleFunc("PUT /api/admin/games/{id}", s.admin(s.handleAdminUpdateGame))
	mux.HandleFunc("DELETE /api/admin/games/{id}", s.admin(s.handleAdminDeleteGame))
	mux.HandleFunc("GET /api/admin/nodes", s.admin(s.handleAdminListNodes))
	mux.HandleFunc("POST /api/admin/nodes", s.admin(s.handleAdminCreateNode))
	mux.HandleFunc("PUT /api/admin/nodes/{id}", s.admin(s.handleAdminUpdateNode))
	mux.HandleFunc("DELETE /api/admin/nodes/{id}", s.admin(s.handleAdminDeleteNode))
	mux.HandleFunc("POST /api/admin/nodes/{id}/health", s.admin(s.handleAdminProbeNode))
	mux.HandleFunc("GET /api/admin/nodes/{id}/pool", s.admin(s.handleAdminNodePool))
	// 节点心跳由 node-agent 调用，鉴权用 NodeAgent.Token（Bearer），不走管理端 JWT。
	mux.HandleFunc("POST /api/admin/nodes/{nodeKey}/heartbeat", s.handleNodeHeartbeat)
	mux.HandleFunc("GET /api/admin/sessions", s.admin(s.handleAdminListSessions))
	mux.HandleFunc("POST /api/admin/sessions/{id}/kill", s.admin(s.handleAdminKillSession))
	mux.HandleFunc("GET /api/admin/sessions/{id}/agent-command", s.admin(s.handleAdminAgentCommand))
	mux.HandleFunc("GET /api/admin/users", s.admin(s.handleAdminListUsers))
	mux.HandleFunc("PUT /api/admin/users/{id}", s.admin(s.handleAdminUpdateUser))
	mux.HandleFunc("POST /api/admin/users/{id}/wallet", s.admin(s.handleAdminAdjustWallet))
	mux.HandleFunc("GET /api/admin/orders", s.admin(s.handleAdminOrders))

	// PC Farm：镜像管理（管理端）。
	mux.HandleFunc("GET /api/admin/images", s.admin(s.handleAdminListImages))
	mux.HandleFunc("POST /api/admin/images", s.admin(s.handleAdminCreateImage))
	mux.HandleFunc("PUT /api/admin/images/{id}", s.admin(s.handleAdminUpdateImage))
	mux.HandleFunc("DELETE /api/admin/images/{id}", s.admin(s.handleAdminDeleteImage))
	mux.HandleFunc("POST /api/admin/images/{id}/status", s.admin(s.handleAdminSetImageStatus))

	// PC Farm：部署任务（管理端）。
	mux.HandleFunc("GET /api/admin/deploy-tasks", s.admin(s.handleAdminListDeployTasks))
	mux.HandleFunc("POST /api/admin/deploy-tasks", s.admin(s.handleAdminCreateDeployTask))
	mux.HandleFunc("GET /api/admin/deploy-tasks/{id}", s.admin(s.handleAdminGetDeployTask))
	mux.HandleFunc("POST /api/admin/deploy-tasks/{id}/retry", s.admin(s.handleAdminRetryDeployTask))

	// PC Farm：节点代理（每节点独立令牌 X-Node-Token，不走 JWT）。
	mux.HandleFunc("GET /api/node-agent/tasks", s.nodeAgentAuth(s.handleNodeAgentFetchTask))
	mux.HandleFunc("POST /api/node-agent/tasks/{id}/result", s.nodeAgentAuth(s.handleNodeAgentTaskResult))

	// 兜底路由：标准库 ServeMux 对“路径存在但方法不匹配”的请求会返回 text/plain 405，
	// 与文档约定的统一 JSON 响应不一致；这里统一交给 handleFallback 输出 JSON。
	mux.HandleFunc("/", s.handleFallback)

	return s.withLog(s.withRecover(s.withCORS(mux)))
}

// StartJanitor 启动后台会话回收协程：每 10 秒扫描一次，超过 90 秒无心跳的会话自动结算关闭。
func (s *Server) StartJanitor(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				logx.Infof("会话回收协程已退出")
				return
			case <-ticker.C:
				s.reapIdleSessions()
				s.reapStuckCreating()
			}
		}
	}()
}

// handleHealth 健康检查：确认进程存活且 SQLite 可读。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	var one int
	if err := s.db.Raw("SELECT 1").Scan(&one).Error; err != nil {
		dbStatus = "error"
	}
	writeOK(w, map[string]any{
		"status":        "ok",
		"name":          s.cfg.Name,
		"version":       Version,
		"db":            dbStatus,
		"uptimeSeconds": int64(time.Since(s.startedAt).Seconds()),
		"time":          time.Now(),
	})
}

// handleRoot 根路径返回服务简介；其他未注册路径统一 404 JSON（而不是 HTML 404 页）。
func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeErr(w, CodeNotFound, "接口不存在: "+r.URL.Path)
		return
	}
	writeOK(w, map[string]any{
		"name":    s.cfg.Name,
		"version": Version,
		"player":  "/player/",
		"health":  "/api/health",
		"docs":    "cloudgame/docs/control-api.md",
	})
}

// handleFallback 处理未注册的路径或方法：统一返回 JSON 404，避免标准库直接吐
// text/plain 的 "405 Method Not Allowed" / HTML 404，破坏 {code,msg,data} 契约。
func (s *Server) handleFallback(w http.ResponseWriter, r *http.Request) {
	writeErr(w, CodeNotFound, "接口不存在或方法不允许: "+r.Method+" "+r.URL.Path)
}

// handlePlayerRedirect 把 /player 重定向到 /player/，保证相对资源路径正确。
func (s *Server) handlePlayerRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/player/", http.StatusMovedPermanently)
}

// handlePlayerFile 提供 cloudgame/web-player 静态播放页；目录缺失时返回 404 并提示构建。
func (s *Server) handlePlayerFile(w http.ResponseWriter, r *http.Request) {
	dir := s.cfg.WebPlayer.Dir
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if _, err := os.Stat(dir); err != nil {
		logx.Errorf("GET %s 失败：Web 播放器目录不存在: %s", r.URL.Path, dir)
		writeErr(w, CodeNotFound, "Web 播放器目录不存在: "+dir+"，请先构建 cloudgame/web-player")
		return
	}
	http.StripPrefix("/player/", http.FileServer(http.Dir(dir))).ServeHTTP(w, r)
}
