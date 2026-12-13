package logic

import (
	"context"
	"testing"

	"github.com/hequan2017/go-docker-manage/app/user/rpc/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRegisterLoginRole(t *testing.T) {
	ctx := context.Background()
	s := newTestSvc(t)
	reg, err := NewRegisterLogic(ctx, s).Register(&pb.RegisterReq{Username: "alice", Password: "secret123"})
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	if reg.Role != "user" {
		t.Fatalf("register role = %q", reg.Role)
	}
	reply, err := NewLoginLogic(ctx, s).Login(&pb.LoginReq{Username: "alice", Password: "secret123"})
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if reply.Role != "user" || reply.Status != "active" {
		t.Fatalf("login reply = %+v", reply)
	}

	if _, err := NewUserLogic(ctx, s).ResetPassword(&pb.ResetPasswordReq{UserId: reg.UserId, Password: "newpass123"}); err != nil {
		t.Fatalf("reset password: %v", err)
	}
	if _, err := NewLoginLogic(ctx, s).Login(&pb.LoginReq{Username: "alice", Password: "newpass123"}); err != nil {
		t.Fatalf("login with reset password: %v", err)
	}
	if _, err := NewUserLogic(ctx, s).ChangePassword(&pb.ChangePasswordReq{UserId: reg.UserId, OldPassword: "bad", NewPassword: "another123"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("change password with bad old = %v", err)
	}
}

func TestAdminUserManagementAndLastAdminGuard(t *testing.T) {
	ctx := context.Background()
	s := newTestSvc(t)
	created, err := NewUserLogic(ctx, s).CreateUser(&pb.CreateUserReq{
		Username: "root", Password: "root123", Nickname: "Root", Role: "admin",
	})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	_, err = NewUserLogic(ctx, s).UpdateUser(&pb.UpdateUserReq{
		UserId: created.User.UserId, Role: "user",
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("demote last admin = %v, want FailedPrecondition", err)
	}

	_, err = NewUserLogic(ctx, s).UpdateUser(&pb.UpdateUserReq{
		UserId: created.User.UserId, Status: "disabled",
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("disable last admin = %v, want FailedPrecondition", err)
	}

	user, err := NewUserLogic(ctx, s).CreateUser(&pb.CreateUserReq{Username: "bob", Password: "bob123"})
	if err != nil {
		t.Fatalf("create bob: %v", err)
	}
	if user.User.Role != "user" || user.User.Status != "active" {
		t.Fatalf("bob = %+v", user.User)
	}
	if _, err := NewUserLogic(ctx, s).UpdateUser(&pb.UpdateUserReq{UserId: user.User.UserId, Status: "disabled"}); err != nil {
		t.Fatalf("disable bob: %v", err)
	}
	if _, err := NewLoginLogic(ctx, s).Login(&pb.LoginReq{Username: "bob", Password: "bob123"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("disabled login = %v", err)
	}

	list, err := NewUserLogic(ctx, s).ListUsers(&pb.ListUsersReq{Page: 1, PageSize: 10, Keyword: "bo"})
	if err != nil || list.Total != 1 {
		t.Fatalf("list users = %+v, %v", list, err)
	}
}
