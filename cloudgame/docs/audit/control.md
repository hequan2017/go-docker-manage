# 控制面复检报告（cloudgame/control）

复检时间：2026-12-13。范围：`cloudgame/control/**` 全部 HTTP 接口 + `docs/control-api.md`。
方法：逐功能实跑（三套隔离实例 + fake node-agent），对空列表、非法参数、越权、重复操作、
金额边界、状态机跃迁、错误码/HTTP 状态、limit 上限、时间时区逐项断言；只做外科式修复，
响应字段只增不改，未触碰 8090/8443。

## 1. 结论摘要

- 全部功能点均已跑通；发现并修复 5 处问题（1 个接口契约问题、2 个状态一致性/竞态问题、
  2 个可观测性/对账问题），未发现金额重复扣费、越权、状态机非法跃迁。
- `go build ./cloudgame/control/...`、`go vet ./cloudgame/control/...`、`gofmt -l cloudgame/control`、
  `go build ./...` 全部通过；`cloudgame/tools/e2e` 11 项全部 PASS（见 §5.2）。
- 现有 HTTP 契约未变：修复都是新增 JSON 兜底、409 拒绝分支、message 文案与事务边界；
  `/api/admin/sessions/{id}/agent-command` 等管理后台依赖的行为保持原样。

## 2. 复检环境

| 实例 | 地址 | 临时库 | 关键配置 | 用途 |
|---|---|---|---|---|
| control-a | 127.0.0.1:18095 | /tmp/cgctl-audit/control.db | NodeAgent.Enabled=false | 主链路 / e2e |
| control-b | 127.0.0.1:18096 | /tmp/cgctl-audit/control-na.db | Enabled=true, LaunchAgent=true, ReadyTimeoutSeconds=4, PollIntervalMs=300 | VM 池 / agent 拉起 |
| control-c | 127.0.0.1:18097 | /tmp/cgctl-audit/control-nb.db | Enabled=true, LaunchAgent=false, Wallet.DemoRecharge=false | 启动开关 / 充值关闭 |
| signaling | 127.0.0.1:18445 | - | Auth.Secret=dev-stream-secret | e2e 信令 |
| fake node-agent | 127.0.0.1:19300 | /tmp/cgctl-audit/fake_calls.log | 模式文件 `fake_mode`：200 / 202 / 202stuck / 500 / launchfail | 验证分配、launch、release、池代理 |

说明：18090/18444 在本轮并行复检期间被其他进程占用，控制面改用 18095、信令改用 18445；
库、配置、fake 全部放在 `/tmp/cgctl-audit`，不写仓库 `data/`。

## 3. 功能清单与逐项结论

