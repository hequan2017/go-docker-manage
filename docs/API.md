# GPU 容器云 API 契约

本文档是前端（Vue3）与 gateway 之间的稳定契约。所有业务接口返回统一响应体：

```json
{ "code": 0, "msg": "ok", "data": <payload> }
```

非 0 `code` 表示业务错误，HTTP 状态码同步为 400/401/403/404/409/500。前端 axios 拦截器应直接取 `data`。
除 `/api/health`、`/api/auth/register`、`/api/auth/login` 外，全部接口需要：

`Authorization: Bearer <token>`

角色：`user`（普通用户）、`admin`（管理员）。管理员接口（`/api/admin/**`）仅 `admin` 可访问，普通用户返回 403。

金额字段统一为 **分（cents，整数）**；前端展示时除以 100，保留两位小数，前缀 `¥`。

## 1. 认证与用户

### POST /api/auth/register（公开）
```json
{ "username": "alice", "password": "alice123", "nickname": "Alice" }
```
返回 `{ "userId": 2, "username": "alice", "nickname": "Alice", "role": "user" }`。

### POST /api/auth/login（公开）
```json
{ "username": "admin", "password": "admin123" }
```
返回：
```json
{
  "token": "<jwt>",
  "expiresAt": 1760000000,
  "user": { "userId": 1, "username": "admin", "nickname": "Administrator", "role": "admin" }
}
```

### GET /api/user/info
返回 `{ "userId", "username", "nickname", "role", "status", "createdAt" }`。

### PUT /api/user/password
```json
{ "oldPassword": "alice123", "newPassword": "alice456" }
```
返回 `null`。

## 2. GPU 套餐（用户侧）

### GET /api/plans
返回在售套餐数组：
```json
[{
  "id": 1, "name": "RTX 4090 · 24G 单卡",
  "gpuModel": "RTX 4090", "gpuCount": 1,
  "cpuCores": 8, "memoryMb": 32768,
  "pricePerHourCents": 500, "image": "pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime",
  "stock": 4, "nodeId": 1, "nodeName": "gpu-node-1",
  "status": "active", "description": "适合推理与微调", "createdAt": "2026-12-13 10:00:00"
}]
```

### GET /api/plans/:planId
返回单个套餐对象。

## 3. 钱包

### GET /api/wallet
返回 `{ "userId": 2, "balanceCents": 10000, "totalRechargeCents": 20000, "totalConsumeCents": 10000 }`。

### POST /api/wallet/recharge
```json
{ "amountCents": 10000 }
```
返回钱包对象。演示环境为模拟支付，立即到账；金额范围 100 ~ 50000000。

### GET /api/wallet/transactions?limit=50
返回流水数组（按时间倒序）：
```json
[{
  "id": 1, "userId": 2, "type": "recharge",
  "amountCents": 10000, "balanceAfterCents": 10100,
  "remark": "在线充值（模拟支付）", "orderId": 0,
  "createdAt": "2026-12-13 10:00:00"
}]
```
`type`：`recharge` / `consume` / `refund` / `adjust`。`amountCents` 正数为入账，负数为出账。

## 4. GPU 实例（订单）

订单状态：
- `provisioning` 创建中
- `running` 运行中
- `stopped` 已停止（仍保留容器与 GPU 配额，停止期间不计费）
- `closed` 已释放
- `failed` 创建失败（已自动退款）

订单对象：
```json
{
  "id": 1, "orderNo": "GPU202612131030001234",
  "userId": 2, "planId": 1, "planName": "RTX 4090 · 24G 单卡",
  "gpuModel": "RTX 4090", "gpuCount": 1, "cpuCores": 8, "memoryMb": 32768,
  "pricePerHourCents": 500, "image": "pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime",
  "nodeId": 1, "nodeName": "gpu-node-1", "containerId": "abc123...",
  "name": "my-train", "status": "running",
  "prepaidCents": 500, "finalCents": 0, "usedSeconds": 0,
  "startedAt": "2026-12-13 10:30:00", "stoppedAt": "",
  "createdAt": "2026-12-13 10:30:00"
}
```

### POST /api/orders
创建并启动 GPU 实例。先预扣 1 小时费用，容器创建失败会自动退款。
```json
{ "planId": 1, "name": "my-train" }
```
返回订单对象（通常已为 `running`）。余额不足 → 409；套餐无库存 → 409；镜像/节点错误 → 502。

### GET /api/orders?status=&limit=20&offset=0
返回 `{ "total": 3, "items": [ <订单对象> ] }`。`status` 可省略。

### GET /api/orders/:orderId
返回订单对象；只能访问自己的订单。

### POST /api/orders/:orderId/start
启动已停止实例，返回订单对象。

### POST /api/orders/:orderId/stop
停止实例（暂停计费），返回订单对象。

### DELETE /api/orders/:orderId
释放实例并结算。返回：
```json
{ "order": <订单对象>, "refundCents": 300, "extraCents": 0 }
```
按实际使用秒数向上取整到小时、最低 1 小时结算；多退少补。余额不足补扣时返回 409，需先充值。

### GET /api/orders/:orderId/logs?tail=200
返回日志字符串。

### GET /api/orders/:orderId/stats
返回 `{ "cpuPercent", "memUsageMb", "memLimitMb", "netRxMb", "netTxMb", "pids" }`。

## 5. 管理后台

