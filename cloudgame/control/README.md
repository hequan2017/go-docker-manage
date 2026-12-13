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
│   └── api/{server.go,response.go,middleware.go,auth.go,games.go,sessions.go,wallet.go,admin.go,admin_users.go}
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
| `Auth.Secret` / `Auth.ExpireSeconds` | `dev-control-jwt-secret` / 7 天 | 登录 JWT（HS256） |
| `Signaling.BaseURL` | `ws://127.0.0.1:8443/ws` | 仅用于下发 ws 地址，不参与签发 |
| `Stream.Secret` | `dev-stream-secret` | **必须与 signaling 的 `Auth.Secret` 一致** |
| `Stream.PreAuthorizeMinutes` | 30 | 预授权窗口（分钟），最小值 5 |
| `Stream.TokenTTLSeconds` | 7200 | agent/player 令牌有效期，最小值 600 |
| `NodeAgent.Token` | `dev-node-token` | 调用节点 node-agent 时携带的共享令牌（`X-Node-Token`） |
| `NodeAgent.Enabled` | `false` | 开启后创建会话自动申请预热 VM；关闭时保持“创建即 running”的旧行为 |
| `NodeAgent.ImageID` | `win11-base` | 申请虚拟机使用的系统镜像标识 |
| `NodeAgent.TimeoutMs` | `5000` | 调用节点分配/查询/释放接口的超时（毫秒） |
| `NodeAgent.PollIntervalMs` | `2000` | 202 排队后的状态轮询间隔（毫秒，最小 200） |
| `NodeAgent.ReadyTimeoutSeconds` | `90` | 排队等待就绪的最长时间，超时置 failed 并释放节点 |
| `WebPlayer.Dir` | `cloudgame/web-player` | 静态播放页目录，缺失时 `/player/` 返回 404 并打印提示 |
| `CORS.AllowedOrigins` | `localhost:5173`、`127.0.0.1:5173` | 管理后台开发服务器来源 |
| `IceServers` | Google STUN | 随 `stream` 下发给播放端 |
| `BootstrapAdmin` | `admin/admin123` | 启动时确保存在且为可用管理员 |
| `Seed.EnableDemo` / `DemoBalanceCents` | `true` / `20000` | 演示账号与初始余额 |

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

`GET /api/admin/stats` 的字段：`onlineSessions`、`todaySessions`、`todayRevenueCents`、`userCount`、
`onlineNodes`、`nodeCount`、`gameCount`、`avgDurationSeconds`。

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

- **预授权**：创建时校验余额 ≥ `单价 × 30 分钟`，**不冻结、不扣款**；不足返回 409 / code 40901。
- **心跳计费**：`ceil(usedSeconds/60)` 得到应计分钟数，只对新增分钟扣费，写 `consume` 流水；
  余额不足时扣到 0、置 `arrears`、`shouldStop=true`。
- **滚动预授权**：窗口用尽且余额仍够再买一个 30 分钟窗口时自动延长（`prepaidCents` 累加），
  否则 `remainingSeconds=0`、`shouldStop=true`。
- **停止结算**：`ceil(usedSeconds/60) × 单价` 与已扣金额的差额补扣；欠费无法补扣时仍关闭，
  并在 `lastError` 里说明“结算时余额不足，存在欠费”。
- **超时回收**：后台协程每 10 秒扫描，`COALESCE(last_heartbeat_at, started_at)` 超过 90 秒的
  `running/arrears` 会话按停止流程自动结算并置 `closed`，原因写进 `lastError`。
- `stop` / `kill` 幂等：已终态会话再调用直接返回当前会话，不会重复扣费。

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

节点新增 `agentUrl`（管理端 `POST/PUT /api/admin/nodes` 接受并原样返回），指向该节点 node-agent 的
HTTP 地址（如 `http://10.0.0.8:9100`）。创建会话的编排：

1. 原有校验、30 分钟预授权、节点并发占用不变；插入会话后若 `NodeAgent.Enabled=true` 且节点
   `agentUrl` 非空，则 `POST {agentUrl}/api/vms {sessionId,imageId,gameId}`，超时 `NodeAgent.TimeoutMs`。