| 功能 | 接口 | 关键断言 | 结论 |
|---|---|---|---|
| 注册 | POST /api/auth/register | 重名 409、用户名/密码/昵称边界 400、空体/坏 JSON 400、赠送 5000 分 | 通过 |
| 登录 / me | POST /api/auth/login、GET /api/me | 错密码/不存在用户统一 401、禁用 403、坏令牌/无令牌 401 | 通过 |
| 游戏库 | GET /api/games、/api/games/{id} | 空结果 `[]`、下架不进公开列表/详情 404、非法 id 400 | 通过 |
| 建会话 | POST /api/sessions | 预授权 40901、单用户上限 40900、无节点 40902、非法画质/gameId 400、region 优先调度 | 通过 |
| 建会话（VM 池） | 同上 | 200 命中→running+launch；202 排队→creating→轮询 ready→launch→running；分配/启动失败→502+failed+并发归零+release；202 超时→failed | 通过 |
| 会话列表/详情 | GET /api/sessions、/api/sessions/{id} | limit 20/100、非法 status 400、越权 403、空列表 `[]` | 通过 |
| 心跳计费 | POST /api/sessions/{id}/heartbeat | 按 ceil(秒/60) 补扣、同分钟不重复扣、滚动预授权、负值/超限钳制、creating 不计费、closed 40903 | 通过 |
| 欠费 | 同上 | 余额不足→arrears→立即结算 closed、shouldStop=true、lastError 说明、并发释放 | 通过 |
| 停止/结算 | POST /api/sessions/{id}/stop | ceil 结算、幂等（重复 stop 不重复扣）、并发 stop+kill 只结算一次 | 通过 |
| 重连 ticket | POST /api/sessions/{id}/ticket | running 重签、closed 40903、越权 403、TTL 2h | 通过 |
| 心跳超时回收 | janitor（10s/90s） | 无心跳→closed「心跳超时自动结算」、并发归零、不误杀刚心跳会话 | 通过 |
| 钱包 | GET /api/wallet、POST /api/wallet/recharge | 最近 50 条、金额 0/负/超 1000000 分 400、DemoRecharge=false→403 | 通过 |
| 管理 stats | GET /api/admin/stats | 在线/今日会话、今日收入只统计今日 consume 流水、平均时长只统计今日结束、昨天数据被排除 | 通过 |
| 管理 games | CRUD | 重名 409、单价 1-10000、status on/off 归一化、有进行中会话删除 409、不存在 404 | 通过 |
| 管理 nodes | CRUD + health + pool | 端口/容量/agentUrl/agentKey 校验、容量不得小于当前并发、health 返回 ok/reachable/latency、agentUrl 缺失或不可达 pool 502 | 通过 |
| 管理 sessions | list / kill / agent-command | limit 50/200、kill 幂等、命令含 agent 令牌并回写库、普通用户 403 | 通过 |
| 管理 users | list / PUT / adjust | 自降级/自禁用 403、最后管理员 409、非法 role/status 400、调账 0/超限 400、负向不透支 40901 | 通过 |
| 管理 orders | GET /api/admin/orders?limit= | 只列 consume、username 联表、limit 50/200 | 通过 |
| 镜像 | CRUD + /status | kind/parent 规则、同名 409、子镜像引用与未完成任务删除 409、非法状态 400 | 通过 |
| 部署任务 | CRUD + retry | 节点/镜像不存在 404、offline 节点与 building 镜像 409、action/kind 匹配、同节点仅 1 个未完成 409、failed→pending 重试、非 failed 409 | 通过 |
| 节点代理 | GET /api/node-agent/tasks、POST .../{id}/result | 无/错 X-Node-Token 401、nodeId 非法 400、原子领取、task:null、success/failed 终态、重复回报 409 | 通过 |
| 节点心跳 | POST /api/admin/nodes/{nodeKey}/heartbeat | Bearer 常量时间校验、ID/agentKey/name 定位、字段校验、reportedActiveSessions 不覆盖权威并发 | 通过 |
| 其他 | /api/health、/、/player/、CORS、未注册路径 | JSON 统一、播放页 200、预检 204、未知路径 JSON 404（修复项） | 通过 |

## 4. 修复点

### 4.1 未注册路径/方法返回 text/plain 405，破坏统一 JSON 契约

- 位置：`internal/api/server.go:113-114`（注册兜底路由）、`internal/api/server.go:169-173`（`handleFallback`）。
- 现象：`POST /api/nope`、`PUT /api/sessions/1`、`PATCH /api/admin/games/1` 由标准库 ServeMux 直接返回
  `405 text/plain "Method Not Allowed"`，没有 `{code,msg,data}`；管理后台 axios 只能显示
  “Request failed with status code 405”。
- 修复：注册 `"/"` 兜底，统一 `writeErr(CodeNotFound, "接口不存在或方法不允许: <METHOD> <path>")`，
  HTTP 404 / code 40400。GET 已注册路径行为不变（`GET /` 仍走 handleRoot，`/player/` 仍走静态服务）。
- 验证：`POST /api/nope`、`DELETE /api/nope`、`PUT /api/sessions/1`、`PATCH /api/admin/games/1`、`POST /`
  均返回 `404 application/json`；`GET /api/games`、`POST /api/auth/login`、`GET /` 回归正常。

### 4.2 删除节点可留下永远无人领取的部署任务

- 位置：`internal/api/admin.go:688-731`（`handleAdminDeleteNode`，任务检查在 :713-723）。
- 现象：节点有 pending/running 部署任务时仍允许删除；删完后任务永远停在 pending，
  节点代理按 nodeId 领取返回 404“节点不存在”，重试也只会报“节点不存在”。
- 修复：删除事务内增加“未完成部署任务”检查，命中返回 409「节点仍有 N 个未完成的部署任务，无法删除」；
  同时把节点存在性、活跃会话、活跃并发、任务检查与删除放进同一事务，避免检查后并发创建会话/任务穿透。
- 验证：建节点+ready 镜像+pending 任务 → DELETE 节点 409；领取并回报 success 后 DELETE 200；
  镜像随后可删。

### 4.3 删除游戏/镜像的“检查后删除”存在竞态

- 位置：`internal/api/admin.go:348-377`（游戏）、`internal/api/images.go:323-359`（镜像）、
  `internal/api/deploy_tasks.go:176-215`（创建任务）、`:255-300`（重试任务）。
