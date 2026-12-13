# 云游戏控制面（Go + SQLite，:8090）

控制面是云游戏平台的共同后端：管理后台、Windows/macOS 登录端、Web 播放器都通过它完成
账号、游戏库、会话、计费与运营管理。HTTP 使用标准库 `net/http`（Go 1.22 路由语法），
存储为单机 SQLite（GORM + `glebarez/sqlite`，纯 Go 无 CGO），不依赖 signaling 在线即可创建会话。

- 监听：`0.0.0.0:8090`（`etc/control.yaml` 可改）
- 数据库：`data/control.db`（相对进程工作目录，启动自动建库、AutoMigrate、幂等种子）
- 金额单位：**分（int64）**，接口里没有浮点金额
- 统一响应：`{"code":0,"msg":"ok","data":...}`，错误时 HTTP 状态取错误码前三位

## 目录结构

| 路径 | 说明 |
|---|---|
| `main.go` | 入口：加载配置 → 打开 SQLite → 种子 → 启动 HTTP 与 90 秒超时回收协程 |
| `etc/control.yaml` | 本地配置（端口、DB、JWT、信令、令牌密钥、播放页、CORS、种子） |
| `internal/config` | 配置结构与默认值、校验 |
| `internal/store` | 模型、SQLite 连接/迁移、幂等种子（`models.go` / `db.go` / `seed.go`） |
| `internal/stream` | agent/player 令牌签发（与 signaling 同格式）、画质档位、agent 启动命令 |
| `internal/api` | 路由、中间件（CORS/日志/panic/鉴权）、认证/游戏/会话/钱包/管理端 handler |

```
cloudgame/control
├── main.go
├── etc/control.yaml
├── internal
│   ├── config/config.go
│   ├── store/{models.go,db.go,seed.go}
│   ├── stream/{token.go,command.go}
│   └── api/{server.go,response.go,middleware.go,auth.go,games.go,sessions.go,wallet.go,
│            admin.go,admin_users.go,node_vm.go,node_heartbeat.go,node_agent.go}
└── README.md
```

## 快速启动

```bash
# 编译 / 静态检查
go build ./cloudgame/control/...
go vet ./cloudgame/control/...

# 启动（仓库根目录执行；工作目录决定 data/ 与 WebPlayer.Dir 的相对位置）
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml

# 健康检查 / 播放页
curl http://127.0.0.1:8090/api/health
open http://127.0.0.1:8090/player/
```

首次启动（幂等种子）：

- 管理员 `admin / admin123`
- 演示用户 `demo / demo123`，余额 **20000 分（¥200）**
- 3 个节点：华东-1 / 华北-1 / 华南-1，各 8 路容量，`status=online`
- 8 款游戏：moba/fps/rpg/racing/sports/casual，单价 4–20 分/分钟，`cover` 留空

种子不会覆盖后台改过的密码、价格、节点状态；游戏上下架旧值 `on/off` 会在启动时迁移为 `online/offline`。

## 配置（etc/control.yaml）

