package store

import (
	"strings"
	"time"
)

// 用户角色。
const (
	RoleUser  = "user"
	RoleAdmin = "admin"
)

// 用户状态。
const (
	UserActive   = "active"
	UserDisabled = "disabled"
)

// 游戏上下架状态；与管理后台约定用 online/offline，API 层兼容 on/off 旧写法。
const (
	GameOn  = "online"
	GameOff = "offline"
)

// 节点状态。
const (
	NodeOnline   = "online"
	NodeDegraded = "degraded" // 节点可服务但部分能力异常（node-agent 心跳上报），不参与新会话调度
	NodeOffline  = "offline"
)

// 镜像类型：system 为系统母盘，game 为游戏层增量盘（父盘必须是 system）。
const (
	ImageSystem = "system"
	ImageGame   = "game"
)

// 镜像状态：building 制作中，ready 可下发，deprecated 已弃用。
const (
	ImageBuilding   = "building"
	ImageReady      = "ready"
	ImageDeprecated = "deprecated"
)

// 部署任务动作：reinstall 重装（换母盘/重建差分盘）、update 升级、reset 软重置。
const (
	DeployActionReinstall = "reinstall"
	DeployActionUpdate    = "update"
	DeployActionReset     = "reset"
)

// 部署任务状态机：pending → running → success / failed，failed 可重试回 pending。
const (
	DeployPending = "pending"
	DeployRunning = "running"
	DeploySuccess = "success"
	DeployFailed  = "failed"
)

// 会话状态机：creating → running → closing → closed，异常为 failed，欠费为 arrears。
const (
	SessionCreating = "creating"
	SessionRunning  = "running"
	SessionClosing  = "closing"
	SessionClosed   = "closed"
	SessionFailed   = "failed"
	SessionArrears  = "arrears"
)

// 钱包流水类型；amount_cents 正数入账、负数出账。
const (
	TxRecharge = "recharge" // 充值
	TxConsume  = "consume"  // 会话扣费
	TxBonus    = "bonus"    // 赠送
	TxAdjust   = "adjust"   // 管理员调账
)

