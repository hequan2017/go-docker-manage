# 云游戏 Go 侧上线前审查报告

> 审查范围：`cloudgame/control/**`、`cloudgame/node-agent/**`、`app/signaling/**`，以及三方共用的 `pkg/streamtoken`。
> 审查方式：只读代码走查；`go build ./cloudgame/... ./app/signaling/...` 与 `go vet` 均通过。
> 约束：未修改任何业务源码，只新增本报告。
> 快照说明：审查期间工作区有并发合入（`node_heartbeat.go`、launch 链路、`AgentKey`）。本报告结论基于当前工作区快照，行号可能随合入小幅位移，关键结论以「函数名 + 行为」为准。
> 日期：2026-12-13

## 1. 结论摘要

**不能按仓库内现有配置直接上线。** 鉴权骨架本身是完整的：JWT 校验同时限制算法白名单与 HMAC 类型、`exp` 必填；`auth` 中间件每请求回查数据库，role/status 实时生效；全部 `/api/admin/**` 都被 `s.admin` 包裹；会话资源的四个入口都做了归属校验；节点令牌两处都用常量时间比较。**串流令牌不是两份实现**——control 与 signaling 都只是 `pkg/streamtoken` 的薄封装，字段、base64url、HMAC、exp、sid/role 校验完全同源，不存在漂移。**也未发现 PowerShell 命令注入**：所有插值走 `psQuote`、脚本走 `-EncodedCommand`、guest 参数用数组 splat，`vmName` 由池生成且 `imageId/gameId` 过 `validID`。

阻塞项集中在**配置默认值与接口边界**：三个服务随仓库提交了可预测的 dev 密钥/空令牌，node-agent 管理接口默认监听 0.0.0.0 且不鉴权，再加一个无支付校验的充值接口——等于把「伪造管理员」「劫持任意串流」「免费刷余额」「删节点上的虚拟机」四条链路同时打开。计费侧没有发现重复扣费，但正确性依赖 `MaxOpenConns(1)` 这个隐式前提。

| 等级 | 数量 | 主题 |
| --- | --- | --- |
| P0 | 5 | 已知 JWT 密钥可伪造管理员；已知串流/控制面密钥可伪造任意会话令牌；node-agent 管理接口默认无鉴权；充值接口无支付校验；节点令牌未绑定节点身份（部署任务 + 心跳） |
| P1 | 8 | active_sessions 双写可超卖、回收协程误杀活跃会话、欠费不停机、预授权不冻结、VM 泄漏、agent 令牌生命周期与暴露、部署任务校验不足、单用户无并发上限 |
| P2 | 11 | 令牌放 URL、无时钟容差、SQLite 单连接串行、每次新建 http.Client、协程无取消/无回收、先查后写无事务等 |

三项专项结论（对应任务书重点 2、6、7）：