| 键 | 默认 | 说明 |
|---|---|---|
| `ListenOn` | `0.0.0.0:8090` | HTTP 监听地址 |
| `DB.Path` | `data/control.db` | SQLite 文件，目录不存在会自动创建 |
| `Auth.Secret` / `Auth.ExpireSeconds` | `dev-control-jwt-secret` / 7 天 | 登录 JWT（HS256）；`CG_JWT_SECRET` 可覆盖，生产禁止默认值 |
| `Signaling.BaseURL` | `ws://127.0.0.1:8443/ws` | 仅用于下发 ws 地址，不参与签发 |
| `Stream.Secret` | `dev-stream-secret` | **必须与 signaling 的 `Auth.Secret` 一致**；`CG_STREAM_SECRET` 可覆盖 |
| `Stream.PreAuthorizeMinutes` | 30 | 预授权窗口（分钟），最小值 5 |
| `Stream.TokenTTLSeconds` | 7200 | agent/player 令牌有效期，最小值 600 |
| `NodeAgent.Token` | `dev-node-token` | 调用节点 node-agent 管理接口时携带的共享令牌（`X-Node-Token`，对应 node-agent 的 `APIToken`）；也是节点未配置独立令牌时的开发兜底；`CG_NODE_TOKEN` 可覆盖 |
| `Wallet.DemoRecharge` | `false` | 演示充值接口开关；`etc/control.yaml` 显式置 true 便于开发，关闭时接口返回 403「演示充值已关闭」 |
| `MaxSessionsPerUser` | `2` | 单用户同时存在的未结算会话上限（creating/running/arrears），超限返回 409 |
| `NodeAgent.Enabled` | `false` | 开启后创建会话自动申请预热 VM；关闭时保持“创建即 running”的旧行为 |
| `NodeAgent.LaunchAgent` | `true` | 分配 VM 成功后自动调用 node-agent 在 guest 内拉起 cg-agent；仅 `Enabled=true` 时生效，设为 `false` 回到管理端手动下发 agent 命令 |
| `NodeAgent.ImageID` | `win11-base` | 申请虚拟机使用的系统镜像标识 |
| `NodeAgent.TimeoutMs` | `5000` | 调用节点分配/查询/释放接口的超时（毫秒） |
| `NodeAgent.PollIntervalMs` | `2000` | 202 排队后的状态轮询间隔（毫秒，最小 200） |
| `NodeAgent.ReadyTimeoutSeconds` | `90` | 排队等待就绪的最长时间，超时置 failed 并释放节点 |
| `WebPlayer.Dir` | `cloudgame/web-player` | 静态播放页目录，缺失时 `/player/` 返回 404 并打印提示 |
| `CORS.AllowedOrigins` | `localhost:5173`、`127.0.0.1:5173` | 管理后台开发服务器来源 |
| `IceServers` | Google STUN | 随 `stream` 与 `ticket` 下发给播放端；可用 `CG_ICE_SERVERS`（JSON 数组）覆盖 |
| `BootstrapAdmin` | `admin/admin123` | 启动时确保存在且为可用管理员 |
| `Seed.EnableDemo` / `DemoBalanceCents` | `true` / `20000` | 演示账号与初始余额 |

密钥与 ICE 注入：`CG_JWT_SECRET` / `CG_STREAM_SECRET` / `CG_NODE_TOKEN` 非空时覆盖配置文件同名项；
`CG_ICE_SERVERS` 非空时按 JSON 数组覆盖 `IceServers`（空字符串保留 YAML 默认值，`[]` 表示显式清空）；
`CG_ENV=production`（兼容 `prod`）时只要还有一项密钥是仓库默认值就拒绝启动并退出，
非生产环境仍在使用默认值时启动打 `[安全警告]` 日志。配置结构不因注入而改变。

TURN 注入示例（control 与 signaling 必须配同一份）：

```bash
export CG_ICE_SERVERS='[{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}]'
```

值必须是 JSON 数组；每项 `urls` 不能为空，scheme 只允许 `stun` / `turn` / `turns`，
非法值启动时直接退出并打印中文原因。TURN 凭据用 coturn 的长期凭证（静态用户名密码，
`username` / `credential` 对应 `TURN_USER` / `TURN_PASSWORD`）；
`TURN_SECRET`（static-auth-secret）临时凭证需要服务端按 HMAC 现算，当前不支持。

## HTTP 接口

完整契约见 [`../docs/control-api.md`](../docs/control-api.md)，实现包含全部接口，另有：

- `GET /api/health`：进程 + SQLite 健康检查
- `GET /`：服务简介；未注册路径统一返回 JSON 404
- `GET /player`、`GET /player/`：静态播放页（见下）

分组概览：

| 分组 | 接口 |
|---|---|
| 认证 | `POST /api/auth/register`、`POST /api/auth/login`、`GET /api/me` |
| 游戏库 | `GET /api/games?category=&keyword=`、`GET /api/games/{id}`（公开只读） |
| 会话 | `POST /api/sessions`、`GET /api/sessions`、`GET /api/sessions/{id}`、`POST /{id}/heartbeat`、`POST /{id}/stop`、`POST /{id}/ticket` |
| 钱包 | `GET /api/wallet`、`POST /api/wallet/recharge` |
| 管理端 | `stats`、`games` CRUD、`nodes` CRUD + `/{id}/health` + `/{id}/pool`、`sessions` + `kill` + `agent-command`、`users` + `PUT` + `wallet`、`orders` |
| 节点心跳 | `POST /api/admin/nodes/{nodeKey}/heartbeat`（node-agent 调用，`Authorization: Bearer <该节点独立令牌>`，不走 JWT） |

`GET /api/admin/stats` 的字段：`onlineSessions`、`todaySessions`、`todayRevenueCents`、`userCount`、
`onlineNodes`、`nodeCount`、`gameCount`、`avgDurationSeconds`。

