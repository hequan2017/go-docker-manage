package logic

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/gateway/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/gateway/internal/types"
	userpb "github.com/hequan2017/go-docker-manage/app/user/rpc/pb"
	"github.com/hequan2017/go-docker-manage/pkg/errorx"
	"github.com/zeromicro/go-zero/core/logx"
)

type AdminUserLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewAdminUserLogic(ctx context.Context, svcCtx *svc.ServiceContext) *AdminUserLogic {
	return &AdminUserLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func toUserItem(u *userpb.UserInfoReply) types.UserItem {
	return types.UserItem{
		UserId:    u.UserId,
		Username:  u.Username,
		Nickname:  u.Nickname,
		Role:      u.Role,
		Status:    u.Status,
		CreatedAt: u.CreatedAt,
	}
}

func (l *AdminUserLogic) List(in *types.ListUsersReq) (*types.ListUsersResp, error) {
	resp, err := l.svcCtx.UserRpc.ListUsers(l.ctx, &userpb.ListUsersReq{
		Page: int32(in.Page), PageSize: int32(in.PageSize), Keyword: in.Keyword,
	})
	if err != nil {
		return nil, err
	}
	items := make([]types.UserItem, 0, len(resp.Users))
	for _, u := range resp.Users {
		items = append(items, toUserItem(u))
	}
	return &types.ListUsersResp{Total: resp.Total, Items: items}, nil
}

func (l *AdminUserLogic) Create(in *types.CreateUserReq) (*types.UserItem, error) {
	resp, err := l.svcCtx.UserRpc.CreateUser(l.ctx, &userpb.CreateUserReq{
		Username: in.Username, Password: in.Password, Nickname: in.Nickname, Role: in.Role,
	})
	if err != nil {
		return nil, err
	}
	u := toUserItem(resp.User)
	return &u, nil
}

func (l *AdminUserLogic) Update(in *types.UpdateUserReq) (*types.UserItem, error) {
	uid, err := uidFromCtx(l.ctx)
	if err != nil {
		return nil, err
	}
	if in.UserId == uid && (in.Role != "" || in.Status != "") {
		me, infoErr := l.svcCtx.UserRpc.UserInfo(l.ctx, &userpb.UserInfoReq{UserId: uid})
		if infoErr != nil {
			return nil, infoErr
		}
		if (in.Role != "" && in.Role != me.Role) || (in.Status != "" && in.Status != me.Status) {
			return nil, errorx.New(errorx.CodeForbidden, "不能修改自己的角色或状态")
		}
	}
	resp, err := l.svcCtx.UserRpc.UpdateUser(l.ctx, &userpb.UpdateUserReq{
		UserId: in.UserId, Nickname: in.Nickname, Role: in.Role, Status: in.Status,
	})
	if err != nil {
		return nil, err
	}
	u := toUserItem(resp.User)
	return &u, nil
}

func (l *AdminUserLogic) ResetPassword(userID int64, password string) error {
	if password == "" {
		return errorx.New(errorx.CodeInvalidParam, "新密码不能为空")
	}
	_, err := l.svcCtx.UserRpc.ResetPassword(l.ctx, &userpb.ResetPasswordReq{
		UserId: userID, Password: password,
	})
	return err
}