1. **串流令牌一致**：`cloudgame/control/internal/stream/token.go:28-37` 与 `app/signaling/internal/token/token.go:28-32` 全部委托 `pkg/streamtoken/token.go`，payload 字段（`sid/role/exp`）、`base64.RawURLEncoding`、HMAC-SHA256 覆盖范围（仅 payload 段，签名为 `seg.sig`）、`now.Unix() >= exp` 过期判定、`sid` 非空与 `role ∈ {agent,player}` 校验均为同一份代码。**无差异，无需对齐**。唯一缺口是两侧配置里的 secret 是否一致没有启动期自检（见 P2-3）。
2. **注入/SSRF**：**未发现命令注入**。`hyperv/scripts.go:14-16` 的 `psQuote` 对单引号翻倍，所有外部值（vmName/路径/SessionNo/SignalingURL/Token/guest 账号密码）都经它转义；`hyperv/powershell.go:30-36` 以 `-EncodedCommand` 传脚本；guest 内参数用数组 splat（`scripts.go:199-201`、`scripts.go:234-237`）而非字符串拼接；`vmName` 由 `pool/lifecycle.go` 的 `nextNameLocked` 生成（`prefix-slug-0001`），`imageId/gameId` 过 `pool/pool.go` 的 `validID`，会话盘路径由 `SessionsRoot + vmName` 拼出，**用户可控的 sessionId 不参与任何路径/命令拼接**；新增的 launch 链路还额外做了 `normalizeLaunchRequest`（长度 + 引号/控制字符 + ws/wss scheme）校验（`node-agent/internal/api/server.go` 的 `normalizeLaunchRequest`）。AgentURL 只能由管理员写入（`control/internal/api/admin.go:425` 的 `normalizeAgentURL` 校验 scheme/host），普通用户不可控，SSRF 面收敛在「管理员账号被拿下」（见 P2-6）。
3. **SQLite**：`store/db.go:43` 把连接池压到 1，`db.go:49-61` 设置 WAL / busy_timeout=5000 / foreign_keys / synchronous=NORMAL。这个设置**是当前计费正确性的关键前提**：正因为全局单连接，并发心跳与结算的「读-改-写」不会交错，所以**当前没有重复扣费、也没有重复结算**；但它只是隐式不变量，一旦调大连接数（或换 Postgres）立刻会出现重复扣费（见 P2-1、P2-2）。日志侧已核对 control / node-agent / signaling 的 `logx` 调用，未发现令牌、密码、guest 凭据被打印；`signaling/internal/handler/ws.go:99,104` 的日志标签写成 `token=`，实际打印的是 sid/role，属命名误导而非泄漏。

## 2. P0（必须改完才能上线）

### P0-1 仓库自带 JWT 密钥，可伪造管理员令牌（鉴权完全绕过）

- **位置**：`cloudgame/control/etc/control.yaml:12`（`Secret: "dev-control-jwt-secret"`）；默认值同样硬编码在 `internal/config/config.go:154`。
- **现象**：任何拿到仓库或猜到该串的人可用 HS256 自签 `{"uid":1}` 的 JWT。`auth` 中间件只校验签名与 exp（`api/middleware.go:75-79`、`api/auth.go:87-102`），随后按 `claims.UID` 从库取用户（`middleware.go:80-93`），uid=1 即种子管理员（`store/seed.go:28`），于是**直接获得后台全部权限**：改角色、调账、删节点、下发部署任务、通过 `agent-command` 取串流令牌。
- **根因**：密钥是仓库内明文常量，`Normalize` 只判空，不拒绝已知开发值。
- **修法**：①`Normalize` 命中 `dev-control-jwt-secret` 或长度 < 32 时直接返回错误（生产 profile）；②改为环境变量/密钥管理注入，配置文件只留占位；③上线强制轮换（换 secret 即让存量 7 天令牌全部失效）。

### P0-2 已知串流密钥 + 控制面密钥，可劫持任意会话串流

- **位置**：`cloudgame/control/etc/control.yaml:22` 与 `app/signaling/etc/signaling.yaml:7` 同为 `dev-stream-secret`；`signaling.yaml:9` 的 `ControlKey: "dev-control-key"`；默认值见 `control/internal/config/config.go:170`。
- **现象**：串流令牌只绑 `sid + role + exp`（`pkg/streamtoken/token.go:31-35`），不绑用户，**持密钥即可为任意 sessionNo 签发 player/agent 令牌**，直接进 `wss://.../ws?token=` 入房、向 agent 注入输入事件、顶掉真实播放端（同角色新连接踢旧连接，`signaling/internal/hub/hub.go:205-219`）。`/api/token`（`signaling/internal/handler/handler.go:147-200`）只要 `X-Control-Key` 正确也能为任意 sid 签令牌，而该 key 同样是仓库默认值。
- **根因**：JWT/串流/control-key 三个共享密钥都是可预测常量；control 与 signaling 各自读配置，启动既不拒默认值也不校验两侧一致。
- **修法**：①两侧 secret 由同一密钥源注入，启动硬校验长度与开发默认值；②`ControlKey` 强制替换，生产关闭 `/api/token`；③轮换后短 TTL（≤600s）+ `/ticket` 续签机制已具备，无需改协议。

### P0-3 node-agent 管理接口默认监听 0.0.0.0 且不鉴权（可删任意虚拟机）