管理端列表接口（`games/nodes/sessions/users/orders/images/deploy-tasks`）支持可选分页：
`?page=1&pageSize=20`（`page` 从 1 开始，`pageSize` 默认 20、上限 100，非法值返回 400）。
带 `page` 时返回 `{"items":[...],"total":N,"page":1,"pageSize":20}`，`total` 使用同一过滤条件统计；
不带 `page` 时保持原有数组响应（`sessions/orders/deploy-tasks` 仍支持旧 `limit`），
供总览、下拉选项等需要全量的调用方继续使用。过滤条件（`status/keyword/category/kind/nodeId`）与分页同时生效。

## 关键设计

### 1. 鉴权与密码

- 注册校验用户名 `^[A-Za-z0-9_]{3,32}$`、密码 6–64 位；密码只存 bcrypt 哈希，任何接口都不返回。
- 登录签发 HS256 JWT，claims `uid/username/role/exp`；`role` 只作展示，鉴权时每次回查数据库，
  因此管理员降级或账号禁用会立即生效（不依赖令牌过期）。
- 管理端路由额外要求 `role=admin`；普通用户访问后台返回 403。

### 2. 串流令牌（本地签发，不依赖 signaling）

格式与 `docs/protocol.md` 第 2 节、`app/signaling/internal/token` 完全一致：

```
base64url(payload_json) + "." + base64url(HMAC-SHA256(Stream.Secret, base64url(payload_json)))
payload = {"sid":"<sessionNo>","role":"agent|player","exp":<unix 秒>}
```

- 创建会话时为 agent、player 各签一枚，`sid` 使用 `sessionNo`（与信令 `hello.sessionId` 对齐）。
- agent 令牌存 `sessions.agent_token`，供管理端生成启动命令；player 令牌随 `stream.token` 返回。
- `ticket` 与 `agent-command` 都按当前时间重新签发，TTL 取 `Stream.TokenTTLSeconds`。
- `wsUrl` 只下发 `Signaling.BaseURL`，令牌单独给，便于播放端拼 `?token=`。
- 控制面不 import signaling 的 internal 包，保留同格式实现；改协议时两处必须同步（见风险）。

### 3. 节点选择与并发占用

候选条件：`status=online AND active_sessions < capacity`。排序：

1. **同 region 优先**：请求体 `region` → 该用户上一次会话所在节点的 region → 不限；
2. 负载比 `activeSessions/capacity` 低者优先（交叉相乘比较，无浮点）；
3. 并发数少者、ID 小者兜底。

占用用条件 UPDATE（`WHERE active_sessions < capacity`）并重试 3 次；无候选返回 **409 / code 40902**。
关闭会话（用户停止、管理员 kill、超时回收）统一 `active_sessions - 1`，不会扣成负数。

### 4. 计费与状态机

状态：`creating → running → closing → closed`，异常 `failed`，欠费 `arrears`。
接入虚拟机池后（`NodeAgent.Enabled=true` 且节点配置 `agentUrl`），创建会话先进入 `creating`：
节点池命中（200）立即转 `running`，池空排队（202）轮询到虚拟机 ready/allocated 后才转 `running` 并开始计费；
未接入时保持旧的“创建即 running”行为。

- **预授权**：创建时校验 `该用户所有未结算会话的 prepaidCents 之和 + 本次预授权 ≤ 余额`，
  **不冻结、不扣款**；不足返回 409 / code 40901。同一用户未结算会话数超过
  `MaxSessionsPerUser`（默认 2）返回 409 / code 40900。
- **心跳计费**：`ceil(usedSeconds/60)` 得到应计分钟数，只对新增分钟扣费，写 `consume` 流水；
  余额不足时扣到 0、置 `arrears` 并**立即结算关闭**（`status=closed`、`shouldStop=true`），
  同时释放节点并发，不再允许欠费长跑。
- **滚动预授权**：窗口用尽且余额仍够再买一个 30 分钟窗口时自动延长（`prepaidCents` 累加），
  否则 `remainingSeconds=0`、`shouldStop=true`。
- **停止结算**：`ceil(usedSeconds/60) × 单价` 与已扣金额的差额补扣；欠费无法补扣时仍关闭，
  并在 `lastError` 里说明“结算时余额不足，存在欠费”。
