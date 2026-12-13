package svc

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/glebarez/sqlite"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/config"
	"github.com/hequan2017/go-docker-manage/app/user/rpc/internal/model"
	"github.com/zeromicro/go-zero/core/logx"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type ServiceContext struct {
	Config config.Config
	DB     *gorm.DB
}

func NewServiceContext(c config.Config) *ServiceContext {
	if dir := filepath.Dir(c.DB.Path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o755)
	}
	db, err := gorm.Open(sqlite.Open(c.DB.Path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	logx.Must(err)
	if err := db.AutoMigrate(&model.User{}); err != nil {
		logx.Must(err)
	}
	ensureBootstrapAdmin(db, c.BootstrapAdmin.Username, c.BootstrapAdmin.Password, c.BootstrapAdmin.Nickname)
	return &ServiceContext{Config: c, DB: db}
}

// ensureBootstrapAdmin 开机确保管理员存在。已存在则只提升角色,不覆盖密码。
func ensureBootstrapAdmin(db *gorm.DB, username, password, nickname string) {
	if username == "" {
		return
	}
	var u model.User
	err := db.Where("username = ?", username).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		hash, hashErr := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if hashErr != nil {
			logx.Errorf("bootstrap admin: hash password failed: %v", hashErr)
			return
		}
		if nickname == "" {
			nickname = "Administrator"
		}
		admin := model.User{
			Username: username,
			Password: string(hash),
			Nickname: nickname,
			Role:     model.RoleAdmin,
			Status:   model.StatusActive,
		}
		if createErr := db.Create(&admin).Error; createErr != nil {
			logx.Errorf("bootstrap admin: create failed: %v", createErr)
			return
		}
		logx.Infof("bootstrap admin %q created", username)
		return
	}
	if err != nil {
		logx.Errorf("bootstrap admin: query failed: %v", err)
		return
	}
	if u.Role != model.RoleAdmin || u.Status != model.StatusActive {
		if updateErr := db.Model(&u).Updates(map[string]any{"role": model.RoleAdmin, "status": model.StatusActive}).Error; updateErr != nil {
			logx.Errorf("bootstrap admin: promote failed: %v", updateErr)
			return
		}
		logx.Infof("bootstrap admin %q promoted", username)
	}
}