- **位置**：`cloudgame/node-agent/etc/node-agent.yaml:6`（`ListenOn: 0.0.0.0:8091`）与 `:73`（`APIToken: ""`）；`internal/api/server.go:106` 仅当 `APIToken != ""` 才挂 `requireToken`（`:601`）；监听兜底见 `internal/config/config.go:131`。
- **现象**：同网段任何人可直接调用 `POST /api/vms`（占满池，业务 DoS）、`POST /api/vms/{name}/release`（释放别人正在串流的实例）、`POST /api/vms/{name}/reset?hard=1`、`DELETE /api/vms/{name}?deleteDisk=true`（**删会话盘**）、`POST /api/pool/replenish`（打爆节点），以及新增的 `POST /api/vms/{name}/launch`（在他人 VM 内拉起进程）。这些路由都在 `server.go:94-103` 注册，`name` 仅做 map 查找，无归属校验。
- **根因**：安全开关 fail-open：`APIToken` 为空即不装中间件，而默认配置恰好为空；监听地址默认全网卡。
- **修法**：①`Normalize` 在「非回环监听 + APIToken 为空」时拒绝启动（fail-closed）；②`/api/*` 除 `/healthz` 一律要求令牌（无条件挂载）；③仅 control 访问时改监听 127.0.0.1 或用防火墙/反代白名单；④长期按节点身份授权（见 P0-5）。

### P0-4 演示充值接口无支付校验，任意用户可无限增发余额

- **位置**：路由 `control/internal/api/server.go:71`，实现 `internal/api/wallet.go:98-126`；单次上限 `wallet.go:13`（¥10000）。
- **现象**：任何注册用户 `POST /api/wallet/recharge {"amountCents":1000000}` 即到账 ¥10000，可无限次调用。余额直接决定预授权（`sessions.go:206-207`）与欠费判定，等价于免费开 GPU 会话，并污染 `total_recharge_cents` 与后台收入口径。叠加注册赠送 ¥50（`auth.go:20`）可批量放大。
- **根因**：演示入账接口没有按环境关停，也没有订单/支付回调与幂等键，只有单次金额上限。
- **修法**：①用配置（如 `Wallet.DemoRecharge`，默认 false）控制路由注册，生产关闭；②若保留，必须走支付回调 + 外部单号唯一索引 + 流水唯一约束保证幂等；③注册赠送同样按环境开关。

### P0-5 节点共享令牌未绑定节点身份，可跨节点操作部署任务与心跳

- **位置**：`control/internal/api/node_agent.go:24-34`（全局单一 `X-Node-Token`）、`:48-73`（`nodeId` 来自 query）、`:130-195`（回报结果只按 task id 查，不校验 `task.NodeID`）；新增心跳 `internal/api/node_heartbeat.go:33`（Bearer 同一 `NodeAgent.Token`）与 `:42-65`（`findNodeByKey` 依次按数字主键、`agent_key`、`name` 命中任意节点）。默认令牌 `control.yaml:31`（`dev-node-token`）、默认值 `config.go:188`。
- **现象**：令牌泄露/可猜即可：①`GET /api/node-agent/tasks?nodeId=<他人节点>` 领走任务并置 running 永不回报，用「同节点只允许 1 个未完成任务」规则（`deploy_tasks.go:169-178`）**永久阻塞该节点部署**；②`POST /api/node-agent/tasks/{id}/result` 伪造任意 running 任务为 success/failed；③`POST /api/admin/nodes/{nodeKey}/heartbeat` 以 `nodeKey=<任意节点 id/name/agentKey>` 覆盖其 `active_sessions/capacity/status`（`node_heartbeat.go:95-105`），把节点伪装成空闲或直接摘除。
- **根因**：协议只有「持有共享令牌的任意进程 = 任意节点」这一粗粒度身份，没有 per-node 凭据，也未校验资源归属。
- **修法**：①节点表存 `token_hash`，每节点独立令牌，`nodeAgentAuth`/心跳校验后把 nodeID 注入 context；②fetch 忽略 query 的 `nodeId`，一律取令牌对应节点；③回报与心跳校验资源归属（`task.NodeID == caller`、路径 key 必须等于令牌节点）；④默认值启动即拒绝。

