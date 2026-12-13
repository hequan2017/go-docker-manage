# 云游戏控制面 API（control :8090）

所有响应统一 `{ "code": 0, "msg": "ok", "data": ... }`；错误时 code 非 0，HTTP 状态 400/401/403/404/409/502。
鉴权：`Authorization: Bearer <JWT>`；JWT claims：`uid`、`username`、`role`（user/admin）、`exp`。
金额单位一律**分**（int64）。

## 1. 认证

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | /api/auth/register | `{username,password,nickname}`，注册即送 ¥50 演示余额 |
| POST | /api/auth/login | `{username,password}` → `{token, user}` |
| GET | /api/me | 当前用户 + 余额 |

`user`：`{id,username,nickname,role,status,balanceCents,frozenCents,createdAt}`。

## 2. 游戏库

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/games | 只返回上架游戏；可选 `category`、`keyword` |
| GET | /api/games/{id} | 详情 |

`game`：`{id,name,category,cover,description,publisher,platform,pricePerMinuteCents,status,sort,tags}`。
`cover` 可为空，客户端用渐变色 + 首字兜底。

## 3. 会话

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | /api/sessions | `{gameId,quality}` → 创建会话，返回播放令牌 |
| GET | /api/sessions?status=&limit= | 我的会话 |
| GET | /api/sessions/{id} | 详情 |
| POST | /api/sessions/{id}/heartbeat | `{rttMs,fps,bitrateKbps,packetLoss}`，客户端每 10s 调 |
| POST | /api/sessions/{id}/stop | 主动结束 |
| POST | /api/sessions/{id}/ticket | 重连：重新签发播放令牌 |

创建成功 data：

```json
{
  "session": {"id":1,"sessionNo":"CG202612130001","gameId":3,"gameName":"原神","nodeId":1,"status":"running","quality":"1080p60","pricePerMinuteCents":6,"startedAt":"..."},
  "stream": {"wsUrl":"ws://127.0.0.1:8443/ws","token":"...","iceServers":[{"urls":["stun:stun.l.google.com:19302"]}]},
  "remainingSeconds": 1800
}
```

心跳 data：`{session, remainingSeconds, shouldStop}`。`shouldStop=true` 时客户端应主动 stop。

### 计费与状态

- 创建时校验余额 ≥ 30 分钟费用（预授权），不扣款；
- 心跳按“已过整分钟数”逐分钟扣款，写钱包流水；余额不足 → `status=arrears`、`shouldStop=true`；
- 停止时按 `ceil(usedSeconds/60)` 结算，补扣差额；
- `lastHeartbeatAt` 超过 90 秒，后台协程自动结算并置 `closed`；
- 状态机：`creating → running → closing → closed`，异常为 `failed`，欠费为 `arrears`。

`session`：`{id,sessionNo,userId,gameId,gameName,nodeId,nodeName,status,quality,pricePerMinuteCents,
prepaidCents,billedCents,usedSeconds,startedAt,endedAt,lastHeartbeatAt,lastError}`。

## 4. 钱包

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/wallet | 余额 + 流水（最近 50 条） |
| POST | /api/wallet/recharge | `{amountCents}`，演示充值 |

## 5. 管理后台（role=admin）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/admin/stats | 在线会话、今日会话、今日收入、用户数、节点在线数、平均时长 |
| GET/POST | /api/admin/games | 列表（含下架）/新建 |
| PUT/DELETE | /api/admin/games/{id} | 更新/删除 |
| GET/POST | /api/admin/nodes | 列表/新建 |
| PUT/DELETE | /api/admin/nodes/{id} | 更新/删除 |
| POST | /api/admin/nodes/{id}/health | 探测节点（TCP 连接 host:port） |
| GET | /api/admin/sessions?status= | 全部会话 |
| POST | /api/admin/sessions/{id}/kill | 强制结束 |
| GET | /api/admin/sessions/{id}/agent-command | 返回启动 agent 的命令行（含令牌） |
| GET | /api/admin/users | 用户列表 |
| PUT | /api/admin/users/{id} | `{status,role}` |
| POST | /api/admin/users/{id}/wallet | `{amountCents,remark}` 调账 |
| GET | /api/admin/orders?limit= | 计费流水（会话扣费） |

`node`：`{id,name,region,host,agentPort,status,capacity,activeSessions,gpuModel,gpuCount,lastHeartbeatAt}`。

## 6. 与 signaling 的集成

控制面与 signaling 共享密钥，**本地签发**令牌，不依赖 signaling 在线：
`Stream.Secret` 必须与 signaling 的 `Auth.Secret` 一致；payload/签名规则见 `docs/protocol.md`。
创建会话时为 agent、player 各签一枚令牌，agent 令牌存库（用于启动命令），
player 令牌随 `stream` 返回；`ticket` 接口重新签发。
`Signaling.BaseURL` 仅用于生成给客户端的 ws 地址，不参与令牌签发。

## 7. 种子数据

- 管理员 `admin / admin123`；演示用户 `demo / demo123`，余额 ¥200。
- 3 个节点：华东-1、华北-1、华南-1，各 8 路容量，`status=online`。
- 8 款游戏，覆盖 moba/fps/rpg/racing/sports/casual，价格 4–20 分/分钟。

## 8. 配置（etc/control.yaml）

画质档位：`720p60`、`1080p60`、`2k60`、`2k144`、`4k60`、`4k144`（4K144 目标 80Mbps）。

```yaml
Name: cloudgame-control
ListenOn: 0.0.0.0:8090
NodeAgent:
  Enabled: false          # 开启后建会话会向节点的 agentUrl 申请预热 VM
  ImageID: win11-base
  TimeoutMs: 5000
  PollIntervalMs: 2000
  ReadyTimeoutSeconds: 90
DB:
  Path: data/control.db
Auth:
  Secret: dev-control-jwt-secret
  ExpireSeconds: 604800
Signaling:
  BaseURL: ws://127.0.0.1:8443/ws
Stream:
  Secret: dev-stream-secret
  PreAuthorizeMinutes: 30
BootstrapAdmin:
  Username: admin
  Password: admin123
```
## 9. PC Farm 镜像与部署

镜像登记、批量重装任务、节点代理领取/回报接口见 `docs/pc-farm-api.md`（同样挂载在 control :8090）。