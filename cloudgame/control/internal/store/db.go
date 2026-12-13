// Package store 负责控制面的 SQLite 存储：模型定义、连接初始化、迁移与种子数据。
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Open 打开（必要时创建目录）SQLite 数据库并执行 AutoMigrate。
//
// 控制面是单机 SQLite：写入串行化由 MaxOpenConns(1) 保证，再配合 WAL 提升读并发，
// 避免并发心跳 / 自动结算时出现 SQLITE_BUSY。
func Open(path string) (*gorm.DB, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("DB.Path 不能为空")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." && dir != string(filepath.Separator) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("创建数据库目录 %s 失败: %w", dir, err)
		}
	}

	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite %s 失败: %w", path, err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("获取底层连接失败: %w", err)
	}
	// SQLite 同一时刻只允许一个写事务；单连接可以把并发写彻底串行化。
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	sqlDB.SetConnMaxLifetime(0)

	// WAL 模式持久化在数据库文件里，方便本地用 sqlite3 命令行同时查看。
	var journalMode string
	if err := db.Raw("PRAGMA journal_mode=WAL").Scan(&journalMode).Error; err != nil {
		// WAL 不可用（例如网络文件系统）不阻塞启动，回退到默认 rollback journal。
		_ = db.Exec("PRAGMA journal_mode=DELETE").Error
	}
	for _, pragma := range []string{
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
		"PRAGMA synchronous=NORMAL",
	} {
		if err := db.Exec(pragma).Error; err != nil {
			return nil, fmt.Errorf("执行 %s 失败: %w", pragma, err)
		}
	}

	if err := db.AutoMigrate(
		&User{},
		&Wallet{},
		&WalletTransaction{},
		&Game{},
		&Node{},
		&Session{},
		// PC Farm：镜像与部署任务。
		&Image{},
		&DeployTask{},
	); err != nil {
		return nil, fmt.Errorf("数据库迁移失败: %w", err)
	}
	return db, nil
}

// Close 关闭底层连接，供进程退出时调用。
func Close(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