## 3. P1（上线前应修，或明确接受风险并加监控）

1. **`active_sessions` 双写，容量控制可能超卖。** control 在 `reserveNode` 里 `+1`（`sessions.go:576-594`）、结算里 `-1`（`sessions.go:733-737`）；新加的节点心跳又把 node-agent 的 `Allocated` 值**直接覆盖**同一列（`node_heartbeat.go:95-105`）。两者语义不同（control 数的是「预占 + 运行中」会话，node 数的是「已分配 VM」），心跳会在「会话已预占但 VM 尚未分配」的窗口把计数改回 0，导致同一节点被重复分配、突破 `capacity`。修法：心跳只写 `last_heartbeat_at/status`，或引入 `node_reported_active` 独立列做对账告警，不覆盖 control 的权威计数。
2. **回收协程可能误杀刚心跳的活跃会话。** `reapIdleSessions` 先在事务外扫描（`sessions.go:759-765`），再逐条 `settleAndClose`；后者事务内只复查 `Terminal()`（`sessions.go:683`），**不复查 `last_heartbeat_at`**。扫描与结算之间心跳成功，会话仍被强关并结算，用户侧表现为「正常玩着被踢下线并扣费」。修法：结算 UPDATE 带 `AND COALESCE(last_heartbeat_at, started_at) < ?` 条件，或回收分支在事务内重取时间戳比对。
3. **欠费不强制停机，可零扣费长跑。** 余额不足置 `arrears`（`sessions.go:472`），但 `Active()` 把 arrears 视为可心跳（`store/models.go` 的 `Active`），后续心跳继续走扣费分支且永远 `paid=0`；`shouldStop` 只是给客户端的建议（`sessions.go:505`），不理就一直占着节点并发与串流资源。修法：转入 arrears 立即 `settleAndClose`（或 N 个心跳宽限后强制关闭），只保留只读查询。
4. **预授权只校验余额、不冻结资金，多会话可共用同一笔钱。** 创建时仅比较 `wallet.BalanceCents >= prepaid`（`sessions.go:206-207`），`FrozenCents` 全仓只读不写。同一用户可开 N 个会话各拿 30 分钟窗口，透支后才靠 arrears 兜底。修法：创建时冻结并计入可用余额，结算/释放时释放；或按用户限制「未结算会话的预授权总额 ≤ 余额」。
5. **AgentURL 超时/不可达时节点侧已分配的 VM 会泄漏。** `allocateSessionVM` 只在拿到响应后才知道 `vmName`（`node_vm.go:138` 起）；请求超时但节点实际已分配时，`failCreatingSession`（`node_vm.go:361`）拿到的 `VMName` 为空，`releaseVMAsync` 直接 return（`node_vm.go:518`）。node-agent 侧该 VM 停在 allocated 且 sessionId 已 failed，没有回收路径（只有 Hyper-V 侧对象消失才被巡检清掉），长期跑会逐步吃光 `MaxVMs`。修法：①分配接口改为「先落 sessionId→VM 绑定再返回」，控制面失败后按 sessionId 反查释放；②node-agent 增加「allocated 超时且 control 无此会话」的租约回收。
6. **agent 令牌生命周期与暴露面。** 令牌 TTL 固定 2h（`control.yaml:26`），player 有 `/ticket` 续签（要求 `Active()`），**agent 没有续签通道**，只有管理员手动 `agent-command`（`admin.go:853`），超过 2h 的会话 agent 重启即 401。另外 launch 链路把令牌作为 argv 传给 guest（`hyperv/scripts.go:237,260`），guest 内任意进程可通过 `Win32_Process.CommandLine` 读到（脚本自己就在用这种方式做幂等判断），等于把该会话的 agent 身份暴露给 guest 内进程。修法：①提供带节点凭据的 agent 续签接口，或 TTL ≥ 会话上限并滚动续期；②令牌改由 guest 内文件/环境变量/一次性握手传递，避免命令行可见。
7. **部署任务创建/重试校验不足。** `handleAdminCreateDeployTask`（`deploy_tasks.go:125-196`）只校验节点/镜像存在，不校验 `node.Status == online`、`img.Status == ready`，也不校验 action 与镜像类型匹配（`reset` 指 system、`reinstall` 指 game 都能建）；重试路径同样只查节点存在（`:229-237`）。节点会领到无法执行的任务并以 failed 收场。修法：创建/重试补 status 与 kind/action 组合校验，offline 节点直接 409。
8. **没有每用户并发会话上限。** `handleCreateSession`（`sessions.go:162` 起）只受节点容量约束，单用户可占满全部节点容量；结合 P1-4 与 P0-4 是最易利用的资源耗尽路径。修法：按用户统计 `creating/running/arrears` 会话数设上限，或按余额/预授权额度动态限制。

