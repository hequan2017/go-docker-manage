package model

import "time"

const (
	PlanActive  = "active"
	PlanOffline = "offline"

	OrderProvisioning = "provisioning"
	OrderRunning      = "running"
	OrderStopped      = "stopped"
	OrderClosed       = "closed"
	OrderFailed       = "failed"
)

// GPUPlan GPU 售卖套餐(SKU):型号、规格、价格、库存与所在节点
type GPUPlan struct {
	ID                int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name              string    `gorm:"size:128;not null" json:"name"`
	GPUModel          string    `gorm:"column:gpu_model;size:64;not null" json:"gpu_model"`
	GPUCount          int       `gorm:"column:gpu_count;not null;default:1" json:"gpu_count"`
	CPUcores          int       `gorm:"column:cpu_cores;not null;default:4" json:"cpu_cores"`
	MemoryMB          int64     `gorm:"column:memory_mb;not null;default:8192" json:"memory_mb"`
	PricePerHourCents int64     `gorm:"column:price_per_hour_cents;not null" json:"price_per_hour_cents"`
	Image             string    `gorm:"size:256;not null" json:"image"`
	Stock             int       `gorm:"not null;default:0" json:"stock"`
	NodeID            int64     `gorm:"column:node_id;index;not null" json:"node_id"`
	Status            string    `gorm:"size:16;index;default:active" json:"status"`
	Description       string    `gorm:"size:512" json:"description"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (GPUPlan) TableName() string { return "gpu_plans" }

// Wallet 用户钱包(金额单位:分)
type Wallet struct {
	UserID             int64     `gorm:"primaryKey;autoIncrement:false" json:"user_id"`
	BalanceCents       int64     `gorm:"not null;default:0" json:"balance_cents"`
	TotalRechargeCents int64     `gorm:"not null;default:0" json:"total_recharge_cents"`
	TotalConsumeCents  int64     `gorm:"not null;default:0" json:"total_consume_cents"`
	CreatedAt          time.Time `json:"created_at"`
	UpdatedAt          time.Time `json:"updated_at"`
}

func (Wallet) TableName() string { return "wallets" }

// WalletTransaction 钱包流水,amount_cents 正数入账、负数出账
type WalletTransaction struct {
	ID                int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID            int64     `gorm:"index;not null" json:"user_id"`
	Type              string    `gorm:"size:16;not null" json:"type"`
	AmountCents       int64     `gorm:"not null" json:"amount_cents"`
	BalanceAfterCents int64     `gorm:"not null" json:"balance_after_cents"`
	Remark            string    `gorm:"size:255" json:"remark"`
	OrderID           int64     `gorm:"index" json:"order_id"`
	CreatedAt         time.Time `json:"created_at"`
}

func (WalletTransaction) TableName() string { return "wallet_transactions" }

// Order GPU 实例订单。套餐信息在下单时快照,后续改价不影响历史订单。
type Order struct {
	ID                int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	OrderNo           string     `gorm:"uniqueIndex;size:32;not null" json:"order_no"`
	UserID            int64      `gorm:"index;not null" json:"user_id"`
	PlanID            int64      `gorm:"index;not null" json:"plan_id"`
	PlanName          string     `gorm:"size:128" json:"plan_name"`
	GPUModel          string     `gorm:"column:gpu_model;size:64" json:"gpu_model"`
	GPUCount          int        `gorm:"column:gpu_count" json:"gpu_count"`
	CPUcores          int        `gorm:"column:cpu_cores" json:"cpu_cores"`
	MemoryMB          int64      `gorm:"column:memory_mb" json:"memory_mb"`
	PricePerHourCents int64      `gorm:"column:price_per_hour_cents" json:"price_per_hour_cents"`
	Image             string     `gorm:"size:256" json:"image"`
	NodeID            int64      `gorm:"column:node_id;index" json:"node_id"`
	ContainerID       string     `gorm:"size:128" json:"container_id"`
	Name              string     `gorm:"size:64" json:"name"`
	Status            string     `gorm:"size:16;index" json:"status"`
	PrepaidCents      int64      `gorm:"not null;default:0" json:"prepaid_cents"`
	FinalCents        int64      `gorm:"not null;default:0" json:"final_cents"`
	UsedSeconds       int64      `gorm:"not null;default:0" json:"used_seconds"`
	StartedAt         *time.Time `json:"started_at"`
	ResumedAt         *time.Time `json:"-"`
	StoppedAt         *time.Time `json:"stopped_at"`
	ClosedAt          *time.Time `json:"-"`
	LastError         string     `gorm:"size:512" json:"last_error"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

func (Order) TableName() string { return "orders" }