// User 控制面账号；密码只存 bcrypt 哈希，永不返回给客户端。
type User struct {
	ID           int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Username     string    `gorm:"uniqueIndex;size:64;not null" json:"username"`
	PasswordHash string    `gorm:"size:128;not null" json:"-"`
	Nickname     string    `gorm:"size:64" json:"nickname"`
	Role         string    `gorm:"size:16;not null;default:user;index" json:"role"`
	Status       string    `gorm:"size:16;not null;default:active;index" json:"status"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// TableName 固定表名，避免 GORM 复数推导带来的歧义。
func (User) TableName() string { return "users" }

// Wallet 用户钱包，金额单位一律为分（int64）。
type Wallet struct {
	UserID             int64     `gorm:"primaryKey;autoIncrement:false" json:"userId"`
	BalanceCents       int64     `gorm:"not null;default:0" json:"balanceCents"`
	FrozenCents        int64     `gorm:"not null;default:0" json:"frozenCents"`
	TotalRechargeCents int64     `gorm:"not null;default:0" json:"totalRechargeCents"`
	TotalConsumeCents  int64     `gorm:"not null;default:0" json:"totalConsumeCents"`
	CreatedAt          time.Time `json:"createdAt"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

func (Wallet) TableName() string { return "wallets" }

// WalletTransaction 钱包流水；会话扣费时同时写入 session_id / session_no 便于对账。
type WalletTransaction struct {
	ID                int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID            int64     `gorm:"index;not null" json:"userId"`
	Type              string    `gorm:"size:16;not null;index" json:"type"`
	AmountCents       int64     `gorm:"not null" json:"amountCents"`
	BalanceAfterCents int64     `gorm:"not null" json:"balanceAfterCents"`
	Remark            string    `gorm:"size:255" json:"remark"`
	SessionID         int64     `gorm:"index" json:"sessionId"`
	SessionNo         string    `gorm:"size:32;index" json:"sessionNo"`
	CreatedAt         time.Time `gorm:"index" json:"createdAt"`
}

func (WalletTransaction) TableName() string { return "wallet_transactions" }

// Game 游戏库条目；price_per_minute_cents 为每分钟单价（分）。
type Game struct {
	ID                  int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name                string    `gorm:"uniqueIndex;size:64;not null" json:"name"`
	Category            string    `gorm:"size:32;index" json:"category"`
	Cover               string    `gorm:"size:512" json:"cover"`
	Description         string    `gorm:"size:1024" json:"description"`
	Publisher           string    `gorm:"size:128" json:"publisher"`
	Platform            string    `gorm:"size:32" json:"platform"`
	PricePerMinuteCents int64     `gorm:"not null;default:0" json:"pricePerMinuteCents"`
	Status              string    `gorm:"size:16;not null;default:on;index" json:"status"`
	Sort                int       `gorm:"not null;default:0" json:"sort"`
	Tags                string    `gorm:"size:255" json:"-"`
	CreatedAt           time.Time `json:"createdAt"`
	UpdatedAt           time.Time `json:"updatedAt"`
}

func (Game) TableName() string { return "games" }

// Node 串流节点；active_sessions 是当前并发路数，必须小于 capacity 才能分配新会话。
type Node struct {
	ID   int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	Name string `gorm:"uniqueIndex;size:64;not null" json:"name"`
	// AgentKey node-agent 的节点标识（对应其配置 NodeID，如 node-1）；心跳接口按它定位节点。
	// 允许为空；非空时的唯一性由管理端 handler 校验（SQLite 唯一索引无法容纳多个空串）。
	AgentKey string `gorm:"column:agent_key;size:64;index" json:"agentKey"`
	// AgentTokenHash 节点独立令牌的 SHA-256（hex，64 字符），只存哈希、不存明文。
	// 管理端只写不读：写入用 agentToken，读取只暴露 hasAgentToken。
	AgentTokenHash string `gorm:"column:agent_token_hash;size:64;index" json:"-"`
	Region         string `gorm:"size:32;index" json:"region"`
	Host           string `gorm:"size:128" json:"host"`
	AgentPort      int    `gorm:"not null;default:0" json:"agentPort"`
	// AgentURL 节点 node-agent 的 HTTP 地址，例如 http://10.0.0.8:9100；
	// 为空表示该节点未接入虚拟机池，创建会话时保持旧行为。
	AgentURL string `gorm:"column:agent_url;size:255" json:"agentUrl"`
	Status   string `gorm:"size:16;not null;default:online;index" json:"status"`
	Capacity int    `gorm:"not null;default:8" json:"capacity"`
	// ActiveSessions 控制面权威并发（预占 + 运行中），只由 reserveNode/settleAndClose 修改。
	ActiveSessions int `gorm:"not null;default:0" json:"activeSessions"`
	// ReportedActiveSessions node-agent 心跳上报的已分配 VM 数，仅用于对账展示，不参与调度。
	ReportedActiveSessions int        `gorm:"column:reported_active_sessions;not null;default:0" json:"reportedActiveSessions"`
	GPUModel               string     `gorm:"column:gpu_model;size:64" json:"gpuModel"`
	GPUCount               int        `gorm:"column:gpu_count;not null;default:1" json:"gpuCount"`
	LastHeartbeatAt        *time.Time `json:"lastHeartbeatAt"`
	CreatedAt              time.Time  `json:"createdAt"`
	UpdatedAt              time.Time  `json:"updatedAt"`
}

func (Node) TableName() string { return "nodes" }

// Image PC Farm 镜像：system 是系统母盘（VHDX），game 是游戏层增量盘，parent_id 指向 system 镜像。
// path 记录母盘在节点上的绝对路径（约定 C:\cg\images\<image>\system.vhdx），size_gb 为镜像占用空间。
type Image struct {
	ID        int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	Name      string    `gorm:"uniqueIndex;size:64;not null" json:"name"`
	Kind      string    `gorm:"size:16;not null;default:system;index" json:"kind"`
	Version   string    `gorm:"size:32" json:"version"`
	ParentID  int64     `gorm:"column:parent_id;index;not null;default:0" json:"parentId"`
	Path      string    `gorm:"size:512" json:"path"`
	SizeGb    int       `gorm:"column:size_gb;not null;default:0" json:"sizeGb"`
	Status    string    `gorm:"size:16;not null;default:building;index" json:"status"`
	Notes     string    `gorm:"size:512" json:"notes"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"-"`
}

func (Image) TableName() string { return "images" }

// DeployTask 部署任务：管理端登记“把某个镜像下发到某个节点”，node-agent 轮询领取并回报进度。
// node_name / image_name 在创建时快照，之后节点或镜像改名不影响历史任务的可读性。
type DeployTask struct {
	ID         int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	NodeID     int64      `gorm:"column:node_id;index;not null" json:"nodeId"`
	NodeName   string     `gorm:"column:node_name;size:64" json:"nodeName"`
	ImageID    int64      `gorm:"column:image_id;index;not null" json:"imageId"`
	ImageName  string     `gorm:"column:image_name;size:64" json:"imageName"`
	Action     string     `gorm:"size:16;not null;default:reinstall" json:"action"`
	Status     string     `gorm:"size:16;not null;default:pending;index" json:"status"`
	Progress   int        `gorm:"not null;default:0" json:"progress"`
	Message    string     `gorm:"size:255" json:"message"`
	CreatedAt  time.Time  `json:"createdAt"`
	UpdatedAt  time.Time  `json:"-"`
	StartedAt  *time.Time `gorm:"column:started_at" json:"startedAt"`
	FinishedAt *time.Time `gorm:"column:finished_at" json:"finishedAt"`
}

func (DeployTask) TableName() string { return "deploy_tasks" }

// Unfinished 是否处于未完成状态，用于“同一节点同时只允许 1 个未完成任务”的约束判断。
func (d *DeployTask) Unfinished() bool {
	return d.Status == DeployPending || d.Status == DeployRunning
}

// Session 串流会话。游戏名、节点名、单价在创建时快照，后续改价/改名不影响历史会话。
type Session struct {
	ID        int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	SessionNo string `gorm:"uniqueIndex;size:32;not null" json:"sessionNo"`
	UserID    int64  `gorm:"index;not null" json:"userId"`
	GameID    int64  `gorm:"index;not null" json:"gameId"`
	GameName  string `gorm:"size:64" json:"gameName"`
	NodeID    int64  `gorm:"index;not null" json:"nodeId"`
	NodeName  string `gorm:"size:64" json:"nodeName"`
	// VMName 节点 node-agent 分配的虚拟机名；为空表示未走虚拟机池。
	VMName string `gorm:"column:vm_name;size:64" json:"vmName"`
	// EstimatedReadySeconds 池空排队时的预计就绪秒数（用于创建中状态展示）。
	EstimatedReadySeconds int        `gorm:"column:estimated_ready_seconds;not null;default:0" json:"estimatedReadySeconds"`
	Status                string     `gorm:"size:16;not null;default:creating;index" json:"status"`
	Quality               string     `gorm:"size:16" json:"quality"`
	PricePerMinuteCents   int64      `gorm:"not null;default:0" json:"pricePerMinuteCents"`
	PrepaidCents          int64      `gorm:"not null;default:0" json:"prepaidCents"`
	AuthorizedMinutes     int        `gorm:"not null;default:30" json:"authorizedMinutes"`
	BilledMinutes         int        `gorm:"not null;default:0" json:"billedMinutes"`
	BilledCents           int64      `gorm:"not null;default:0" json:"billedCents"`
	UsedSeconds           int64      `gorm:"not null;default:0" json:"usedSeconds"`
	StartedAt             time.Time  `json:"startedAt"`
	EndedAt               *time.Time `json:"endedAt"`
	LastHeartbeatAt       *time.Time `json:"lastHeartbeatAt"`
	AgentToken            string     `gorm:"size:512" json:"-"`
	LastRTTMs             float64    `gorm:"column:last_rtt_ms;not null;default:0" json:"lastRttMs"`
	LastFPS               float64    `gorm:"column:last_fps;not null;default:0" json:"lastFps"`
	LastBitrateKbps       float64    `gorm:"column:last_bitrate_kbps;not null;default:0" json:"lastBitrateKbps"`
	LastPacketLoss        float64    `gorm:"column:last_packet_loss;not null;default:0" json:"lastPacketLoss"`
	LastError             string     `gorm:"size:255" json:"lastError"`
	CreatedAt             time.Time  `json:"createdAt"`
	UpdatedAt             time.Time  `json:"updatedAt"`
}

func (Session) TableName() string { return "sessions" }

// Active 是否处于可计费的活跃状态（心跳 / 停止只对活跃会话生效）。
func (s *Session) Active() bool {
	return s.Status == SessionRunning || s.Status == SessionArrears
}

// Terminal 是否已终态（closed / failed），终态会话只能查看不能操作。
func (s *Session) Terminal() bool {
	return s.Status == SessionClosed || s.Status == SessionFailed
}

// ParseTags 把逗号分隔的标签串解析为切片，兼容中英文逗号与顿号，并去重。
func ParseTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	})
	seen := make(map[string]struct{}, len(fields))
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if _, dup := seen[f]; dup {
			continue
		}
		seen[f] = struct{}{}
		out = append(out, f)
	}
	return out
}

// JoinTags 把标签切片拼成逗号分隔的存储串。
func JoinTags(tags []string) string {
	cleaned := make([]string, 0, len(tags))
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	return strings.Join(cleaned, ",")
}