## 4. P2（建议排期，不阻塞上线）

1. **并发扣费的正确性依赖单连接。** `handleHeartbeat` 的「读 `billed_minutes` → 算 delta → 写回」在同一事务内（`sessions.go:372` 起），目前靠 `MaxOpenConns(1)` 不交错，故**当前无重复扣费**；但 UPDATE 无 `WHERE billed_minutes < ?` 的业务幂等条件，调大连接数或换库即重复扣费。建议补条件更新并检查 `RowsAffected`，把不变量写进代码。
2. **结算幂等依赖 `Terminal()` 复查而非数据库约束。** `settleAndClose`（`sessions.go:672` 起）先读再判、`failCreatingSession` 用条件更新，二者共同保证节点并发只减一次；建议再加 `status IN (running,arrears,creating)` 的条件更新作为第二道闸。
3. **两侧 secret 一致性无启动自检。** 改错一侧的表现是全部播放端 401，排查成本高。建议 control 启动时自签自验一次，或健康检查暴露 secret 指纹（HMAC 前 8 字节）供比对。
4. **令牌无 `iat/nbf`、无一次性、无时钟容差。** `pkg/streamtoken/token.go:95` 用 `now.Unix() >= exp`，两侧时钟差几秒即提前过期；令牌可无限重放（仅靠同角色踢连接收敛）。建议 ±30s leeway + `nbf`，协议允许时加 nonce。
5. **令牌走 URL query。** `signaling/internal/handler/ws.go:65` 读 `r.URL.Query().Get("token")`，会被反代/access log/浏览器历史留存。建议改 `Sec-WebSocket-Protocol` 或首帧 hello 携带（已有 hello 机制，改造成本低）。
6. **AgentURL 与节点探测构成受限 SSRF/端口扫描面。** `normalizeAgentURL`（`admin.go:425`）只校验 scheme/host，不拦回环/链路本地/元数据地址；`handleAdminProbeNode`（`admin.go:716`）可对任意 `host:port` 建 TCP。仅管理员可达，建议加目标白名单或至少拒绝 169.254.0.0/16、127.0.0.0/8。
7. **单连接 SQLite 把请求串成一条队。** 慢查询（如 `handleAdminStats` 的多次 count + 聚合）与「一次最多结算 100 个会话」的回收轮次都会阻塞心跳。建议统计类查询定期物化、查询加 context 超时，并把 PRAGMA 写进 DSN（当前只对当前连接生效，连接重建即丢失，`db.go:53-61`）。
8. **`callNodeAgent` 每次新建 `http.Client`。** `node_vm.go:100`（含 `handleAdminNodePool`）连接不复用，节点调用频繁时产生大量 TIME_WAIT。建议在 `Server` 上持有带 Transport 的复用 client。
9. **后台协程缺少取消与回收。** `pollVMReady` 用 `time.Sleep` 轮询且内部 `context.Background()`（`node_vm.go:418` 起），进程退出不可中断；`releaseVMAsync` 是裸 `go func()`（`node_vm.go:518`），退出时释放请求丢失；node-agent 的 `launchGates` map 按 VM 名增长且从不清理（`node-agent/internal/api/server.go:62-63`）。建议统一挂 ctx + WaitGroup，并在 VM 删除时清 gate。
10. **镜像校验与写入不在同一事务。** 删除镜像先查子镜像/未完成任务再删（`images.go` 删除分支），更新用 `Save` 全量覆盖，与并发创建部署任务存在竞态（任务引用刚被删的镜像）。建议包进事务并对 `deploy_tasks.image_id` 加外键/软删。
11. **敏感材料的落盘与命令行暴露。** `AgentToken` 明文入库（`store/models.go`）并随 launch 下发到节点（`node_vm.go` 的 `launchAgentOnVM`）；guest 密码经 `psQuote` 进入 PowerShell 命令行（`scripts.go:230`），节点侧进程列表/EDR 可解出。建议 `AgentToken` 加密或改为一次性握手，guest 凭据默认走 `GuestCredentialFile`/DPAPI。

