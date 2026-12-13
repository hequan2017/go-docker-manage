// Package handler 实现信令服务的 HTTP 入口：WebSocket 升级与房间中继、
// 开发令牌签发、健康检查、ICE 配置下发，以及按配置生效的 CORS。
package handler

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/config"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/hub"
	"github.com/hequan2017/go-docker-manage/app/signaling/internal/token"
	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// maxTokenBody /api/token 请求体上限，正常请求只有几十字节。
	maxTokenBody = 4 << 10
	// maxTokenTTL 令牌有效期上限（24 小时），避免控制面误签发长期令牌。
	maxTokenTTL = 24 * 3600
	// maxSessionIDLen 会话标识最大长度。
	maxSessionIDLen = 128
)

// Handler 持有配置与房间集合，所有请求共享同一个实例。
type Handler struct {
	cfg      config.Config
	hub      *hub.Hub
	upgrader websocket.Upgrader
}

// New 构造 HTTP 处理器；返回值已带 CORS 中间件。
func New(c config.Config, h *hub.Hub) http.Handler {
	handler := &Handler{cfg: c, hub: h}
	handler.upgrader = websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		ReadBufferSize:   8 << 10,
		WriteBufferSize:  8 << 10,
		// 浏览器来源校验与 HTTP CORS 使用同一套规则；空 Origin 视为非浏览器客户端（agent/player）。
		CheckOrigin: func(r *http.Request) bool {
			return handler.originAllowed(r.Header.Get("Origin"))
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/ws", handler.handleWS)
	mux.HandleFunc("/api/token", handler.handleToken)
	mux.HandleFunc("/api/ice", handler.handleIce)
	mux.HandleFunc("/healthz", handler.handleHealthz)

	return handler.withCORS(mux)
}

// withCORS 统一处理跨域响应头与预检请求。
func (h *Handler) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.setCORSHeaders(w, r)
		// 预检请求直接返回 204，不进入业务逻辑。
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// setCORSHeaders 按配置回写 CORS 头；来源不被允许时不写，浏览器会自行拦截。
func (h *Handler) setCORSHeaders(w http.ResponseWriter, r *http.Request) {
	origin := r.Header.Get("Origin")
	if origin == "" {
		// 非浏览器客户端（curl / agent / player）不需要 CORS 头。
		return
	}
	if !h.originAllowed(origin) {
		return
	}
	// 回显具体来源而不是 "*"，以后要加 allow-credentials 时不用改。
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Add("Vary", "Origin")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Control-Key")
	w.Header().Set("Access-Control-Max-Age", "600")
}

// originAllowed 判断来源是否放行：未配置 AllowedOrigins 时允许全部（开发默认）。
func (h *Handler) originAllowed(origin string) bool {
	if origin == "" {
		return true
	}
	if len(h.cfg.AllowedOrigins) == 0 {
		return true
	}
	origin = normalizeOrigin(origin)
	for _, allowed := range h.cfg.AllowedOrigins {
		allowed = strings.TrimSpace(allowed)
		if allowed == "" {
			continue
		}
		if allowed == "*" || normalizeOrigin(allowed) == origin {
			return true
		}
	}
	return false
}

// normalizeOrigin 去掉尾部斜杠并转小写，便于比较。
func normalizeOrigin(origin string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(origin)), "/")
}

// handleHealthz 健康检查：返回 {ok,rooms,clients}。
func (h *Handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, errorPayload{Type: "error", Code: "method_not_allowed", Message: "只支持 GET"})
		return
	}

	rooms, clients := h.hub.Stats()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"rooms":   rooms,
		"clients": clients,
	})
}

// tokenRequest 是 /api/token 的请求体。
type tokenRequest struct {
	SessionID  string `json:"sessionId"`
	Role       string `json:"role"`
	TTLSeconds int64  `json:"ttlSeconds"`
}

// tokenResponse 是 /api/token 的响应体；expiresAt 为 Unix 秒，方便客户端判断剩余时间。
type tokenResponse struct {
	Token      string `json:"token"`
	SessionID  string `json:"sessionId"`
	Role       string `json:"role"`
	ExpiresAt  int64  `json:"expiresAt"`
	TTLSeconds int64  `json:"ttlSeconds"`
}

