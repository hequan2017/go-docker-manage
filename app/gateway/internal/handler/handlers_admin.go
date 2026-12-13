package handler

import (
	"net/http"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/logic"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	"github.com/zeromicro/go-zero/rest"
)

// adminRoutes 管理后台路由(调用方统一套 requireAdmin)
func adminRoutes(svcCtx *svc.ServiceContext) []rest.Route {
	return []rest.Route{
		{Method: http.MethodGet, Path: "/api/admin/dashboard", Handler: adminDashboardHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/admin/monitor", Handler: adminMonitorHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/users", Handler: adminUserListHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/users", Handler: adminUserCreateHandler(svcCtx)},
		{Method: http.MethodPut, Path: "/api/admin/users/:userId", Handler: adminUserUpdateHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/users/:userId/reset-password", Handler: adminUserResetPasswordHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/users/:userId/wallet", Handler: adminUserWalletHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/plans", Handler: adminPlanListHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/plans", Handler: adminPlanCreateHandler(svcCtx)},
		{Method: http.MethodPut, Path: "/api/admin/plans/:planId", Handler: adminPlanUpdateHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/admin/plans/:planId", Handler: adminPlanDeleteHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/orders", Handler: adminOrderListHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/admin/orders/:orderId", Handler: adminOrderDeleteHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/nodes", Handler: adminNodeListHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/nodes", Handler: adminNodeCreateHandler(svcCtx)},
		{Method: http.MethodPut, Path: "/api/admin/nodes/:nodeId", Handler: adminNodeUpdateHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/admin/nodes/:nodeId", Handler: adminNodeDeleteHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/nodes/:nodeId/health", Handler: adminNodeHealthHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/nodes/:nodeId/containers", Handler: adminContainerListHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/nodes/:nodeId/containers", Handler: adminContainerCreateHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/nodes/:nodeId/containers/:containerId/:action", Handler: adminContainerActionHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/admin/nodes/:nodeId/containers/:containerId", Handler: adminContainerRemoveHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/admin/nodes/:nodeId/containers/:containerId/logs", Handler: adminContainerLogsHandler(svcCtx)},
		{Method: http.MethodGet, Path: "/api/admin/nodes/:nodeId/containers/:containerId/stats", Handler: adminContainerStatsHandler(svcCtx)},

		{Method: http.MethodGet, Path: "/api/admin/nodes/:nodeId/images", Handler: adminImageListHandler(svcCtx)},
		{Method: http.MethodPost, Path: "/api/admin/nodes/:nodeId/images/pull", Handler: adminImagePullHandler(svcCtx)},
		{Method: http.MethodDelete, Path: "/api/admin/nodes/:nodeId/images", Handler: adminImageRemoveHandler(svcCtx)},
	}
}

// ---------- dashboard ----------

func adminDashboardHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewDashboardLogic(r.Context(), svcCtx)
		resp, err := l.Stats()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminMonitorHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewMonitorLogic(r.Context(), svcCtx)
		resp, err := l.Stats()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- users ----------

func adminUserListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ListUsersReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAdminUserLogic(r.Context(), svcCtx)
		resp, err := l.List(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminUserCreateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.CreateUserReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAdminUserLogic(r.Context(), svcCtx)
		resp, err := l.Create(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminUserUpdateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.UpdateUserReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAdminUserLogic(r.Context(), svcCtx)
		resp, err := l.Update(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminUserResetPasswordHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ResetPasswordReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewAdminUserLogic(r.Context(), svcCtx)
		if err := l.ResetPassword(req.UserId, req.Password); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}

func adminUserWalletHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.AdjustWalletReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewWalletLogic(r.Context(), svcCtx)
		resp, err := l.AdminAdjust(req.UserId, req.AmountCents, req.Remark)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- plans ----------

func adminPlanListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		resp, err := l.List(true)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminPlanCreateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.CreatePlanReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		resp, err := l.Create(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminPlanUpdateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.UpdatePlanReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		resp, err := l.Update(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminPlanDeleteHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.PlanIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewPlanLogic(r.Context(), svcCtx)
		if err := l.Delete(req.PlanId); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}

// ---------- orders ----------

func adminOrderListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.AdminOrderListReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.AdminList(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminOrderDeleteHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.OrderIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewOrderLogic(r.Context(), svcCtx)
		resp, err := l.AdminDelete(req.OrderId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- nodes ----------

func adminNodeListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		l := logic.NewNodeLogic(r.Context(), svcCtx)
		resp, err := l.List()
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminNodeCreateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.CreateNodeReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewNodeLogic(r.Context(), svcCtx)
		resp, err := l.Create(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminNodeUpdateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.UpdateNodeReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewNodeLogic(r.Context(), svcCtx)
		resp, err := l.Update(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminNodeDeleteHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.NodeIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewNodeLogic(r.Context(), svcCtx)
		if err := l.Delete(req.NodeId); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}

func adminNodeHealthHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.NodeIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewNodeLogic(r.Context(), svcCtx)
		resp, err := l.Health(req.NodeId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- containers ----------

func adminContainerListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ContainerListReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		resp, err := l.List(req.NodeId, req.All)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminContainerCreateHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.CreateContainerReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		resp, err := l.Create(req)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminContainerActionHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ContainerActionReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		msg, err := l.Action(req.NodeId, req.ContainerId, req.Action)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, msg)
	}
}

func adminContainerRemoveHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.RemoveContainerReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		if err := l.Remove(req.NodeId, req.ContainerId, req.Force); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}

func adminContainerLogsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ContainerLogsReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		logs, err := l.Logs(req.NodeId, req.ContainerId, req.Tail, req.Timestamps)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, logs)
	}
}

func adminContainerStatsHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.ContainerStatsReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewContainerLogic(r.Context(), svcCtx)
		resp, err := l.Stats(req.NodeId, req.ContainerId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

// ---------- images ----------

func adminImageListHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.NodeIDPathReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewImageLogic(r.Context(), svcCtx)
		resp, err := l.List(req.NodeId)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminImagePullHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.PullImageReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewImageLogic(r.Context(), svcCtx)
		resp, err := l.Pull(req.NodeId, req.Ref)
		if err != nil {
			fail(w, err)
			return
		}
		ok(w, resp)
	}
}

func adminImageRemoveHandler(svcCtx *svc.ServiceContext) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		req, okReq := parse[types.RemoveImageReq](w, r)
		if !okReq {
			return
		}
		l := logic.NewImageLogic(r.Context(), svcCtx)
		if err := l.Remove(req.NodeId, req.Ref, req.Force); err != nil {
			fail(w, err)
			return
		}
		ok(w, nil)
	}
}
