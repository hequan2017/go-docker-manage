package api

import (
	"context"
	"errors"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/hequan2017/go-docker-manage/cloudgame/control/internal/store"
	"github.com/zeromicro/go-zero/core/logx"
	"gorm.io/gorm"
)

// ctxUserKey 当前登录用户放到 context 里的键。
type ctxKey string

const ctxUserKey ctxKey = "cloudgame-control-user"

// currentUser 取出鉴权中间件写入的当前用户；未鉴权时返回 nil。
func currentUser(r *http.Request) *store.User {
	u, _ := r.Context().Value(ctxUserKey).(*store.User)
	return u
}

// bearerToken 从 Authorization 头解析 Bearer 令牌，兼容大小写与多余空格。
func bearerToken(r *http.Request) string {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if raw == "" {
		return ""
	}
	parts := strings.Fields(raw)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

// pathID 解析 /{id} 路径参数，非法时返回 400 业务错误。
func pathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errBadRequest("路径参数 id 不是合法的正整数: %q", raw)
	}
	return id, nil
}

// queryInt 读取正整数查询参数；缺省或非法时返回 def，超过 max 时截断。
func queryInt(r *http.Request, key string, def, max int) int {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	if max > 0 && v > max {
		return max
	}
	return v
}

// auth 校验 JWT 并从数据库加载用户，保证禁用账号立刻失效（不依赖令牌里的快照）。
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok := bearerToken(r)
		if tok == "" {
			writeErr(w, CodeUnauthorized, "缺少 Authorization: Bearer <JWT>")
			return
		}
		claims, err := s.parseJWT(tok)
		if err != nil {
			writeErr(w, CodeUnauthorized, "令牌无效或已过期")
			return
		}
		var user store.User
		if err := s.db.First(&user, claims.UID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				writeErr(w, CodeUnauthorized, "令牌对应的用户不存在")
				return
			}
			respondError(w, err)
			return
		}
		if user.Status != store.UserActive {
			writeErr(w, CodeForbidden, "账号已被禁用")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUserKey, &user)
		next(w, r.WithContext(ctx))
	}
}

// admin 在 auth 基础上要求 role=admin。
func (s *Server) admin(next http.HandlerFunc) http.HandlerFunc {
	return s.auth(func(w http.ResponseWriter, r *http.Request) {
		u := currentUser(r)
		if u == nil || u.Role != store.RoleAdmin {
			writeErr(w, CodeForbidden, "需要管理员权限")
			return
		}
		next(w, r)
	})
}

// withCORS 放行配置里的管理后台来源，并统一处理预检请求。
func (s *Server) withCORS(next http.Handler) http.Handler {
	allowed := s.cfg.AllowedOriginSet()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
			if _, ok := allowed[origin]; ok {
				h := w.Header()
				h.Set("Access-Control-Allow-Origin", origin)
				h.Add("Vary", "Origin")
				h.Set("Access-Control-Allow-Credentials", "true")
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Requested-With, X-Node-Token")
				h.Set("Access-Control-Max-Age", "86400")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withRecover 捕获 panic，避免单个请求打挂整个控制面。
func (s *Server) withRecover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				logx.Errorf("panic: %v\n%s", rec, string(debug.Stack()))
				writeErr(w, CodeInternal, "服务器内部错误")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// statusRecorder 记录响应状态码，供访问日志使用。
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

// withLog 输出简短的访问日志（方法、路径、状态、耗时）。
func (s *Server) withLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		logx.Infof("%s %s -> %d (%s)", r.Method, r.URL.Path, rec.status, time.Since(start).Truncate(time.Millisecond))
	})
}