// handleToken 签发开发令牌，需要请求头 X-Control-Key。
func (h *Handler) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, errorPayload{Type: "error", Code: "method_not_allowed", Message: "只支持 POST"})
		return
	}
	if !h.checkControlKey(r) {
		logx.Infof("[signaling] /api/token 控制面密钥无效 remote=%s", r.RemoteAddr)
		writeJSON(w, http.StatusUnauthorized, errorPayload{Type: "error", Code: "invalid_control_key", Message: "X-Control-Key 无效"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxTokenBody)
	defer func() { _ = r.Body.Close() }()

	var req tokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, errorPayload{Type: "error", Code: "invalid_body", Message: "请求体不是合法 JSON"})
		return
	}

	sessionID := strings.TrimSpace(req.SessionID)
	if !validSessionID(sessionID) {
		writeJSON(w, http.StatusBadRequest, errorPayload{Type: "error", Code: "invalid_session_id", Message: "sessionId 不能为空，且只能包含字母、数字与 . _ : -，长度不超过 128"})
		return
	}
	role := strings.TrimSpace(req.Role)
	if role != token.RoleAgent && role != token.RolePlayer {
		writeJSON(w, http.StatusBadRequest, errorPayload{Type: "error", Code: "invalid_role", Message: "role 必须是 agent 或 player"})
		return
	}

	ttl := h.ttlOf(req.TTLSeconds)
	claims := token.Claims{
		SessionID: sessionID,
		Role:      role,
		Exp:       time.Now().Add(time.Duration(ttl) * time.Second).Unix(),
	}
	signed, err := token.Sign(h.cfg.Auth.Secret, claims)
	if err != nil {
		logx.Errorf("[signaling] 签发令牌失败: %v", err)
		writeJSON(w, http.StatusInternalServerError, errorPayload{Type: "error", Code: "sign_failed", Message: "签发令牌失败"})
		return
	}

	logx.Infof("[signaling] 签发令牌 session=%s role=%s ttl=%ds", sessionID, role, ttl)
	writeJSON(w, http.StatusOK, tokenResponse{
		Token:      signed,
		SessionID:  sessionID,
		Role:       role,
		ExpiresAt:  claims.Exp,
		TTLSeconds: ttl,
	})
}

// ttlOf 计算实际生效的令牌有效期：未指定用配置默认值，上限 24 小时。
func (h *Handler) ttlOf(requested int64) int64 {
	ttl := requested
	if ttl <= 0 {
		ttl = h.cfg.Auth.TokenTTLSeconds
	}
	if ttl <= 0 {
		ttl = 600
	}
	if ttl > maxTokenTTL {
		ttl = maxTokenTTL
	}
	return ttl
}

// handleIce 下发 STUN/TURN 配置，需要请求头 X-Control-Key。
// ready 消息里已经带同一份配置，这里是给不方便读 ready 的播放端/调试工具用的。
func (h *Handler) handleIce(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, errorPayload{Type: "error", Code: "method_not_allowed", Message: "只支持 GET"})
		return
	}
	if !h.checkControlKey(r) {
		writeJSON(w, http.StatusUnauthorized, errorPayload{Type: "error", Code: "invalid_control_key", Message: "X-Control-Key 无效"})
		return
	}

	servers := h.cfg.IceServers
	if servers == nil {
		// 保证 JSON 里是 [] 而不是 null。
		servers = []config.IceServer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"iceServers": servers})
}

// checkControlKey 常量时间比较控制面密钥。
func (h *Handler) checkControlKey(r *http.Request) bool {
	got := r.Header.Get("X-Control-Key")
	want := h.cfg.Auth.ControlKey
	if want == "" || got == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// validSessionID 校验会话标识：非空，长度受限，字符集限定在 URL/日志都安全的范围。
func validSessionID(sid string) bool {
	if sid == "" || len(sid) > maxSessionIDLen {
		return false
	}
	for _, r := range sid {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}

// errorPayload 是协议里的 error 消息，也用于 HTTP 错误响应体。
type errorPayload struct {
	Type    string `json:"type"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeJSON 统一写 JSON 响应，禁止缓存（令牌接口必须不被缓存）。
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logx.Errorf("[signaling] 写 HTTP 响应失败: %v", err)
	}
}