- **超时回收**：后台协程每 10 秒扫描，`COALESCE(last_heartbeat_at, started_at)` 超过 90 秒的
  `running/arrears` 会话按停止流程自动结算并置 `closed`，原因写进 `lastError`。
  结算用条件 UPDATE 抢占（`WHERE status IN (...) AND COALESCE(last_heartbeat_at, started_at) < cutoff`），
  扫描与结算之间心跳恢复的会话会被跳过，不会误杀。
- `stop` / `kill` 幂等：结算前先做条件状态更新，影响行数为 0 时跳过扣费与并发释放；
  已终态会话再调用直接返回当前会话，不会重复扣费。

会话号：`CG + yyyyMMdd + 4 位当日序号`（如 `CG202612130001`），写入串行化 + 唯一索引保证不重号。

### 5. 静态播放页与 CORS

`GET /player/` 用 `http.FileServer` 提供 `WebPlayer.Dir`（默认 `cloudgame/web-player`），
`GET /player` 301 到 `/player/`。目录不存在时返回 404，并在启动日志和每次请求日志里提示构建播放器。

CORS 放行配置里的来源（默认两个 5173 开发地址），预检 `OPTIONS` 直接 204，
允许 `Authorization, Content-Type` 头与 `GET/POST/PUT/DELETE/OPTIONS`。

### 6. 管理端 agent 启动命令

`GET /api/admin/sessions/{id}/agent-command` 按会话画质档位生成：

```
cg-agent.exe --signaling ws://127.0.0.1:8443/ws --session CG202612130001 --token <agentToken> --width 1920 --height 1080 --fps 60 --bitrate 15000
```

画质档位：`720p60`(1280×720/8M)、`1080p60`(1920×1080/15M，默认)、`2k60`(2560×1440/20M)、`2k144`(2560×1440/30M)、`4k60`(3840×2160/40M)、`4k144`(3840×2160/80M)。
每次取命令都会重新签发 agent 令牌并更新数据库。

### 7. SQLite 并发

`SetMaxOpenConns(1)` + WAL + `busy_timeout=5000`：SQLite 同一时刻只允许一个写事务，单连接把
心跳计费、停止结算、超时回收之间的写竞争彻底串行化，避免 `SQLITE_BUSY`。读多写少的演示/单机场景足够，
生产多副本应换 PostgreSQL/MySQL。

### 8. 节点虚拟机池接入（node-agent）

节点新增两个字段（管理端 `POST/PUT /api/admin/nodes` 接受并原样返回）：

- `agentUrl`：node-agent 的 HTTP 地址（如 `http://10.0.0.8:9100`），空表示未接入虚拟机池。
- `agentKey`（`column:agent_key`，size 64，索引）：node-agent 的 NodeID（如 `node-1`），心跳按它
  定位节点；空允许，非空时由管理端保证唯一（只允许字母、数字、点、下划线和连字符，最长 64）。

创建会话的编排：

1. 原有校验、30 分钟预授权、节点并发占用不变；插入会话后若 `NodeAgent.Enabled=true` 且节点
   `agentUrl` 非空，则 `POST {agentUrl}/api/vms {sessionId,imageId,gameId}`，超时 `NodeAgent.TimeoutMs`。
2. **200**：先写 `vmName` 再调用 launch（见 8.2），成功才置 `status=running`、`startedAt=now`（开始计费）。
3. **202**：写 `vmName`、`status=creating`、`estimatedReadySeconds`，后台协程每 `PollIntervalMs`
   查询 `GET {agentUrl}/api/vms`；找到该 `vmName` 且状态为 `ready/allocated` 后先 launch，
   成功再置 `running`、`startedAt=now`。超过 `ReadyTimeoutSeconds` 置 `failed` 并释放节点并发
   （兜底协程也会清理进程重启后遗留的 `creating` 会话）。
4. 分配失败：网络错误 / 超时 / 5xx / 响应不可解析时，节点可能已完成分配但控制面没拿到 `vmName`，
   先用 `sessionNo` 调 `POST {agentUrl}/api/vms/release-by-session {"sessionId":...,"reset":true}`
   兜底回收（best effort，固定 3 秒超时，失败只记日志），再置 `failed`、释放节点并发、返回
   **502 / code 50200**，不产生扣费。节点明确 4xx 拒绝（池满/池未配置）不会留下已分配实例，不调用兜底。
