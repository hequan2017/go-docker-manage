package store

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// SeedOptions 种子数据参数，由配置注入。
type SeedOptions struct {
	AdminUsername    string
	AdminPassword    string
	EnableDemo       bool
	DemoUsername     string
	DemoPassword     string
	DemoBalanceCents int64
}

// Seed 幂等写入种子数据：管理员、演示账号、3 个节点、8 款游戏。
// 已存在的记录只做最小修正（管理员角色/状态、缺失钱包），不覆盖密码和业务字段，
// 避免重启服务把后台改过的价格、节点状态冲掉。
func Seed(db *gorm.DB, opt SeedOptions) error {
	if opt.AdminUsername == "" || opt.AdminPassword == "" {
		return errors.New("种子管理员账号与密码不能为空")
	}
	if err := ensureUser(db, opt.AdminUsername, opt.AdminPassword, "管理员", RoleAdmin, 0, ""); err != nil {
		return fmt.Errorf("初始化管理员失败: %w", err)
	}

	if opt.EnableDemo {
		if opt.DemoUsername == "" || opt.DemoPassword == "" {
			return errors.New("演示账号用户名与密码不能为空")
		}
		if err := ensureUser(db, opt.DemoUsername, opt.DemoPassword, "演示玩家", RoleUser, opt.DemoBalanceCents, "演示账号初始余额"); err != nil {
			return fmt.Errorf("初始化演示账号失败: %w", err)
		}
	}

	if err := seedNodes(db); err != nil {
		return err
	}
	if err := seedImages(db); err != nil {
		return err
	}
	return seedGames(db)
}

// ensureUser 创建用户及其钱包；已存在时不覆盖密码，只保证管理员可用并补齐钱包行。
func ensureUser(db *gorm.DB, username, password, nickname, role string, balance int64, bonusRemark string) error {
	var user User
	err := db.Where("username = ?", username).First(&user).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return fmt.Errorf("生成密码哈希失败: %w", err)
		}
		return db.Transaction(func(tx *gorm.DB) error {
			u := User{Username: username, PasswordHash: string(hash), Nickname: nickname, Role: role, Status: UserActive}
			if err := tx.Create(&u).Error; err != nil {
				return err
			}
			if err := tx.Create(&Wallet{UserID: u.ID, BalanceCents: balance}).Error; err != nil {
				return err
			}
			if balance > 0 && bonusRemark != "" {
				return tx.Create(&WalletTransaction{
					UserID:            u.ID,
					Type:              TxBonus,
					AmountCents:       balance,
					BalanceAfterCents: balance,
					Remark:            bonusRemark,
				}).Error
			}
			return nil
		})
	}
	if err != nil {
		return err
	}

	if role == RoleAdmin && (user.Role != RoleAdmin || user.Status != UserActive) {
		if err := db.Model(&User{}).Where("id = ?", user.ID).Updates(map[string]any{
			"role":   RoleAdmin,
			"status": UserActive,
		}).Error; err != nil {
			return err
		}
	}

	var walletCount int64
	if err := db.Model(&Wallet{}).Where("user_id = ?", user.ID).Count(&walletCount).Error; err != nil {
		return err
	}
	if walletCount == 0 {
		return db.Create(&Wallet{UserID: user.ID, BalanceCents: balance}).Error
	}
	return nil
}

func seedNodes(db *gorm.DB) error {
	nodes := []Node{
		{Name: "华东-1", Region: "华东", Host: "127.0.0.1", AgentPort: 9301, Status: NodeOnline, Capacity: 8, GPUModel: "RTX 4090", GPUCount: 1},
		{Name: "华北-1", Region: "华北", Host: "127.0.0.1", AgentPort: 9302, Status: NodeOnline, Capacity: 8, GPUModel: "RTX 4080", GPUCount: 1},
		{Name: "华南-1", Region: "华南", Host: "127.0.0.1", AgentPort: 9303, Status: NodeOnline, Capacity: 8, GPUModel: "RTX 4070 Ti", GPUCount: 1},
	}
	for _, n := range nodes {
		var got Node
		if err := db.Where("name = ?", n.Name).Attrs(n).FirstOrCreate(&got).Error; err != nil {
			return fmt.Errorf("初始化节点 %s 失败: %w", n.Name, err)
		}
	}
	return nil
}

