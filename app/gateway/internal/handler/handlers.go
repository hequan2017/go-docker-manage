// Handler 层:参数解析 → 调用 logic → 统一响应体输出
package handler

import (
	"net/http"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/logic"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/rest"
	"github.com/zeromicro/go-zero/rest/httpx"
)

// RegisterHandlers 注册全部路由(公开路由 + 用户 JWT 路由 + 管理员路由)
func RegisterHandlers(server *rest.Server, svcCtx *svc.ServiceContext, jwtSecret string) {
	// ---------- 公开路由 ----------
	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/api/health", Handler: healthHandler()},
		{Method: http.MethodPost, Path: "/api/auth/register", Handler: registerHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/auth/login", Handler: loginHandler(svcCtx)},
	})

	// ---------- 登录用户:个人中心 / GPU 市场 / 钱包 / 实例 ----------
	server.AddRoutes([]rest.Route{
		{Method: http.MethodGet, Path: "/api/user/info", Handler: userInfoHandler(svcCtx)},
		{Method: http.MethodPut, Path: "/api/user/password", Handler: changePasswordHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/plans", Handler: planListHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/plans/:planId", Handler: planGetHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/wallet", Handler: walletHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/wallet/recharge", Handler: rechargeHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/wallet/transactions", Handler: transactionsHandler(svcCtx)},

		{Method: http.MethodPost, Path: "/api/orders", Handler: orderCreateHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/orders", Handler: orderListHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/orders/:orderId", Handler: orderGetHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/orders/:orderId/start", Handler: orderStartHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/orders/:orderId/stop", Handler: orderStopHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/orders/:orderId", Handler: orderDeleteHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/orders/:orderId/logs", Handler: orderLogsHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/orders/:orderId/stats", Handler: orderStatsHandler(svcCtx)},
	}, rest.WithJwt(jwtSecret))

	// ---------- 管理后台 ----------
	adminRoutes := adminRoutes(svcCtx)
	for i := range adminRoutes {
		adminRoutes[i].Handler = requireAdmin(adminRoutes[i].Handler)
	}
	server.AddRoutes(adminRoutes, rest.WithJwt(jwtSecret))
}

// ok / fail 统一输出
func ok(w http.ResponseWriter, data any) {
	httpx.OkJson(w, types.Body{Code: errorx.CodeOK, Msg: "ok", Data: data})
}

func fail(w http.ResponseWriter, err error) {
	httpx.Error(w, err)
}

func parse[T any](w http.ResponseWriter, r *http.Request) (*T, bool) {
	var req T
	if err := httpx.Parse(r, &req); err != nil {
		httpx.Error(w, errorx.New(errorx.CodeInvalidParam, err.Error()))
		return nil, false
	}
	return &req, true
}

// requireAdmin 在 JWT 之后校验角色,普通用户访问后台返回 403。
func requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		role, _ := r.Context().Value("role").(string)
		if role != "admin" {
			fail(w, errorx.New(errorx.CodeForbidden, "需要管理员权限"))
			return
		}
		next(w, r)
	}
}

// ---------- system ----------

func healthHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { ok(w, "up") }
}

// ---------- auth ----------

func registerHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.RegisterReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAuthLogic(r.Context(), svcCtx)
		resp, err := l.Register(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func loginHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.LoginReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAuthLogic(r.Context(), svcCtx)
		resp, err := l.Login(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func userInfoHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewAuthLogic(r.Context(), svcCtx)
		resp, err := l.UserInfo()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func changePasswordHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ChangePasswordReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAuthLogic(r.Context(), svcCtx)
		if err := l.ChangePassword(req); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}

// ---------- GPU 套餐(用户侧) ----------

func planListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		resp, err := l.List(false)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func planGetHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.PlanIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		resp, err := l.Get(req.PlanId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- 钱包 ----------

func walletHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewWalletLogic(r.Context(), svcCtx)
		resp, err := l.Get()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func rechargeHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.RechargeReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewWalletLogic(r.Context(), svcCtx)
		resp, err := l.Recharge(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func transactionsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.TransactionListReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewWalletLogic(r.Context(), svcCtx)
		resp, err := l.Transactions(req.Limit)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- GPU 实例 ----------

func orderCreateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.CreateOrderReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Create(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderListReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.List(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderGetHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Get(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderStartHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Start(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderStopHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Stop(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderDeleteHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Delete(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderLogsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderLogsReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Logs(req.OrderId, req.Tail)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func orderStatsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.Stats(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}