5. 停止 / 管理员 kill / 90 秒心跳超时统一结算后，异步 `POST {agentUrl}/api/vms/{vmName}/release`
   `{"reset":true}`；释放失败只记日志，不影响会话关闭。202 轮询超时、launch 失败且会话没有
   `vmName` 时，额外按 `sessionNo` 调一次 `release-by-session`；节点侧幂等，与按名释放重复也安全。

#### 8.1 节点心跳

`POST /api/admin/nodes/{nodeKey}/heartbeat`

- Header `Authorization: Bearer <该节点独立令牌>`：控制面先按令牌 SHA-256 哈希定位节点；未配置/不匹配
  一律 **401 / code 40100**（该接口不走管理端 JWT，由 node-agent 调用）。
- `nodeKey` 必须是令牌对应节点的数字 ID、`agent_key` 或 `name`，否则 **403 / code 40300**；
  仅全局 `NodeAgent.Token` 回退模式才按 key 查节点（目标节点已配置独立令牌时仍拒绝）。
- Body `{"activeSessions":2,"capacity":8,"status":"degraded"}`；三个字段都可选，未传保持原值。
  `status` 只接受 `online/degraded/offline`（`degraded` 不参与新会话调度），`capacity` 需在 1-1000，
  `activeSessions` 不能为负；每次心跳更新 `lastHeartbeatAt`。成功返回 `{"node":{...}}`。
- **心跳只写 `reported_active_sessions`（响应字段 `reportedActiveSessions`）**，不覆盖控制面权威的
  `active_sessions`：活跃会话数仍以控制面预占/结算为准，避免“已预占但 VM 未分配”窗口把并发改回 0 导致超卖。
- 心跳失败不影响会话；管理端节点列表同时展示权威并发 `activeSessions` 与节点自报
  `reportedActiveSessions`，可据此做对账告警。

#### 8.2 在 guest 内自动拉起 agent

`NodeAgent.Enabled=true` 且 `NodeAgent.LaunchAgent=true`（默认 true）时，控制面在 VM 分配成功后调用：

`POST {agentUrl}/api/vms/{vmName}/launch`，超时取 `NodeAgent.TimeoutMs` 与 20 秒的较大值
（node-agent 默认在 guest 内等待 15 秒）：

```json
{
  "sessionNo": "CG202612130001",
  "signalingUrl": "ws://10.0.0.5:8443/ws",
  "token": "<session.AgentToken>",
  "width": 1920, "height": 1080, "fps": 60, "bitrateKbps": 15000,
  "gameId": "3",
  "force": false
}
```

- `token` 用会话创建时签发的 agent 令牌；`width/height/fps/bitrateKbps` 取画质档位。
- **200** 路径：VM 分配后先记录 `vmName` 再 launch，成功才转 `running`；失败 → 会话 `failed`、
  异步释放 VM、节点并发减一、返回 **502 / code 50200**（不产生扣费）。
- **202** 路径：轮询到 VM `ready/allocated` 后先 launch，成功才转 `running`；失败走同一套回滚，
  因创建响应已返回，失败原因写入 `lastError`。
- 幂等由 node-agent 负责（同一 VM、同一 sessionNo 已在运行返回 `already:true`），控制面每个会话只调用一次。
- `LaunchAgent=false` 或未启用 `NodeAgent`：保持原行为，由管理端复制 `agent-command` 手动执行。

`sessionView` 增加 `vmName` 与 `estimatedReadySeconds`（排队中按创建时间递减，就绪后归零）；
管理端会话列表另附节点 `agentKey`，方便直接对应 node-agent 的 NodeID。
`GET /api/admin/nodes/{id}/pool` 并发代理节点 `GET /api/pool` 与 `GET /api/vms`（各 3 秒超时），
返回 `{"pool":<池汇总>,"items":[<虚拟机明细>],"total":N}`；任一上游失败或节点未配置 `agentUrl`
统一返回 502 + 中文原因。

## 与管理后台 / 播放器的契约对齐

- 游戏状态统一用 `online/offline`（管理后台 `isOnlineStatus` 识别）；管理接口也接受 `on/off` 输入并归一化。
- `stats` 使用 `onlineNodes` 等管理后台直接读取的键名，另附 `nodeCount/gameCount` 便于展示。
- 节点探测返回 `{ok,reachable,latencyMs,message,node}`，管理后台无需额外适配。
- 播放页地址形如 `/player/?ws=<wsUrl>&token=<playerToken>&session=<sessionNo>`，
  与 `cloudgame/web-player` 的入参一致；`sessionNo` 同时是信令令牌里的 `sid`。

