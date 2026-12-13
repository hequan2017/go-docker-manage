# 安全与上线检查

> 结论：功能链路已跑通，但仓库默认值只适合开发。上线前必须替换密钥、关闭演示入口、限制管理端口。
> 详细审查见 [go-review.md](go-review.md) 与 [cpp-review.md](cpp-review.md)。

## 1. 必须注入的密钥

| 变量 | 作用 | 默认（仅开发） |
|---|---|---|
| `CG_ENV` | 设为 `production` 时拒绝仓库默认密钥并退出 | 空 |
| `CG_JWT_SECRET` | 控制面 JWT | `dev-control-jwt-secret` |
| `CG_STREAM_SECRET` | agent/player 串流令牌；signaling 与控制面必须一致 | `dev-stream-secret` |
| `CG_NODE_TOKEN` | 控制面调用 node-agent 管理接口的共享令牌；也是节点未配置独立令牌时的开发兜底 | `dev-node-token` |
| `CG_CONTROL_KEY` | signaling 的 `/api/token`、`/api/ice` | `dev-control-key` |
| `CG_ICE_SERVERS` | control/signaling 下发的 STUN/TURN 列表（JSON 数组）；空 = 沿用 YAML | 空 |

```bash
export CG_ENV=production
export CG_JWT_SECRET=$(openssl rand -hex 32)
export CG_STREAM_SECRET=$(openssl rand -hex 32)
export CG_NODE_TOKEN=$(openssl rand -hex 32)
# signaling 进程同时需要：
export CG_CONTROL_KEY=$(openssl rand -hex 32)
# control 与 signaling 需要同一份 TURN 列表；空字符串表示沿用 YAML：
export CG_ICE_SERVERS='[{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}]'
```

注意：`CG_STREAM_SECRET` 必须同时给 control 与 signaling；两边不一致的表现是所有播放端 401。

`CG_ICE_SERVERS` 的值必须是 JSON 数组，每项的 `urls` 不能为空，URL scheme 只允许
`stun` / `turn` / `turns`；非法值会让 control 与 signaling 启动时直接退出并打印中文原因。
TURN 凭据用 coturn 的长期凭证（静态用户名密码，即 `username` + `credential`，与
`TURN_USER` / `TURN_PASSWORD` 对应）；`TURN_SECRET`（static-auth-secret）临时凭证需要
服务端按 HMAC 现算，当前 control/signaling 还不支持。空字符串不覆盖，YAML 仍是默认值。

节点独立令牌不通过环境变量注入，而是在管理后台为每个节点生成/重置（write-only `agentToken`，
数据库只存 SHA-256）。生产要求所有节点都配置独立令牌；`CG_NODE_TOKEN` 只保留为开发兜底与控制面
主动调用 node-agent 管理接口（node-agent 的 `APIToken`）使用。

## 2. 必须关闭的演示入口

| 配置 | 生产值 | 说明 |
|---|---|---|
| `Wallet.DemoRecharge` | `false` | 关闭 `POST /api/wallet/recharge`，接真实支付回调 |
| `BootstrapAdmin.Password` | 强密码 | 首次启动创建；已存在不会覆盖，需自行改密 |
| 注册赠送 | 评估关闭 | 当前注册送 ¥50，见 `registerBonusCents` |
| `signaling /api/token` | 生产禁用或加网络白名单 | 持有 `CG_CONTROL_KEY` 可为任意会话签令牌 |

## 3. 网络边界

| 端口 | 暴露面 | 建议 |
|---|---|---|
| 8090 control | 公网/内网 | 只经反代暴露 `/api` 与 `/player/`，上 TLS |
| 8443 signaling | 玩家可达 | 上 TLS（wss），限制来源；TURN 另行部署 |
| 8091 node-agent | 仅控制面 | 内网 ACL + `APIToken`；不要直接暴露公网 |
| UDP 媒体段 | 玩家可达 | 防火墙放通整段，按需限制 |

## 4. 已完成的加固

- JWT/串流/节点密钥与 ICE 列表支持环境变量注入；`CG_ENV=production` 拒绝默认值。
- node-agent 非回环监听必须设置 `APIToken`，默认只监听 `127.0.0.1`。
- 演示充值可配置关闭。
- 节点心跳不再覆盖控制面的 `active_sessions`，改为 `reported_active_sessions` 对账。
- 节点令牌按节点独立：数据库只存 `agent_token_hash`，领取任务忽略 query `nodeId`、回报校验任务归属、心跳校验路径 nodeKey 与令牌节点一致，跨节点访问一律 403。
- 节点未配置独立令牌时回退全局 `NodeAgent.Token`（仅开发），启动与请求均打 `[安全警告]`；全局令牌不能操作已配置独立令牌的节点。
- 回收协程带心跳 cutoff 条件更新，避免误杀刚心跳的会话。
- 欠费立即结算停机，不再零扣费长跑。
- 创建会话校验「已预授权总额 + 本次 ≤ 余额」，并限制单用户并发（默认 2）。
- 部署任务校验节点在线、镜像 ready、action 与镜像类型匹配。
- 串流令牌实现合并为 `pkg/streamtoken`，control 与 signaling 同源。

## 5. 仍建议排期

| 风险 | 现状 | 建议 |
|---|---|---|
| agent 令牌在 guest 命令行可见 | launch 通过 argv 传 token | 改环境变量/一次性文件/握手 |
| 控制面分配超时导致 VM 滞留 | node-agent 侧 allocated 租约 | 按 sessionId 反查释放 + 租约回收 |
| 串流令牌放 URL query | 可能进日志/历史 | 改首帧 hello 或子协议头 |
| SQLite 单机单连接 | 计费正确性依赖串行 | 换 PG/MySQL，补条件更新幂等 |

## 6. 上线前检查清单

- [ ] `CG_ENV=production` 且四个密钥均为随机值
- [ ] control 与 signaling 的 `CG_STREAM_SECRET` 一致
- [ ] control 与 signaling 的 `CG_ICE_SERVERS`（或 YAML `IceServers`）一致，TURN 凭证正确
- [ ] `Wallet.DemoRecharge=false`，支付回调幂等
- [ ] 8091 仅内网可达，`APIToken` 已设置
- [ ] 每个节点都已在管理端配置独立节点令牌（列表显示“已配置”），且 node-agent `Token` 与之一致
- [ ] 用节点 A 的令牌请求节点 B 的领取/回报/心跳均返回 403
- [ ] 8443 使用 wss，证书有效
- [ ] 管理员密码已改，演示账号已禁用
- [ ] 节点 `agentKey` 与 node-agent `NodeID` 一致，心跳 30s 内
- [ ] 备份 `control.db` 与镜像库
- [ ] 压测：并发心跳、停止/kill 竞态、SQLite 锁