2. **200**：写 `vmName`、`status=running`、`startedAt=now`（开始计费）。
3. **202**：写 `vmName`、`status=creating`、`estimatedReadySeconds`，后台协程每 `PollIntervalMs`
   查询 `GET {agentUrl}/api/vms`；找到该 `vmName` 且状态为 `ready/allocated` 后置 `running`、
   `startedAt=now`。超过 `ReadyTimeoutSeconds` 置 `failed` 并释放节点并发（兜底协程也会清理
   进程重启后遗留的 `creating` 会话）。
4. 其他状态码或网络错误：置 `failed`、释放节点并发、返回 **502 / code 50200**，不产生扣费。
5. 停止 / 管理员 kill / 90 秒心跳超时统一结算后，异步 `POST {agentUrl}/api/vms/{vmName}/release`
   `{"reset":true}`；释放失败只记日志，不影响会话关闭。

`sessionView` 增加 `vmName` 与 `estimatedReadySeconds`（排队中按创建时间递减，就绪后归零）。
`GET /api/admin/nodes/{id}/pool` 代理节点 `GET /api/pool`（3 秒超时），成功时原样返回节点 JSON，
失败或未配置 `agentUrl` 返回 502。

## 与管理后台 / 播放器的契约对齐

- 游戏状态统一用 `online/offline`（管理后台 `isOnlineStatus` 识别）；管理接口也接受 `on/off` 输入并归一化。
- `stats` 使用 `onlineNodes` 等管理后台直接读取的键名，另附 `nodeCount/gameCount` 便于展示。
- 节点探测返回 `{ok,reachable,latencyMs,message,node}`，管理后台无需额外适配。
- 播放页地址形如 `/player/?ws=<wsUrl>&token=<playerToken>&session=<sessionNo>`，
  与 `cloudgame/web-player` 的入参一致；`sessionNo` 同时是信令令牌里的 `sid`。

## 验证记录

`go build ./cloudgame/control/...`、`go vet ./cloudgame/control/...` 均通过（无 unit test，按任务约束）。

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

## 未完成 TODO

- [ ] guest 内 agent 自动注册/心跳回调：控制面已负责 VM 分配与回收，但管理员仍需复制 `agent-command` 到 VM 内拉起 agent。
- [ ] 预授权真正冻结资金（`wallets.frozen_cents` 目前恒 0），防止同一余额开多个会话。
- [ ] 每用户并发会话上限（当前仅受节点容量限制）。
- [ ] 令牌吊销/黑名单：`ticket` 只会重签，旧令牌在 TTL 内仍可用。
- [ ] 分页与时间范围过滤（`users/sessions/orders` 目前只支持 limit）。
- [ ] Prometheus 指标与结构化审计日志（管理员调账目前只写钱包流水）。

## 风险与已知限制

- **令牌实现重复**：`internal/stream/token.go` 与 `app/signaling/internal/token` 是同格式的两份代码，
  修改 payload/签名规则必须三处同步（`docs/protocol.md`、signaling、control），否则两端令牌互不认。
- **单机 SQLite**：单写连接、无副本、无备份策略；进程重启后未结算的 `running` 会话会按 90 秒
  超时规则在启动后被自动结算，但数据库文件损坏或丢失即全部业务数据不可用，生产需换 PostgreSQL/MySQL 并做备份。
- **欠费**：余额不足时允许继续结算到关闭，欠费只记录在 `lastError`，没有追缴/欠费账单模型。
- **密钥默认值**：`dev-control-jwt-secret` / `dev-stream-secret` 仅用于开发，生产必须改配置并走 HTTPS。
- **agent 命令含令牌**：命令接口会把 agent 令牌返回给管理员，日志/剪贴板可能泄漏，需限制后台访问。
- **静态播放页**：`http.FileServer` 只做只读静态托管，不鉴权；播放令牌本身有 TTL，页面可公开访问。
- **端口冲突**：`0.0.0.0:8090` 是固定端口，本机若已有调试 mock 占用 IPv4 回环，开发联调需先停掉它。