## 验证记录

`go build ./cloudgame/control/...`、`go vet ./cloudgame/control/...` 均通过。

`go test ./cloudgame/control/...` 覆盖分配超时兜底：用 httptest 假 node-agent 模拟“节点已分配但
响应晚于控制面超时”，断言分配失败被判定为结果不确定、控制面随后收到 `release-by-session` 且
节点池恢复 `ready`；同时覆盖 4xx 不触发兜底、`failCreatingSession` 在 `vmName` 为空时按
`sessionNo` 回收、202 轮询超时同时触发按名与按会话释放。

实际启动 `go run ./cloudgame/control -f cloudgame/control/etc/control.yaml`，用 curl 走完整链路。
验证过程中曾有一个同仓库调试 mock 临时占用 8090 的 IPv4 回环，那一轮请求走 `http://[::1]:8090`
（服务监听 `0.0.0.0:8090`，IPv4/IPv6 双栈可达）；mock 退出后又用 `http://127.0.0.1:8090`
复验了健康检查、游戏列表、登录与播放页，均正常：

```text
登录 admin            -> code=0, user={id:1, username:admin, role:admin, status:active}
新建游戏              -> code=0, {id:9, name:"云端测试游戏", status:"online", price:7, tags:["moba","测试"]}
登录 demo + /api/me   -> code=0, balanceCents=20000
游戏列表?keyword=云端 -> code=0, count=4（新建游戏 + 描述含“云端”的种子游戏）
创建会话              -> status=running, sessionNo=CG202612130001, node=华东-1, quality=1080p60,
                         price=7, prepaidCents=210, remainingSeconds=1800,
                         stream.wsUrl=ws://127.0.0.1:8443/ws, stream.token=eyJzaWQ...（player 令牌）
心跳(1s)              -> status=running, usedSeconds=1, billedCents=7, lastFps=59.8, lastRttMs=8.4,
                         remainingSeconds=1799, shouldStop=false
ticket                -> 重新签发 player 令牌，expiresAt=+2h
停止                  -> status=closed, usedSeconds=1, billedCents=7, remainingSeconds=0
我的会话              -> count=1, {sessionNo:CG202612130001, status:closed, billedCents:7}
管理端 stats          -> {onlineSessions:0, todaySessions:1, todayRevenueCents:7, userCount:2,
                         onlineNodes:3, nodeCount:3, gameCount:9, avgDurationSeconds:1}
agent-command         -> cg-agent.exe --signaling ... --session CG202612130001 --token eyJzaWQ... \
                         --width 1920 --height 1080 --fps 60 --bitrate 15000
管理端 sessions/users -> 会话含 username=arrears_test/demo；余额扣到 19993
管理端 orders         -> {username:demo, sessionNo:CG202612130001, amountCents:-7,
                         remark:"会话 CG202612130001 第 1 分钟扣费"}
节点 health           -> ok=false, reachable=false, message="TCP 连接失败: ... 9301: connection refused"
                         （种子节点没有真实 agent，属预期；随后已恢复 online）
钱包 / 充值           -> balanceCents 19993 → 20993
无令牌 /api/me        -> HTTP 401；错误密码 -> 401；普通用户访问后台 -> 403
CORS 预检             -> Access-Control-Allow-Origin: http://localhost:5173,
                         Allow-Methods: GET, POST, PUT, DELETE, OPTIONS
GET /player/          -> HTTP 200（cloudgame/web-player 已存在）
```

补充边界验证：

```text
余额不足预授权        -> HTTP 409, code=40901, "余额不足：30 分钟预授权需要 ¥2.10，当前余额 ¥0.00"
全部节点离线          -> HTTP 409, code=40902, "没有可用节点：无在线且未满容量的节点"
心跳时余额为 0        -> status=arrears, shouldStop=true, lastError="余额不足，已转入欠费"
欠费会话 stop         -> status=closed, lastError="用户主动结束；结算时余额不足，存在欠费"
心跳超时(97s 未心跳)  -> 后台协程自动 closed, usedSeconds=97,
                         lastError="心跳超时自动结算；结算时余额不足，存在欠费"，节点并发归零
非法画质 / 非法单价   -> HTTP 400, code=40000
```

### 节点虚拟机池验证（Enabled=true，/tmp fake node-agent）

`go build ./...`、`go vet ./cloudgame/control/...` 均通过；默认配置（`NodeAgent.Enabled=false`）
下用独立端口与临时库跑 `cloudgame/tools/e2e`（signaling 在 8443），11 项检查全部通过：