// seedImages 写入 1 个 system 母盘 + 1 个 game 游戏层镜像（均为 ready），不创建部署任务。
// 用 FirstOrCreate + Attrs 保证幂等：已存在的镜像保留后台改过的字段，不覆盖。
func seedImages(db *gorm.DB) error {
	system := Image{
		Name:    "win11-23h2-base",
		Kind:    ImageSystem,
		Version: "2026.12.1",
		Path:    `C:\cg\images\win11-23h2-base\system.vhdx`,
		SizeGb:  40,
		Status:  ImageReady,
		Notes:   "驱动 552.22 + cg-agent 0.1",
	}
	var sys Image
	if err := db.Where("name = ?", system.Name).Attrs(system).FirstOrCreate(&sys).Error; err != nil {
		return fmt.Errorf("初始化系统镜像 %s 失败: %w", system.Name, err)
	}

	game := Image{
		Name:     "win11-23h2-game",
		Kind:     ImageGame,
		Version:  "2026.12.1",
		ParentID: sys.ID,
		Path:     `C:\cg\images\win11-23h2-game\game.vhdx`,
		SizeGb:   80,
		Status:   ImageReady,
		Notes:    "王者荣耀 + 平台客户端 + 反作弊",
	}
	var got Image
	if err := db.Where("name = ?", game.Name).Attrs(game).FirstOrCreate(&got).Error; err != nil {
		return fmt.Errorf("初始化游戏镜像 %s 失败: %w", game.Name, err)
	}
	return nil
}

func seedGames(db *gorm.DB) error {
	// 兼容早期版本用 on/off 记录的上下架状态，启动时统一迁移为 online/offline。
	if err := db.Model(&Game{}).Where("status = ?", "on").Update("status", GameOn).Error; err != nil {
		return fmt.Errorf("迁移游戏状态失败: %w", err)
	}
	if err := db.Model(&Game{}).Where("status = ?", "off").Update("status", GameOff).Error; err != nil {
		return fmt.Errorf("迁移游戏状态失败: %w", err)
	}
	games := []Game{
		{Name: "王者荣耀", Category: "moba", Publisher: "腾讯", Platform: "Windows", PricePerMinuteCents: 6, Status: GameOn, Sort: 100, Tags: "moba,5v5,竞技", Description: "5v5 公平竞技 MOBA，云端 1080p60 直连。"},
		{Name: "和平精英", Category: "fps", Publisher: "腾讯", Platform: "Windows", PricePerMinuteCents: 8, Status: GameOn, Sort: 90, Tags: "fps,战术竞技,组队", Description: "百人战术竞技，低延迟串流压枪更稳。"},
		{Name: "原神", Category: "rpg", Publisher: "米哈游", Platform: "Windows", PricePerMinuteCents: 10, Status: GameOn, Sort: 80, Tags: "rpg,开放世界", Description: "开放世界冒险，云端高画质不占本地硬盘。"},
		{Name: "崩坏：星穹铁道", Category: "rpg", Publisher: "米哈游", Platform: "Windows", PricePerMinuteCents: 10, Status: GameOn, Sort: 70, Tags: "rpg,回合制", Description: "银河冒险回合制 RPG。"},
		{Name: "QQ飞车", Category: "racing", Publisher: "腾讯", Platform: "Windows", PricePerMinuteCents: 6, Status: GameOn, Sort: 60, Tags: "racing,竞速", Description: "漂移竞速，云端帧率稳定。"},
		{Name: "极品飞车：热度", Category: "racing", Publisher: "EA", Platform: "Windows", PricePerMinuteCents: 12, Status: GameOn, Sort: 50, Tags: "racing,开放世界", Description: "白天赛道、夜晚街头，DUAL 全显卡渲染。"},
		{Name: "FIFA Online 4", Category: "sports", Publisher: "腾讯", Platform: "Windows", PricePerMinuteCents: 8, Status: GameOn, Sort: 40, Tags: "sports,足球", Description: "足球竞技，手柄与键鼠均支持。"},
		{Name: "元气骑士", Category: "casual", Publisher: "凉屋游戏", Platform: "Windows", PricePerMinuteCents: 4, Status: GameOn, Sort: 30, Tags: "casual,roguelike", Description: "轻量地牢射击，随开随玩。"},
	}
	for _, g := range games {
		var got Game
		if err := db.Where("name = ?", g.Name).Attrs(g).FirstOrCreate(&got).Error; err != nil {
			return fmt.Errorf("初始化游戏 %s 失败: %w", g.Name, err)
		}
	}
	return nil
}
