package logic

import (
	"context"
	"strings"

	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/model"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/svc"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/pb"
	"github.com/zeromicro/go-zero/core/logx"
	"golang.org/x/crypto/bcrypt"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type UserLogic struct {
	ctx    context.Context
	svcCtx *svc.ServiceContext
	logx.Logger
}

func NewUserLogic(ctx context.Context, svcCtx *svc.ServiceContext) *UserLogic {
	return &UserLogic{ctx: ctx, svcCtx: svcCtx, Logger: logx.WithContext(ctx)}
}

func validRole(role string) bool {
	return role == model.RoleUser || role == model.RoleAdmin
}

func validStatus(s string) bool {
	return s == model.StatusActive || s == model.StatusDisabled
}

func (l *UserLogic) ListUsers(in *pb.ListUsersReq) (*pb.ListUsersReply, error) {
	page := int(in.Page)
	if page <= 0 {
		page = 1
	}
	size := int(in.PageSize)
	if size <= 0 {
		size = 20
	}
	if size > 100 {
		size = 100
	}
	q := l.svcCtx.DB.Model(&model.User{})
	if kw := strings.TrimSpace(in.Keyword); kw != "" {
		like := "%" + kw + "%"
		q = q.Where("username LIKE ? OR nickname LIKE ?", like, like)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, status.Error(codes.Internal, "统计用户失败")
	}
	var users []model.User
	if err := q.Order("id ASC").Limit(size).Offset((page - 1) * size).Find(&users).Error; err != nil {
		return nil, status.Error(codes.Internal, "查询用户失败")
	}
	reply := &pb.ListUsersReply{Total: total, Users: make([]*pb.UserInfoReply, 0, len(users))}
	for i := range users {
		reply.Users = append(reply.Users, toUserInfo(&users[i]))
	}
	return reply, nil
}

func (l *UserLogic) CreateUser(in *pb.CreateUserReq) (*pb.CreateUserReply, error) {
	username := strings.TrimSpace(in.Username)
	if len(username) < 3 || len(username) > 64 {
		return nil, status.Error(codes.InvalidArgument, "用户名长度需在 3~64 之间")
	}
	if len(in.Password) < 6 {
		return nil, status.Error(codes.InvalidArgument, "密码至少 6 位")
	}
	role := in.Role
	if role == "" {
		role = model.RoleUser
	}
	if !validRole(role) {
		return nil, status.Error(codes.InvalidArgument, "角色只能是 user 或 admin")
	}
	var count int64
	if err := l.svcCtx.DB.Model(&model.User{}).Where("username = ?", username).Count(&count).Error; err != nil {
		return nil, status.Error(codes.Internal, "查询用户失败")
	}
	if count > 0 {
		return nil, status.Errorf(codes.AlreadyExists, "用户名 %s 已存在", username)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, status.Error(codes.Internal, "密码加密失败")
	}
	nickname := strings.TrimSpace(in.Nickname)
	if nickname == "" {
		nickname = username
	}
	u := model.User{
		Username: username,
		Password: string(hash),
		Nickname: nickname,
		Role:     role,
		Status:   model.StatusActive,
	}
	if err := l.svcCtx.DB.Create(&u).Error; err != nil {
		return nil, status.Error(codes.Internal, "创建用户失败")
	}
	l.Infof("admin created user %s (role=%s)", username, role)
	return &pb.CreateUserReply{User: toUserInfo(&u)}, nil
}

func (l *UserLogic) UpdateUser(in *pb.UpdateUserReq) (*pb.UpdateUserReply, error) {
	if in.UserId <= 0 {
		return nil, status.Error(codes.InvalidArgument, "用户 ID 无效")
	}
	var u model.User
	if err := l.svcCtx.DB.First(&u, in.UserId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "用户 %d 不存在", in.UserId)
	}
	newRole := u.Role
	if in.Role != "" {
		if !validRole(in.Role) {
			return nil, status.Error(codes.InvalidArgument, "角色只能是 user 或 admin")
		}
		newRole = in.Role
	}
	newStatus := u.Status
	if in.Status != "" {
		if !validStatus(in.Status) {
			return nil, status.Error(codes.InvalidArgument, "状态只能是 active 或 disabled")
		}
		newStatus = in.Status
	}
	nickname := strings.TrimSpace(in.Nickname)
	if nickname == "" {
		nickname = u.Nickname
	}

	// 不允许把最后一个可用管理员降级/禁用,避免后台失联
	if u.Role == model.RoleAdmin && (newRole != model.RoleAdmin || newStatus != model.StatusActive) {
		var admins int64
		if err := l.svcCtx.DB.Model(&model.User{}).
			Where("role = ? AND status = ? AND id <> ?", model.RoleAdmin, model.StatusActive, u.ID).
			Count(&admins).Error; err != nil {
			return nil, status.Error(codes.Internal, "检查管理员数量失败")
		}
		if admins == 0 {
			return nil, status.Error(codes.FailedPrecondition, "不能禁用或降级最后一个可用管理员")
		}
	}

	if err := l.svcCtx.DB.Model(&u).Updates(map[string]any{
		"role":     newRole,
		"status":   newStatus,
		"nickname": nickname,
	}).Error; err != nil {
		return nil, status.Error(codes.Internal, "更新用户失败")
	}
	u.Role = newRole
	u.Status = newStatus
	u.Nickname = nickname
	return &pb.UpdateUserReply{User: toUserInfo(&u)}, nil
}

func (l *UserLogic) ResetPassword(in *pb.ResetPasswordReq) (*pb.ResetPasswordReply, error) {
	if len(in.Password) < 6 {
		return nil, status.Error(codes.InvalidArgument, "密码至少 6 位")
	}
	var u model.User
	if err := l.svcCtx.DB.First(&u, in.UserId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "用户 %d 不存在", in.UserId)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, status.Error(codes.Internal, "密码加密失败")
	}
	if err := l.svcCtx.DB.Model(&u).Update("password", string(hash)).Error; err != nil {
		return nil, status.Error(codes.Internal, "重置密码失败")
	}
	l.Infof("admin reset password for user %d", u.ID)
	return &pb.ResetPasswordReply{}, nil
}

func (l *UserLogic) ChangePassword(in *pb.ChangePasswordReq) (*pb.ChangePasswordReply, error) {
	if len(in.NewPassword) < 6 {
		return nil, status.Error(codes.InvalidArgument, "新密码至少 6 位")
	}
	var u model.User
	if err := l.svcCtx.DB.First(&u, in.UserId).Error; err != nil {
		return nil, status.Errorf(codes.NotFound, "用户 %d 不存在", in.UserId)
	}
	if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(in.OldPassword)) != nil {
		return nil, status.Error(codes.InvalidArgument, "原密码错误")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(in.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, status.Error(codes.Internal, "密码加密失败")
	}
	if err := l.svcCtx.DB.Model(&u).Update("password", string(hash)).Error; err != nil {
		return nil, status.Error(codes.Internal, "修改密码失败")
	}
	return &pb.ChangePasswordReply{}, nil
}