- 现象：游戏/镜像的引用检查与删除分多条语句执行，与建会话、建部署任务并发时可能
  “检查时无引用、删完后出现引用”；部署任务的节点/镜像读取在事务外，删除可能插在中间。
- 修复：三处删除改为单事务（检查+删除原子）；部署任务创建/重试把节点、镜像读取与
  `validateDeployTarget` 校验移入事务，与“未完成任务检查+插入/置 pending”同区间。
- 验证：创建/重试的全部 404/409 文案与原来一致（逐一复跑，见 §5），删除保护仍生效。

### 4.4 部署任务成功回报后仍显示“节点正在执行”

- 位置：`internal/api/node_agent.go:173-181`。
- 现象：node-agent 回报终态通常不带 `message`，控制面沿用领取时写入的「节点正在执行」，
  后台把 success/failed 任务显示成仍在执行。
- 修复：`message` 缺省或为空时按终态补「执行成功」/「执行失败」；节点显式传 message 时仍以节点为准。
- 验证：`{status:success}` → `message=执行成功, progress=100`；`{status:failed}` → `message=执行失败`。

### 4.5 心跳一次补扣多分钟时流水备注只写最后一分钟

- 位置：`internal/api/sessions.go:487-498`。
- 现象：客户端长时间没心跳后一次补扣多分钟（如 130 秒扣 3 分钟），流水却写「第 3 分钟扣费」，
  金额与备注不一致，对账容易误判。
- 修复：多分钟时备注写区间「第 1-3 分钟扣费」，单分钟保持原文案。
- 验证：started_at 回拨 130 秒后心跳 → 流水 `-18` 分，备注「会话 CG… 第 1-3 分钟扣费」。

## 5. 验证命令与结果

### 5.1 构建与静态检查

```bash
go build ./cloudgame/control/...     # 通过
go vet ./cloudgame/control/...       # 通过
gofmt -l cloudgame/control           # 无输出
go build ./...                      # 通过
```

### 5.2 端到端（控制面 18095 + signaling 18445，临时库）

```bash
go run ./cloudgame/tools/e2e -control http://127.0.0.1:18095 -signaling ws://127.0.0.1:18445/ws
```

```text
PASS  admin/demo 登录
PASS  游戏列表
PASS  创建会话
PASS  管理员签发 agent 令牌
PASS  agent 入房 ready
PASS  player 入房 ready
PASS  offer 原文透传
PASS  ice candidate 字段完整
PASS  22 字节输入帧透传
PASS  心跳计费
PASS  停止并结算
结果：全部通过
```

### 5.3 关键边界（curl / 脚本实跑）

```text
注册重名                         -> 409 / 40900
错误密码 / 不存在用户            -> 401 / 40100（同一文案）
禁用用户旧 JWT 访问 /api/me      -> 403 / 40300
gameId=0 / 非法画质              -> 400 / 40000
375 分余额不足预授权             -> 409 / 40901
第 3 个未结算会话                -> 409 / 40900
全部节点离线                     -> 409 / 40902
6 个并发建会话（上限 2）         -> 2×200 + 4×409，节点并发=2
8 个并发 stop/kill               -> 全部 200/closed，只结算一次
心跳 used=9s                     -> billedCents=6，同分钟再心跳仍为 6
余额 0 + 跨分钟心跳              -> status=closed, shouldStop=true, lastError=余额不足…，节点并发=0
90 秒无心跳（改库模拟）          -> closed, lastError=心跳超时自动结算，节点并发=0
closed 会话心跳/ ticket          -> 409 / 40903
越权会话详情/心跳/stop/ticket    -> 403 / 40300
路径 id=abc/0                    -> 400 / 40000；不存在 -> 404 / 40400
未知路径/错误方法                -> 404 JSON（修复后，见 4.1）
```

### 5.4 NodeAgent 开关与 VM 池（fake node-agent 19300）

