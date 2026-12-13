package server

import (
	"context"

	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/logic"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/pb"
)

type UserServer struct {
	pb.UnimplementedUserServer
	svcCtx *svc.ServiceContext
}

func NewUserServer(svcCtx *svc.ServiceContext) *UserServer {
	return &UserServer{svcCtx: svcCtx}
}

func (s *UserServer) Register(ctx context.Context, in *pb.RegisterReq) (*pb.RegisterReply, error) {
	return logic.NewRegisterLogic(ctx, s.svcCtx).Register(in)
}

func (s *UserServer) Login(ctx context.Context, in *pb.LoginReq) (*pb.LoginReply, error) {
	return logic.NewLoginLogic(ctx, s.svcCtx).Login(in)
}

func (s *UserServer) UserInfo(ctx context.Context, in *pb.UserInfoReq) (*pb.UserInfoReply, error) {
	return logic.NewUserInfoLogic(ctx, s.svcCtx).UserInfo(in)
}

func (s *UserServer) ListUsers(ctx context.Context, in *pb.ListUsersReq) (*pb.ListUsersReply, error) {
	return logic.NewUserLogic(ctx, s.svcCtx).ListUsers(in)
}

func (s *UserServer) CreateUser(ctx context.Context, in *pb.CreateUserReq) (*pb.CreateUserReply, error) {
	return logic.NewUserLogic(ctx, s.svcCtx).CreateUser(in)
}

func (s *UserServer) UpdateUser(ctx context.Context, in *pb.UpdateUserReq) (*pb.UpdateUserReply, error) {
	return logic.NewUserLogic(ctx, s.svcCtx).UpdateUser(in)
}

func (s *UserServer) ResetPassword(ctx context.Context, in *pb.ResetPasswordReq) (*pb.ResetPasswordReply, error) {
	return logic.NewUserLogic(ctx, s.svcCtx).ResetPassword(in)
}

func (s *UserServer) ChangePassword(ctx context.Context, in *pb.ChangePasswordReq) (*pb.ChangePasswordReply, error) {
	return logic.NewUserLogic(ctx, s.svcCtx).ChangePassword(in)
}