## 5. 明确「没有问题」的点（避免误改）

- **JWT 校验**：`api/auth.go:87-102` 同时用 `jwt.WithValidMethods(["HS256"])` 与 `t.Method.(*jwt.SigningMethodHMAC)` 双重限制，`WithExpirationRequired()`，`uid <= 0` 拒绝，无 alg 混淆/alg=none 绕过。
- **role 实时性**：`middleware.go:80-93` 每请求按 uid 回查并覆盖 ctx，JWT 内 role 只用于展示，降级/禁用即时生效。
- **admin 中间件覆盖**：`server.go` 中全部 `/api/admin/**` 均套 `s.admin`（心跳单独用 `NodeAgent.Token` 且 fail-closed）；`/api/node-agent/**` 用独立 `nodeAgentAuth`，普通用户 JWT 无法进入。
- **会话归属**：`canAccessSession` 在详情/心跳/停止/重签令牌四处均调用，列表按 `user_id` 过滤，未发现越权读写他人会话路径。
- **常量时间比较**：control `node_agent.go:28`、心跳 `node_heartbeat.go:33-41`、node-agent `api/server.go` 的 `requireToken` 均为 `subtle.ConstantTimeCompare`。
- **部署任务领取原子性**：`claimPendingTask` 事务内「读 pending → 条件 UPDATE 置 running → 校验 RowsAffected」（`node_agent.go:77-120`），终态回报同样用 `status = running` 条件更新，**不会重复领取、不会重复终态**（跨节点伪造是 P0-5 的鉴权问题，不是原子性问题）。
- **调度容量与回滚**：`reserveNode` 条件 UPDATE + 3 次重试（`sessions.go:576-594`），外层事务回滚兜底；`failCreatingSession` 归还并发（`node_vm.go:361`）、`settleAndClose` 归还并发带 `active_sessions > 0` 保护（`sessions.go:733`）。
- **map/协程并发**：node-agent `pool` 的 `vms/pools/cleaning` 全在 `p.mu` 内访问、`seq` 用 atomic；signaling `hub.rooms` 用 RWMutex，`Client` 的 `closeOnce/reason` 正确。未发现数据竞争。
- **launch 幂等与串行**：node-agent `handleLaunch` 校验 VM 必须为 `allocated`、参数过 `normalizeLaunchRequest`、按 VM 名加 gate 串行，guest 内再按 `--session` 判重（`scripts.go:240-249`）。

## 6. 需实机验证清单