```text
mode=200 建会话 -> running, vmName=fake-vm-1
  node-agent 收到 POST /api/vms {sessionId,imageId,gameId}
  launch 体：{sessionNo,signalingUrl,token,width:3840,height:2160,fps:60,bitrateKbps:40000,gameId,force:false}
  stop -> 收到 POST /api/vms/fake-vm-1/release {"reset":true}
mode=202 -> 创建响应 status=creating、estimatedReadySeconds=3；creating 心跳 billedCents=0；
  轮询到 ready 后先 launch 再 running；stop 后 release
mode=202stuck -> 4 秒后 status=failed「等待节点虚拟机就绪超时（4 秒）」，并发归零并 release
mode=500 -> HTTP 502 / 50200「节点分配虚拟机失败（HTTP 500）：池分配失败」，会话 failed，无 launch
mode=launchfail -> HTTP 502 / 50200「节点拉起 guest agent 失败（HTTP 500）：guest 启动失败」，
  会话 failed、release 已调用、节点并发 0
LaunchAgent=false -> 建会话直接 running，fake 的 launch 调用数 0
节点池代理 -> 200 {pool:{ready:2,…}, items:[…], total:N}；agentUrl 缺失/不可达 -> 502
节点心跳 -> 无/错令牌 401；ID/agentKey/name 均可定位；reportedActiveSessions 写入但 activeSessions 不变
```

### 5.5 三处删除与部署任务回归（修复后）

```text
删除有活跃会话的游戏            -> 409「该游戏仍有进行中的会话…」；结束后 200；再删 404
删除有子镜像的父盘              -> 409；删除有未完成任务的镜像 -> 409
删除有 pending 任务的节点       -> 409「节点仍有 1 个未完成的部署任务…」
任务完成后删除节点              -> 200；随后删除该镜像 -> 200
离线节点 / building 镜像 / action 不匹配 -> 409（文案与修复前一致）
failed 任务重试                 -> 200 pending，startedAt/finishedAt=null
pending 重试 / success 重试     -> 409
节点离线重试                    -> 409；镜像被删后重试 -> 409「任务对应的镜像已不存在，无法重试」
```

## 6. 仍存问题与风险

### P1（需跨组件或协议改动）

1. **分配请求超时会导致节点侧 VM 泄漏**：`allocateSessionVM` 只有拿到响应才知道 `vmName`；
   请求超时但节点实际已分配时，控制面无法释放该 VM（与 `docs/go-review.md` P1-5 一致）。
   控制面已保证自身失败回滚（并发归零、failed），需 node-agent 侧增加“按 sessionId 反查/租约回收”。
2. **agent 令牌没有续签通道**：TTL 2h，长会话中 agent 重启只能由管理员重新 `agent-command` 取命令；
   player 有 `ticket`，agent 没有。
3. **节点共享令牌未绑定节点身份**（`docs/go-review.md` P0-5）：任一 node-agent 可用同一 token
   领取/回报其他节点任务、上报其他节点心跳。需要 per-node token 或绑定校验，属协议级改动。

### P2（已确认影响有限，未改）

1. 心跳上报的 `capacity` 允许小于 `active_sessions`（管理端 PUT 会拒绝）：只会让该节点暂时不接新会话，
   不会超卖；如需强一致可在心跳侧取 `max(上报值, active_sessions)`。
2. `POST /api/admin/nodes/{id}/health` 成功/失败都会刷新 `last_heartbeat_at`，与“节点心跳”语义混用；
   管理后台依赖该时间戳展示“最近探测”，暂未拆分。
3. `usedSeconds=0`（创建后不足 1 秒停止）不产生扣费；已在文档写明，属计费粒度边界。
4. `limit` 传非法值时静默回落默认值而不是 400；`users`/`nodes`/`images` 无分页。
5. `agent-command` 对 closed/failed 会话仍签发 agent 令牌（管理后台会话页对全部行都会请求该接口，
   为不破坏 UI 未加终态限制）；令牌 TTL 2h，建议后续在协议层支持吊销。
6. 仓库内暂无 node-agent 侧的部署任务轮询客户端（`node-agent` 只实现了心跳）；
   `/api/node-agent/tasks` 已用 X-Node-Token 手工验证，真正下发需要执行侧接入。
7. SQLite 时间列是 TEXT（带本地时区偏移），`created_at >= ?` 属字符串比较；
   本环境固定 Asia/Shanghai 正常，进程时区变化或跨时区写库会让“今日”统计偏移。
8. 单连接 SQLite 把读写串成一条队（设计如此），统计类查询与大批量回收期间心跳会排队。

## 7. 契约与文档变更

- 代码：仅 `cloudgame/control/internal/api/{server,admin,images,deploy_tasks,node_agent,sessions}.go`，
  响应字段只新增（`message` 文案、409 分支、404 JSON 兜底），未删除/改名任何字段。
- 文档 `cloudgame/docs/control-api.md` 同步：错误响应说明（含 500/JSON 兜底）、`region` 参数、
  预授权/滚动窗口/欠费立即关闭/幂等/秒级边界、`limit` 缺省与上限、节点池代理接口、
  节点/游戏/镜像删除约束、充值上限与关闭行为、node 新增字段。