```text
go run ./cloudgame/tools/e2e -control http://127.0.0.1:18090
  PASS admin/demo 登录、游戏列表、创建会话、agent 令牌
  PASS agent/player 入房、SDP/ICE/22 字节输入帧透传
  PASS 心跳计费、停止并结算
  结果：全部通过
```

再用 `/tmp/cg-fake/fakeagent.go` 模拟 node-agent（200 命中 / 202 排队并在两次 GET 后 allocated /
500 失败 / 202 永不 ready），控制面开 `Enabled=true`、`PollIntervalMs=300`、`ReadyTimeoutSeconds=4`，
通过管理端给节点配置 `agentUrl` 后验证：

```text
PUT /api/admin/nodes/1 {"agentUrl":"http://127.0.0.1:19100"} -> 返回 agentUrl，配置生效
GET /api/admin/nodes/1/pool -> 原样返回 {"code":0,...,"data":{"nodeName":"fake-node",...}}
200 路径：创建会话 -> status=running、vmName=fake-vm-2；stop 后 fake 收到
          POST /api/vms/fake-vm-2/release {"reset":true}
202 路径：创建响应 status=creating、vmName=fake-vm-3、estimatedReadySeconds=3；
          creating 心跳 -> status=creating、billedCents=0、usedSeconds=0、shouldStop=false；
          轮询后 -> status=running、startedAt 更新；stop 后释放该 VM
500 路径：POST /api/sessions -> HTTP 502 code=50200，会话入库 failed，
          节点 activeSessions 0 -> 0（无泄漏）
超时路径：202 后 VM 一直 creating -> 4 秒后 status=failed、lastError="等待节点虚拟机就绪超时"，
          节点 activeSessions 0 -> 0
```

### 节点心跳与 guest agent 自动拉起验证（/tmp fake node-agent）

`go build ./...`、`go vet ./cloudgame/control/...` 通过；默认 `NodeAgent.Enabled=false` 时用
`cloudgame/tools/e2e` 跑全链路 11 项全部 PASS（signaling 18443、控制面 18090、临时库）。
另外用 `/tmp/cg-verify/fakeagent.go`（可控 200/202 分配与 launch 成功/失败，记录 launch 请求体与
release 调用）在 18091 验证 `Enabled=true, LaunchAgent=true`，18092 验证 `LaunchAgent=false`，
43 项检查全部通过：

```text
节点 agentKey：PUT/GET 节点返回 agentKey；重复 agentKey -> 409；创建节点接受 agentKey
心跳：无令牌/错误令牌 -> 401；数字 ID / agentKey(node-1) / name(华东-1) 均可定位；
      degraded 与 capacity 生效并刷新 lastHeartbeatAt，上报的 activeSessions 写入 reportedActiveSessions；
      非法 status -> 400；未知节点 -> 404
200 分配 + launch 成功：会话 running、vmName=fake-vm-1；
      node-agent 收到 POST /api/vms/fake-vm-1/launch：
      {"sessionNo":"CG...","signalingUrl":"ws://127.0.0.1:18443/ws","token":"<agent 令牌>",
       "width":3840,"height":2160,"fps":60,"bitrateKbps":40000,"gameId":"1","force":false}
200 分配 + launch 失败：HTTP 502 code=50200 "节点拉起 guest agent 失败（HTTP 500）：...",
      会话 failed、lastError 记录原因、vmName 保留、节点 activeSessions 0、fake 收到 release {"reset":true}
202 排队 + launch 成功：创建返回 creating + estimatedReadySeconds；轮询到 allocated 后先 launch 再 running；
      停止后释放 VM
202 排队 + launch 失败：响应仍是 creating，异步轮询后会话 failed、lastError 记录原因、并发归零、VM 释放
LaunchAgent=false：创建即 running（200 分配），fake 的 launch 调用数保持 0
```

管理端会话列表返回节点 `agentKey`；`GET /api/admin/nodes` 直接返回 `agentKey`/`agentUrl`、
控制面权威的 `activeSessions` 以及心跳上报的 `reportedActiveSessions`/`capacity`/`status`/`lastHeartbeatAt`。

### 上线前安全与计费加固验证（2026-12-13）

`gofmt -l cloudgame/control` 无输出，`go build ./...`、`go vet ./cloudgame/control/...` 均通过；
默认 `NodeAgent.Enabled=false` 下 `cloudgame/tools/e2e` 11 项全部 PASS。