| # | 验证项 | 方法/判据 |
| --- | --- | --- |
| 1 | node-agent 未设 `APIToken` 时外部可达 | 另一台机器 `POST http://<node>:8091/api/vms -d '{"sessionId":"x"}'`，预期 401；当前配置预期 200（复现 P0-3） |
| 2 | 两套节点令牌是否配错 | 设 `APIToken` 与 control `NodeAgent.Token` 对齐后创建会话/心跳，确认 `/api/vms`、`/heartbeat` 均 200（两处令牌名不同，极易漏配） |
| 3 | `active_sessions` 双写漂移 | 创建会话后立即看 control 计数（+1）与 node 心跳上报值（0），确认下一次心跳是否把计数改回 0 并再次分配同节点（复现 P1-1） |
| 4 | 并发心跳扣费唯一性 | 同一会话 50 QPS 心跳 3 分钟，核对该 `session_no` 的 consume 流水条数/金额与 `ceil(used/60)` 一致，无重复 |
| 5 | stop/kill/超时三路并发只结算一次 | 同时发 stop 与 admin kill，并观察 janitor；核对 `billed_cents` 与节点 `active_sessions` 只减 1、只留一条结算流水 |
| 6 | 回收误杀 | 会话持续心跳，同时让 `reapIdleSessions` 命中一次（可临时调小 `idleSessionTimeout`），确认是否被强关（复现 P1-2） |
| 7 | 欠费长跑 | 余额扣到 0 后保持心跳 10 分钟，确认会话仍在 running/arrears 且未扣费（复现 P1-3） |
| 8 | 预授权未冻结 | 余额仅够 1 个 30 分钟窗口时并发创建 3 个会话，确认是否全部创建成功（复现 P1-4） |
| 9 | AgentURL 黑洞导致 VM 泄漏 | 节点 `agentUrl` 指向 `http://10.255.255.1:9`（或 iptables DROP）创建会话，再用真实 node-agent `/api/vms` 检查 allocated 残留（复现 P1-5） |
| 10 | 长会话 agent 令牌过期 | 会话跑满 2h 后重启 agent 进程，确认 `wss` 是否 401（复现 P1-6） |
| 11 | launch 联调 | 开启 `NodeAgent.Enabled=true`，确认分配→launch→running 全链路，以及 `launch` 超时/guest 无凭据（412）/VM 未分配（409）三个分支 |
| 12 | 部署任务跨节点伪造 | 同一 `X-Node-Token` 请求 `?nodeId=<另一节点>` 领任务并回报 success；再以 `nodeKey=<另一节点>` 打心跳，确认 control 是否接受（复现 P0-5） |
| 13 | 串流密钥不一致的表现 | 临时改 signaling `Auth.Secret`，确认客户端错误文案与监控能区分「密钥不一致」与「令牌过期」 |
| 14 | 注入实机回归 | 对 `/api/vms/{name}/release`、`/launch` 传 `..%2F..%2Ffoo`、`a'b`、`a;calc` 等，确认 4xx 且日志无命令执行痕迹 |
| 15 | guest 软重置 | guest 密码含单引号/中文时 release 一次，确认 soft reset 成功（验证 `psQuote` 与 `-AsPlainText -Force` 组合） |
| 16 | SQLite 高并发 p99 | 100 并发心跳 + 列表 + 后台统计压测 5 分钟，观察 `database is locked`、p99 与 `/api/health` 的 db 状态 |

## 附录：关键证据索引

| 主题 | 位置 |
| --- | --- |
| control JWT 签发/校验 | `control/internal/api/auth.go:65-102` |
| auth/admin 中间件 | `control/internal/api/middleware.go:68-108` |
| 会话创建/预授权 | `control/internal/api/sessions.go:162-306` |
| 心跳计费 | `control/internal/api/sessions.go:372-514` |
| 结算与回收 | `control/internal/api/sessions.go:672-780` |
| 节点并发预留/释放 | `control/internal/api/sessions.go:576-594,733-737` |
| 节点心跳接收 | `control/internal/api/node_heartbeat.go:33-105` |
| node-agent 令牌与任务协议 | `control/internal/api/node_agent.go:24-195` |
| 部署任务创建/重试 | `control/internal/api/deploy_tasks.go:125-277` |
| 钱包记账 | `control/internal/api/wallet.go:129-257` |
| 串流令牌唯一实现 | `pkg/streamtoken/token.go:31-118` |
| control/signaling 薄封装 | `control/internal/stream/token.go:28-37`、`app/signaling/internal/token/token.go:28-32` |
| signaling 连接鉴权 | `app/signaling/internal/handler/ws.go:58-147` |
| signaling 房间并发 | `app/signaling/internal/hub/hub.go:197-297` |
| PowerShell 转义/执行/launch 脚本 | `node-agent/internal/hyperv/scripts.go:14-27,211-270`、`hyperv/powershell.go:25-58` |
| 池状态机与并发 | `node-agent/internal/pool/pool.go:198-226`、`pool/lifecycle.go:137-195` |
| node-agent 鉴权开关与路由 | `node-agent/internal/api/server.go:94-106,601` |
| SQLite 连接与 PRAGMA | `control/internal/store/db.go:31-77` |
