package types

import "fmt"

// Body 统一响应体
type Body struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data,omitempty"`
}

// ---------- auth / user ----------

type RegisterReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nickname string `json:"nickname,optional"`
}

type LoginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type UserBrief struct {
	UserId   int64  `json:"userId"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
	Role     string `json:"role"`
}

type LoginResp struct {
	Token     string    `json:"token"`
	ExpiresAt int64     `json:"expiresAt"`
	User      UserBrief `json:"user"`
}

type UserInfoResp struct {
	UserBrief
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
}

type ChangePasswordReq struct {
	OldPassword string `json:"oldPassword"`
	NewPassword string `json:"newPassword"`
}

// ---------- node ----------

type CreateNodeReq struct {
	Name         string `json:"name"`
	Host         string `json:"host,optional"`
	DockerApiUrl string `json:"dockerApiUrl"`
	Description  string `json:"description,optional"`
	GpuModel     string `json:"gpuModel,optional"`
	GpuCount     int    `json:"gpuCount,optional"`
}

type UpdateNodeReq struct {
	NodeId       int64  `path:"nodeId"`
	Name         string `json:"name,optional"`
	Host         string `json:"host,optional"`
	DockerApiUrl string `json:"dockerApiUrl,optional"`
	Description  string `json:"description,optional"`
	GpuModel     string `json:"gpuModel,optional"`
	GpuCount     int    `json:"gpuCount,optional"`
}

type Node struct {
	Id           int64  `json:"id"`
	Name         string `json:"name"`
	Host         string `json:"host"`
	DockerApiUrl string `json:"dockerApiUrl"`
	Status       string `json:"status"`
	Description  string `json:"description"`
	GpuModel     string `json:"gpuModel"`
	GpuCount     int    `json:"gpuCount"`
	CreatedAt    string `json:"createdAt"`
}

type NodeIDPathReq struct {
	NodeId int64 `path:"nodeId"`
}

type HealthResp struct {
	Ok            bool   `json:"ok"`
	Message       string `json:"message"`
	DockerVersion string `json:"dockerVersion"`
}

// ---------- GPU 套餐 ----------

type Plan struct {
	Id                int64  `json:"id"`
	Name              string `json:"name"`
	GpuModel          string `json:"gpuModel"`
	GpuCount          int    `json:"gpuCount"`
	CpuCores          int    `json:"cpuCores"`
	MemoryMb          int64  `json:"memoryMb"`
	PricePerHourCents int64  `json:"pricePerHourCents"`
	Image             string `json:"image"`
	Stock             int    `json:"stock"`
	NodeId            int64  `json:"nodeId"`
	NodeName          string `json:"nodeName"`
	Status            string `json:"status"`
	Description       string `json:"description"`
	CreatedAt         string `json:"createdAt"`
}

type CreatePlanReq struct {
	Name              string `json:"name"`
	GpuModel          string `json:"gpuModel"`
	GpuCount          int    `json:"gpuCount"`
	CpuCores          int    `json:"cpuCores"`
	MemoryMb          int64  `json:"memoryMb"`
	PricePerHourCents int64  `json:"pricePerHourCents"`
	Image             string `json:"image"`
	Stock             int    `json:"stock"`
	NodeId            int64  `json:"nodeId"`
	Status            string `json:"status,optional"`
	Description       string `json:"description,optional"`
}

type UpdatePlanReq struct {
	PlanId            int64  `path:"planId"`
	Name              string `json:"name"`
	GpuModel          string `json:"gpuModel"`
	GpuCount          int    `json:"gpuCount"`
	CpuCores          int    `json:"cpuCores"`
	MemoryMb          int64  `json:"memoryMb"`
	PricePerHourCents int64  `json:"pricePerHourCents"`
	Image             string `json:"image"`
	Stock             int    `json:"stock"`
	NodeId            int64  `json:"nodeId"`
	Status            string `json:"status,optional"`
	Description       string `json:"description,optional"`
}

type PlanIDPathReq struct {
	PlanId int64 `path:"planId"`
}

// ---------- 钱包 ----------

type Wallet struct {
	UserId             int64 `json:"userId"`
	BalanceCents       int64 `json:"balanceCents"`
	TotalRechargeCents int64 `json:"totalRechargeCents"`
	TotalConsumeCents  int64 `json:"totalConsumeCents"`
}

type RechargeReq struct {
	AmountCents int64 `json:"amountCents"`
}

type Transaction struct {
	Id                int64  `json:"id"`
	UserId            int64  `json:"userId"`
	Type              string `json:"type"`
	AmountCents       int64  `json:"amountCents"`
	BalanceAfterCents int64  `json:"balanceAfterCents"`
	Remark            string `json:"remark"`
	OrderId           int64  `json:"orderId"`
	CreatedAt         string `json:"createdAt"`
}

type TransactionListReq struct {
	Limit int `form:"limit,optional"`
}

// ---------- GPU 实例订单 ----------

type Order struct {
	Id                int64  `json:"id"`
	OrderNo           string `json:"orderNo"`
	UserId            int64  `json:"userId"`
	PlanId            int64  `json:"planId"`
	PlanName          string `json:"planName"`
	GpuModel          string `json:"gpuModel"`
	GpuCount          int    `json:"gpuCount"`
	CpuCores          int    `json:"cpuCores"`
	MemoryMb          int64  `json:"memoryMb"`
	PricePerHourCents int64  `json:"pricePerHourCents"`
	Image             string `json:"image"`
	NodeId            int64  `json:"nodeId"`
	NodeName          string `json:"nodeName"`
	ContainerId       string `json:"containerId"`
	Name              string `json:"name"`
	Status            string `json:"status"`
	PrepaidCents      int64  `json:"prepaidCents"`
	FinalCents        int64  `json:"finalCents"`
	UsedSeconds       int64  `json:"usedSeconds"`
	StartedAt         string `json:"startedAt"`
	StoppedAt         string `json:"stoppedAt"`
	CreatedAt         string `json:"createdAt"`
	LastError         string `json:"lastError,omitempty"`
}

type CreateOrderReq struct {
	PlanId int64  `json:"planId"`
	Name   string `json:"name,optional"`
}

type OrderIDPathReq struct {
	OrderId int64 `path:"orderId"`
}

type OrderLogsReq struct {
	OrderId int64 `path:"orderId"`
	Tail    int64 `form:"tail,optional"`
}

type OrderListReq struct {
	Status string `form:"status,optional"`
	Limit  int    `form:"limit,optional"`
	Offset int    `form:"offset,optional"`
}

type OrderListResp struct {
	Total int64   `json:"total"`
	Items []Order `json:"items"`
}

type DeleteOrderResp struct {
	Order       Order  `json:"order"`
	RefundCents int64  `json:"refundCents"`
	ExtraCents  int64  `json:"extraCents"`
	Warning     string `json:"warning,omitempty"`
}

// ---------- 管理后台:用户 ----------

type ListUsersReq struct {
	Page     int    `form:"page,optional"`
	PageSize int    `form:"pageSize,optional"`
	Keyword  string `form:"keyword,optional"`
}

type UserItem struct {
	UserId    int64  `json:"userId"`
	Username  string `json:"username"`
	Nickname  string `json:"nickname"`
	Role      string `json:"role"`
	Status    string `json:"status"`
	CreatedAt string `json:"createdAt"`
}

type ListUsersResp struct {
	Total int64      `json:"total"`
	Items []UserItem `json:"items"`
}

type CreateUserReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nickname string `json:"nickname,optional"`
	Role     string `json:"role,optional"`
}

type UpdateUserReq struct {
	UserId   int64  `path:"userId"`
	Nickname string `json:"nickname,optional"`
	Role     string `json:"role,optional"`
	Status   string `json:"status,optional"`
}

type UserIDPathReq struct {
	UserId int64 `path:"userId"`
}

type ResetPasswordReq struct {
	UserId   int64  `path:"userId"`
	Password string `json:"password"`
}

type AdjustWalletReq struct {
	UserId      int64  `path:"userId"`
	AmountCents int64  `json:"amountCents"`
	Remark      string `json:"remark,optional"`
}

// ---------- 管理后台:订单 ----------

type AdminOrderListReq struct {
	Status   string `form:"status,optional"`
	Keyword  string `form:"keyword,optional"`
	Page     int    `form:"page,optional"`
	PageSize int    `form:"pageSize,optional"`
}

// ---------- container ----------

type ContainerListReq struct {
	NodeId int64 `path:"nodeId"`
	All    bool  `form:"all,optional"`
}

type PortItem struct {
	Host      string `json:"host"`
	Container string `json:"container"`
	Protocol  string `json:"protocol"`
}

type ContainerItem struct {
	Id        string     `json:"id"`
	Name      string     `json:"name"`
	Image     string     `json:"image"`
	State     string     `json:"state"`
	Status    string     `json:"status"`
	CreatedAt string     `json:"createdAt"`
	Command   string     `json:"command"`
	Ports     []PortItem `json:"ports"`
}

type CreateContainerReq struct {
	NodeId int64         `path:"nodeId"`
	Name   string        `json:"name,optional"`
	Image  string        `json:"image"`
	Env    []string      `json:"env,optional"`
	Ports  []PortBinding `json:"ports,optional"`
}

type PortBinding struct {
	HostPort      string `json:"hostPort"`
	ContainerPort string `json:"containerPort"`
	Protocol      string `json:"protocol,optional"`
}

type CreateContainerResp struct {
	ContainerId string `json:"containerId"`
}

type ContainerActionReq struct {
	NodeId      int64  `path:"nodeId"`
	ContainerId string `path:"containerId"`
	Action      string `path:"action"` // start|stop|restart
}

type ContainerLogsReq struct {
	NodeId      int64  `path:"nodeId"`
	ContainerId string `path:"containerId"`
	Tail        int64  `form:"tail,optional"`
	Timestamps  bool   `form:"timestamps,optional"`
}

type ContainerStatsReq struct {
	NodeId      int64  `path:"nodeId"`
	ContainerId string `path:"containerId"`
}

type ContainerStatsResp struct {
	CpuPercent float64 `json:"cpuPercent"`
	MemUsageMb float64 `json:"memUsageMb"`
	MemLimitMb float64 `json:"memLimitMb"`
	NetRxMb    float64 `json:"netRxMb"`
	NetTxMb    float64 `json:"netTxMb"`
	Pids       int64   `json:"pids"`
}

type RemoveContainerReq struct {
	NodeId      int64  `path:"nodeId"`
	ContainerId string `path:"containerId"`
	Force       bool   `form:"force,optional"`
}

// ---------- image ----------

type ImageItem struct {
	Id       string   `json:"id"`
	RepoTags []string `json:"repoTags"`
	Size     int64    `json:"size"`
	SizeText string   `json:"sizeText"`
	Created  string   `json:"created"`
}

type PullImageReq struct {
	NodeId int64  `path:"nodeId"`
	Ref    string `json:"ref"`
}

type PullImageResp struct {
	Status string `json:"status"`
}

type RemoveImageReq struct {
	NodeId int64  `path:"nodeId"`
	Ref    string `form:"ref"`
	Force  bool   `form:"force,optional"`
}

// ---------- dashboard ----------

type NodeBrief struct {
	Id         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	GpuModel   string `json:"gpuModel"`
	GpuCount   int    `json:"gpuCount"`
	Containers int    `json:"containers"`
	Running    int    `json:"running"`
	Images     int    `json:"images"`
	Error      string `json:"error,omitempty"`
}

type DashboardResp struct {
	UserTotal         int64       `json:"userTotal"`
	NodeTotal         int         `json:"nodeTotal"`
	NodeHealthy       int         `json:"nodeHealthy"`
	PlanTotal         int64       `json:"planTotal"`
	OrderTotal        int64       `json:"orderTotal"`
	RunningOrders     int64       `json:"runningOrders"`
	RevenueCents      int64       `json:"revenueCents"`
	TodayRevenueCents int64       `json:"todayRevenueCents"`
	ContainerTotal    int         `json:"containerTotal"`
	ContainerRunning  int         `json:"containerRunning"`
	ImageTotal        int         `json:"imageTotal"`
	Nodes             []NodeBrief `json:"nodes"`
}

// ---------- 管理后台:监控中心 ----------

type ClusterMonitor struct {
	NodeTotal             int     `json:"nodeTotal"`
	NodeHealthy           int     `json:"nodeHealthy"`
	ContainerTotal        int     `json:"containerTotal"`
	ContainerRunning      int     `json:"containerRunning"`
	ImageTotal            int     `json:"imageTotal"`
	CpuPercent            float64 `json:"cpuPercent"`
	CpuCores              int     `json:"cpuCores"`
	MemUsedMb             float64 `json:"memUsedMb"`
	MemTotalMb            float64 `json:"memTotalMb"`
	GpuTotal              int     `json:"gpuTotal"`
	GpuAllocated          int     `json:"gpuAllocated"`
	GpuUtilizationPercent float64 `json:"gpuUtilizationPercent"`
	OrderRunning          int64   `json:"orderRunning"`
	OrderStopped          int64   `json:"orderStopped"`
	OrderProvisioning     int64   `json:"orderProvisioning"`
	PlanTotal             int     `json:"planTotal"`
}

type NodeMonitor struct {
	Id                    int64   `json:"id"`
	Name                  string  `json:"name"`
	Status                string  `json:"status"`
	GpuModel              string  `json:"gpuModel"`
	GpuCount              int     `json:"gpuCount"`
	GpuAllocated          int     `json:"gpuAllocated"`
	GpuUtilizationPercent float64 `json:"gpuUtilizationPercent"`
	CpuPercent            float64 `json:"cpuPercent"`
	CpuCores              int     `json:"cpuCores"`
	MemUsedMb             float64 `json:"memUsedMb"`
	MemTotalMb            float64 `json:"memTotalMb"`
	NetRxMb               float64 `json:"netRxMb"`
	NetTxMb               float64 `json:"netTxMb"`
	Pids                  int64   `json:"pids"`
	ContainersTotal       int     `json:"containersTotal"`
	ContainersRunning     int     `json:"containersRunning"`
	Images                int     `json:"images"`
	DockerVersion         string  `json:"dockerVersion"`
	Error                 string  `json:"error,omitempty"`
}

type MonitorAlert struct {
	Level   string `json:"level"` // critical / warning / info
	Title   string `json:"title"`
	Message string `json:"message"`
	Target  string `json:"target,omitempty"`
}

type MonitorResp struct {
	GeneratedAt string         `json:"generatedAt"`
	Cluster     ClusterMonitor `json:"cluster"`
	Nodes       []NodeMonitor  `json:"nodes"`
	Alerts      []MonitorAlert `json:"alerts"`
}

// HumanSize 字节数转可读文本
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