### GET /api/admin/dashboard
```json
{
  "userTotal": 12, "nodeTotal": 2, "nodeHealthy": 2,
  "planTotal": 4, "orderTotal": 9, "runningOrders": 3,
  "revenueCents": 25600, "todayRevenueCents": 3200,
  "containerTotal": 11, "containerRunning": 6, "imageTotal": 7,
  "nodes": [{
    "id": 1, "name": "gpu-node-1", "status": "healthy",
    "gpuModel": "RTX 4090", "gpuCount": 8,
    "containers": 3, "running": 2, "images": 7, "error": ""
  }]
}
```

### GET /api/admin/monitor

实时监控快照（管理端）。聚合各节点 Docker `/info`、运行容器 stats、镜像数量、GPU 配额与订单状态。

```json
{
  "generatedAt": "2026-12-13 11:15:45",
  "cluster": {
    "nodeTotal": 1, "nodeHealthy": 1,
    "containerTotal": 7, "containerRunning": 4, "imageTotal": 8,
    "cpuPercent": 1.98, "cpuCores": 4,
    "memUsedMb": 655.25, "memTotalMb": 8192,
    "gpuTotal": 8, "gpuAllocated": 2, "gpuUtilizationPercent": 25,
    "orderRunning": 1, "orderStopped": 0, "orderProvisioning": 0,
    "planTotal": 2
  },
  "nodes": [{
    "id": 1, "name": "mock-node-1", "status": "healthy",
    "gpuModel": "RTX 4090", "gpuCount": 8,
    "gpuAllocated": 2, "gpuUtilizationPercent": 25,
    "cpuPercent": 1.98, "cpuCores": 4,
    "memUsedMb": 655.25, "memTotalMb": 8192,
    "netRxMb": 65.5, "netTxMb": 26.2, "pids": 53,
    "containersTotal": 7, "containersRunning": 4, "images": 8,
    "dockerVersion": "27.3.1", "error": ""
  }],
  "alerts": [
    { "level": "info", "title": "运行状态良好", "message": "所有节点健康,资源余量充足", "target": "" }
  ]
}
```

`level`：`critical` / `warning` / `info`。告警由节点健康、GPU 超卖/售罄、监控查询失败、套餐库存与创建中实例推导，不依赖第三方监控系统。

### 用户管理
- `GET /api/admin/users?page=1&pageSize=20&keyword=` → `{ "total": 12, "items": [User] }`
- `POST /api/admin/users`：`{ username, password, nickname, role }`，返回 User
- `PUT /api/admin/users/:userId`：`{ nickname?, role?, status? }`，返回 User；不能修改自己
- `POST /api/admin/users/:userId/reset-password`：`{ password }`，返回 null
- `POST /api/admin/users/:userId/wallet`：`{ amountCents, remark }`，返回钱包对象；金额可正可负，扣减后不得为负

User：`{ "userId", "username", "nickname", "role", "status", "createdAt" }`，`status` 为 `active` / `disabled`。

### GPU 套餐管理
- `GET /api/admin/plans` → 全部套餐（含下线）
- `POST /api/admin/plans`
- `PUT /api/admin/plans/:planId`
- `DELETE /api/admin/plans/:planId`（存在未释放订单时 409）

创建/更新请求：
```json
{
  "name": "A100 · 40G 单卡", "gpuModel": "A100", "gpuCount": 1,
  "cpuCores": 8, "memoryMb": 32768, "pricePerHourCents": 1200,
  "image": "pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime",
  "stock": 4, "nodeId": 1, "status": "active", "description": "训练/推理"
}
```
`status`：`active` / `offline`。

### 订单管理
- `GET /api/admin/orders?status=&keyword=&page=1&pageSize=20` → `{ "total", "items": [订单对象] }`
- `DELETE /api/admin/orders/:orderId` 强制释放（管理员，忽略余额不足，尽力扣除余额），返回同用户删除结算结构。

### 节点管理
- `GET /api/admin/nodes` → 节点数组
- `POST /api/admin/nodes`：`{ name, host, dockerApiUrl, description, gpuModel, gpuCount }`
- `PUT /api/admin/nodes/:nodeId`：同上字段（name 可选）
- `DELETE /api/admin/nodes/:nodeId`
- `POST /api/admin/nodes/:nodeId/health` → `{ ok, message, dockerVersion }`

Node：`{ id, name, host, dockerApiUrl, status, description, gpuModel, gpuCount, createdAt }`。

### 容器 / 镜像（管理员运维）
- `GET /api/admin/nodes/:nodeId/containers?all=1` → ContainerItem 数组
- `POST /api/admin/nodes/:nodeId/containers`（可选，手动建容器）
- `POST /api/admin/nodes/:nodeId/containers/:containerId/:action`（start/stop/restart）
- `DELETE /api/admin/nodes/:nodeId/containers/:containerId?force=1`
- `GET /api/admin/nodes/:nodeId/containers/:containerId/logs?tail=200`
- `GET /api/admin/nodes/:nodeId/containers/:containerId/stats`
- `GET /api/admin/nodes/:nodeId/images`
- `POST /api/admin/nodes/:nodeId/images/pull`：`{ ref }`
- `DELETE /api/admin/nodes/:nodeId/images?ref=&force=`

ContainerItem：`{ id, name, image, state, status, createdAt, command, ports: [{ host, container, protocol }] }`。
ImageItem：`{ id, repoTags, size, sizeText, created }`。

## 6. 演示账号与种子数据
- 管理员：`admin / admin123`（user-rpc 启动时自动确保存在，可通过配置覆盖）。
- 普通用户：通过注册页创建；`deploy/scripts` 的初始化脚本会创建演示用户 `demo / demo123` 并充值。
- 演示套餐由 `scripts/bootstrap-api.sh` 在 mock 节点创建后生成，可通过后台修改。