```text
CG_ENV=production + 默认密钥      -> 进程退出："生产环境（CG_ENV=production）禁止使用仓库默认密钥：..."
CG_ENV=production + 三个密钥环境变量 -> 正常启动（证明 CG_JWT_SECRET/CG_STREAM_SECRET/CG_NODE_TOKEN 生效）
非生产 + 默认密钥                 -> 启动打印 3 条 [安全警告]，服务正常
Wallet.DemoRecharge=false         -> POST /api/wallet/recharge HTTP 403 code=40300 "演示充值已关闭"
节点心跳上报 activeSessions=5     -> 节点 activeSessions 不变（0），reportedActiveSessions=5
节点池代理（fake /api/pool + /api/vms）-> {"pool":{...ready:2...},"items":[2 台],"total":2}
节点池上游不可达                  -> HTTP 502 "请求节点虚拟机池失败：... connection refused"
单用户第 3 个未结算会话           -> HTTP 409 code=40900 "每位用户同时最多 2 个未结算会话..."
余额 ¥2.00 已有 1 个会话(预授权 ¥1.20) -> 第 2 个 HTTP 409 code=40901 "...预授权 ¥1.20，本次还需 ¥1.20..."
余额扣到 0 后心跳                 -> shouldStop=true、status=closed、lastError="余额不足，已强制停机；..."
                                    节点 activeSessions 归零
并发两次 stop / kill              -> 都返回 closed、consume 流水只 1 条、节点并发只减 1
90 秒无心跳                       -> janitor 带 cutoff 条件结算 closed "心跳超时自动结算"，并发归零
部署任务：offline 节点 / building 镜像 / reinstall+game / update+system -> 均 HTTP 409 中文原因
部署任务：reset+system ready      -> 200 / status=pending；failed 后节点 offline 重试 409、恢复 online 重试成功
```

## 未完成 TODO

- [ ] guest agent 运行态回传（PID/退出码/异常重启）：控制面已自动调用 node-agent 拉起 agent，
      但运行中的进程状态仍由 node-agent 维护，控制面只通过节点心跳感知整体状态。
- [ ] 预授权真正冻结资金（`wallets.frozen_cents` 目前恒 0）：当前用“未结算会话 prepaid_cents 之和”
      做等价额度校验，未实现冻结/解冻与对账。
- [ ] 令牌吊销/黑名单：`ticket` 只会重签，旧令牌在 TTL 内仍可用。
- [ ] 时间范围过滤（`users/sessions/orders` 已支持 `page/pageSize`，按时间筛选尚未实现）。
- [ ] Prometheus 指标与结构化审计日志（管理员调账目前只写钱包流水）。

## 风险与已知限制

- **令牌实现重复**：`internal/stream/token.go` 与 `app/signaling/internal/token` 是同格式的两份代码，
  修改 payload/签名规则必须三处同步（`docs/protocol.md`、signaling、control），否则两端令牌互不认。
- **单机 SQLite**：单写连接、无副本、无备份策略；进程重启后未结算的 `running` 会话会按 90 秒
  超时规则在启动后被自动结算，但数据库文件损坏或丢失即全部业务数据不可用，生产需换 PostgreSQL/MySQL 并做备份。
- **欠费**：余额不足时立即结算关闭并释放并发，但欠费只记录在 `lastError`，没有追缴/欠费账单模型。
- **密钥默认值**：`dev-control-jwt-secret` / `dev-stream-secret` / `dev-node-token` 仅用于开发；
  生产必须设置 `CG_ENV=production` 并通过环境变量注入随机密钥（否则启动即拒绝），同时走 HTTPS。
- **agent 命令含令牌**：命令接口会把 agent 令牌返回给管理员，日志/剪贴板可能泄漏，需限制后台访问。
- **静态播放页**：`http.FileServer` 只做只读静态托管，不鉴权；播放令牌本身有 TTL，页面可公开访问。
- **节点令牌轮换**：每个节点使用独立令牌（数据库只存 SHA-256），跨节点领取/回报/心跳均 403；
  更换令牌需在管理端重置并在 node-agent 同步 `Token`，轮换窗口内旧令牌立即失效。
- **端口冲突**：`0.0.0.0:8090` 是固定端口，本机若已有调试 mock 占用 IPv4 回环，开发联调需先停掉它。
