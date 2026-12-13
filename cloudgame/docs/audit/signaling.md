# signaling 全功能复检

> 组件：`app/signaling/**`（云游戏信令服务）
> 复检日期：2026-12-13
> 代码基线：`06a1179` + 本次修复
> 测试端口：`18543`（临时配置；控制面/仓库默认端口未改，18443 复检期间被其他进程占用）
> 约束：不改 HTTP/WS 既有字段，不推倒重来，不新增单测；中文注释。

## 1. 结论

逐个功能用**两个真实 WebSocket 客户端**（临时 Go 程序，gorilla/websocket，位于 `/tmp/sigclient`，未入库）做了双端验证，
共执行 **140 项断言，0 失败**：

| 套件 | 断言数 | 结果 |
|---|---:|---|
| 全功能（HTTP/鉴权/hello/房间/中继/重复角色/慢客户端/退出） | 116 | 全部通过 |
| 长连接 ping/pong（空闲 65s） | 3 | 全部通过 |
| 写阻塞下的优雅退出 | 2 | 全部通过 |
| Origin/CORS 白名单 | 13 | 全部通过 |
| `-race` 并发压测 + 优雅退出 | 6 | 全部通过，`DATA RACE` 计数 0 |

修复了 **2 个功能性缺陷** 和 **2 个可靠性/运维问题**：

1. **环境变量注入密钥无法启动**：`conf.MustLoad` 会自动调用 `Config.Validate`，在 `applyEnvOverrides` 之前就因空密钥退出；
   导致只通过 `CG_STREAM_SECRET` / `CG_CONTROL_KEY` 注入的部署无法启动。
2. **优雅退出不保证 4003**：`http.Server.Shutdown` 不等待已劫持的 WebSocket，主进程先退出，写阻塞的客户端收到 1006；
   现已等待写协程排空并按原因补发关闭帧，退出过程中新连接也会被明确拒绝为 4003。
3. 对端关闭后发送方继续刷消息会**每包一条 info 日志**，已降为 debug，避免日志放大。
4. 写操作失败时只关闭 TCP、不补关闭帧，已改为先尝试按原因补发关闭帧。

HTTP/WS 消息字段未增删改；`ready`、`peer-joined/left`、`bye`、`error` 结构与原协议一致，
仅 `error.code` 在“服务退出中拒绝新连接”这一新场景下取新增值 `server_shutdown`，字段不变。

## 2. 功能清单与验证结果

### 2.1 HTTP 接口

| 功能 | 验证方式 | 结果 |
|---|---|---|
| `GET /healthz` | 200 + `{ok,rooms,clients}`，`Cache-Control: no-store` | 通过 |
| `HEAD /healthz` | 200 且无响应体 | 通过 |
| `POST /healthz` | 405 + `Allow: GET, HEAD` + `code=method_not_allowed` | 通过 |
| 未知路径 | 404 | 通过 |
| CORS 简单请求 | 回显 `Origin`、`Vary: Origin` | 通过 |
| `OPTIONS` 预检 | 204 + `Allow-Methods/Allow-Headers` | 通过 |
| `POST /api/token` 正常签发 | agent/player 均 200，`sessionId/role/expiresAt/ttlSeconds` 正确，HMAC 可外部复算 | 通过 |
| `/api/token` 控制面密钥 | 缺失/错误 → 401 `invalid_control_key`；常量时间比较 | 通过 |
| `/api/token` 方法 | GET → 405 | 通过 |
| `sessionId` 校验 | 空、空格、`/`、中文、换行、129 字符 → 400；128 字符 → 200 | 通过 |
| `role` 校验 | `""`/`admin`/`AGENT` → 400；`"player "` 经 TrimSpace 归一化为 player（既有宽松行为） | 通过 |
| `ttlSeconds` | 0/负数 → 默认 600；30 → 30；999999 → 86400（24h 上限） | 通过 |
| 非法 JSON / 错误字段类型 / 超大请求体 | 400 `invalid_body`（>4KiB 由 MaxBytesReader 拦截） | 通过 |
| `GET /api/ice` | 200，返回清洗后的 `iceServers`（空 URLs 项被丢弃） | 通过 |
| `/api/ice` 鉴权/方法 | 缺失/错误 key → 401；POST → 405；HEAD → 200 空体 | 通过 |
| 空 ICE 配置 | `ready.iceServers` 与 `/api/ice` 均返回 `[]` 而非 `null` | 通过 |

### 2.2 `/ws` 鉴权与 hello

| 场景 | 预期 | 实测 |
|---|---|---|
| 无 token / 格式错误 / 无签名段 / 签名错误 / 错误密钥 / 过期（含 exp=now） | HTTP 401 `token_invalid` | 通过 |
| 签名合法但 claims 非法（空 sid、role=admin） | HTTP 401 `token_invalid` | 通过 |
| 有效 token | HTTP 101 升级 | 通过 |
| 首帧非 hello / 首帧二进制 / 非法 JSON / 空 sessionId / 非法 role / 缺 type | `error.code=hello_invalid` + 关闭码 4004 | 通过 |
| token sid 与 hello.sessionId 不一致 | `session_mismatch` + 4004 | 通过 |
| token role 与 hello.role 不一致 | `role_mismatch` + 4004 | 通过 |
| 重复 hello | `duplicate_hello` + 4004 | 通过 |
| 入房后非法 JSON | `bad_message` + 4004 | 通过 |
| 10s 内不发 hello | 约 10s 后 `hello_invalid` + 4004 | 通过 |

### 2.3 房间与转发

| 场景 | 预期 | 实测 |
|---|---|---|
| agent 先入房 | `ready.peerCount=1`，`iceServers` 与配置一致 | 通过 |
| player 后入房 | player `ready.peerCount=2`；agent 收到 `peer-joined{role:player}` | 通过 |
| player 先入房 | player `ready.peerCount=1`；agent 入房后 player 收到 `peer-joined{role:agent}` | 通过 |
| 正常断开 / 断线重连 | 对端收到 `peer-left`；重连后 `ready.peerCount=2` 且链路可继续收发 | 通过 |
| `/healthz` 计数 | 入房后 rooms=1/clients=2，离开后归零 | 通过 |
| offer/answer | 含 CRLF、中文的文本逐字节一致 | 通过 |
| ICE candidate | `candidate/sdpMid/sdpMLineIndex/usernameFragment` 及额外字段逐字节保留 | 通过 |
| 业务 ping/pong | 双向原样转发 | 通过 |
| stream-info / request-keyframe | 原样转发 | 通过 |
| 二进制输入帧 | 22 字节二进制帧原样转发（BinaryMessage） | 通过 |
| 900KiB SDP | 逐字节一致 | 通过 |
| 恰好 1MiB 文本消息 | 通过并逐字节一致 | 通过 |
| 1MiB+1 字节 | gorilla 关闭码 1009，消息不转发；对端收到 `peer-left` | 通过 |
| 无对端时发送 | 返回 ErrNoPeer 但不断连，后续仍可入房 | 通过 |

### 2.4 重复角色、慢客户端、bye、关闭码

| 场景 | 预期 | 实测 |
|---|---|---|
| 同角色新连接 | 旧连接收到 4001 `duplicate-role`；新连接正常收发 | 通过 |
| 踢旧连接时的对端 | 只收到新连接的 `peer-joined`，不会收到旧连接的 `peer-left`（不会误删新连接） | 通过 |
| player 重复连接 | 与 agent 对称，旧连接 4001 | 通过 |
| 慢客户端 | 对端 400×64KiB（26,230,800 字节）后写队列满 → 慢端 4002 `slow-consumer`；发送方收到 `peer-left` 且保持在线 | 通过 |
| `bye` | 对端先收到 `bye`；发送方 1000 正常关闭；对端随后收到 `peer-left` | 通过 |
| 关闭码覆盖 | 4001 / 4002 / 4003 / 4004 均实测触发 | 通过 |

### 2.5 心跳与优雅退出

| 场景 | 预期 | 实测 |
|---|---|---|
| 客户端发起 WS ping | 服务端自动回 pong | 通过 |
| 服务端 25s ping、客户端回 pong | 空闲 65s 连接不断；至少收到 2 次 ping；业务消息仍可送达 | 通过 |
| SIGTERM | 双方收到 4003 `server-shutdown`；进程退出；`/healthz` 不可访问 | 通过 |
| SIGTERM + 对端写阻塞 | 修复前：1006 unexpected EOF；修复后：4003 `server-shutdown` | 通过 |
| 退出中新建连接 | 拒绝入房，回 `error.server_shutdown` + 4003 | 代码路径覆盖（退出期竞争窗口） |

### 2.6 配置、Origin、并发

| 场景 | 预期 | 实测 |
|---|---|---|
| 缺 `Auth.Secret` / `Auth.ControlKey` 且无环境变量 | 启动失败并给出中文原因 | 通过 |
| 仅环境变量注入密钥 | 修复前：`conf.MustLoad` 报 `Auth.Secret 不能为空`；修复后：正常启动、`/api/token` 用注入的 key 返回 200 | 通过 |
| `CG_ENV=production` + 仓库默认密钥（含前后空格） | 拒绝启动 | 通过 |
| `CG_ENV=production` + 随机密钥 | 正常启动 | 通过 |
| AllowedOrigins 白名单 | 命中项（含大小写/尾斜杠差异）101；未命中 403；无 Origin 的非浏览器客户端放行 | 通过 |
| CORS 白名单 | 只对允许来源回显 ACAO；预检对不允许来源不回显 | 通过 |
| 24 并发 worker × 6s 建连/入房/互发/踢人/bye/断开 | 无 panic；`-race` 下 `DATA RACE` 计数 0；随后 SIGTERM 正常退出 | 通过 |

## 3. 修复点

### 3.1 环境变量注入密钥失效（功能缺陷）

- 根因：`conf.MustLoad` 通过 go-zero `mapping` 自动调用 `Config.Validate()`；原 `Validate` 在 `applyEnvOverrides` 之前就要求 `Auth.Secret/ControlKey` 非空，
  因此“配置文件留空 + 环境变量注入”的部署必然启动失败，与 `docs/security.md` 的部署方式冲突。
- 修复：
  - `app/signaling/internal/config/config.go:31,34`：`Secret`/`ControlKey` 加 `json:",optional"`，允许先加载空值；
  - `app/signaling/internal/config/config.go:49-96`：拆成 `Normalize()`（补默认值/清洗，不校验密钥）与 `Check()`（校验密钥），
    并在注释中说明**故意不命名为 `Validate`**，避免 `conf.MustLoad` 提前校验；
  - `app/signaling/signaling.go:43-48`：固定顺序 `conf.MustLoad → Normalize → applyEnvOverrides → Check`。
- 验证：空配置无环境变量退出码 1；`CG_STREAM_SECRET=env-secret CG_CONTROL_KEY=env-key` 启动成功，`/healthz=200`、`/api/token=200`；
  production + 默认密钥仍拒绝，production + 随机密钥可启动。

### 3.2 优雅退出不保证 4003（功能缺陷）

- 根因：WebSocket 升级后连接已被 `http.Server` 劫持，`srv.Shutdown()` 不会等待；`hub.Shutdown()` 只 `Close` 队列，
  主进程可能先退出。对端写阻塞时 `writePump` 还阻塞在 `WriteMessage`，关闭帧发不出去。修复前实测客户端收到 **1006 unexpected EOF**。
- 修复：
  - `app/signaling/internal/hub/hub.go:176-179`：新增 `closing`（退出标记）与 `activeConns`（已入房且写协程存活的连接数）；
  - `app/signaling/internal/hub/hub.go:197-198,205-218`：`RegisterResult.Rejected`；退出流程开始后 `Register` 拒绝入房，正常入房时计数 +1；
  - `app/signaling/internal/hub/hub.go:293-319`：`ConnFinished()` 与 `WaitDrained(timeout)`；
  - `app/signaling/internal/hub/hub.go:324`：`Shutdown` 先置 `closing=true`；
  - `app/signaling/internal/handler/ws.go:116-120`：退出中拒绝新连接，回 `error.server_shutdown` + 4003；
  - `app/signaling/internal/handler/ws.go:219`：写协程退出时 `ConnFinished()`；
  - `app/signaling/internal/handler/ws.go:229-234`：写失败时先 `flushAndClose`，尽量补发关闭帧；
  - `app/signaling/signaling.go:29-31,88-95`：关闭 HTTP 后最多再等 3s 让写协程排空，超时才强制退出；
  - `app/signaling/signaling.go:36-38`：把 go-zero `proc` 的默认 5.5s 强杀窗口放宽到 15s（HTTP 关停上限 10s + 排空 3s）；
  - `app/signaling/signaling.go:80-82`：收到信号后 `stop()`，让 15s 超时强杀/用户第二次 Ctrl+C 真正生效。
- 验证：修复前 `code=1006`；修复后 `code=4003 reason=server-shutdown`；普通退出约 12ms、写阻塞退出约 11ms 完成。

### 3.3 日志放大与写失败补帧（可靠性/运维）

- `app/signaling/internal/handler/ws.go:321-325`：对端已关闭后的丢弃日志从 `Infof` 降为 `Debugf`。
  慢客户端测试中发送方继续发 400 条消息时，原实现会为每条被丢弃的消息打一行 info（数百行）；修复后不再刷屏。
- `app/signaling/internal/handler/ws.go:229-234`：数据写失败时先按当前断开原因补发关闭帧，再退出写协程；
  覆盖“写超时/退出时写阻塞”场景，避免只剩 TCP 断开（1006）。

### 3.4 未改动但已确认的协议行为

- `sessionId`/`role` 先 `TrimSpace`：这是既有行为，测试按归一化验收（`"player "` → `player`，`" sid "` → `sid`）。
- 同角色重连：对端会再次收到 `peer-joined`，但**不会**收到旧连接的 `peer-left`；旧连接被 4001 踢掉且无法再转发。
- 服务端只解析 `type`，不解析 SDP/ICE；大 SDP 与候选字段逐字节透传。

## 4. 验证命令与结果

### 4.1 构建与静态检查

```bash
cd /Users/he/devops/go-docker-manage
gofmt -l app/signaling                 # 无输出
go build ./app/signaling/...            # 通过
go vet ./app/signaling/...              # 通过
go test ./app/signaling/...             # 无测试文件（按约束未新增单测）
go build -race -o /tmp/signaling-audit-race ./app/signaling   # 通过
```

### 4.2 服务启动（临时配置，18543）

```bash
/tmp/signaling-audit -f /tmp/sig-audit.yaml   # ListenOn: 127.0.0.1:18543
curl -s http://127.0.0.1:18543/healthz
# {"clients":0,"ok":true,"rooms":0}
```

临时配置使用独立密钥 `audit-stream-secret` / `audit-control-key` 与测试 STUN/TURN；不修改仓库 `etc/signaling.yaml` 的 8443 默认值。

### 4.3 双端测试套件

测试程序为临时 Go 模块 `/tmp/sigclient`（gorilla/websocket），每个用例建立 agent/player 两条真实 WS 连接。

```bash
SIG_BASE=http://127.0.0.1:18543 SIG_SUITE=full    /tmp/sigclient/sigclient
# SUMMARY pass=116 fail=0

SIG_BASE=http://127.0.0.1:18543 SIG_SUITE=idle    /tmp/sigclient/sigclient
# 65s 空闲 + 业务 ping：SUMMARY pass=3 fail=0

SIG_BASE=http://127.0.0.1:18543 SIG_SUITE=blocked /tmp/sigclient/sigclient
# 对端写阻塞 + SIGTERM：SUMMARY pass=2 fail=0（4003）

SIG_BASE=http://127.0.0.1:18545 SIG_SUITE=origin  /tmp/sigclient/sigclient
# Origin/CORS：SUMMARY pass=13 fail=0

SIG_BASE=http://127.0.0.1:18544 SIG_SUITE=chaos   /tmp/sigclient/sigclient
# -race 服务：SUMMARY pass=6 fail=0；DATA RACE 计数 0
```

关键实测值：

- 1MiB 边界：`Exactly1MiB` 通过；`1MiB+1` 收到关闭码 `1009`，对端收到 `peer-left`。
- 慢客户端：发送 `400 × 64KiB = 26,230,800` 字节后，慢端关闭码 `4002 reason=slow-consumer`。
- 重复角色：旧连接关闭码 `4001 reason=duplicate-role`；新连接 ready `peerCount=2` 且可继续转发。
- `bye`：发送方 `1000`，对端先收 `bye` 再收 `peer-left`。
- 优雅退出：普通与写阻塞两种场景均为 `4003 reason=server-shutdown`，进程在约 11ms 内退出；`/healthz` 连接失败。
- `-race` 压测：24 worker × 6s，`connErr=0`，`DATA RACE=0`，退出码 0。

## 5. 仍存问题与剩余风险

| 级别 | 问题 | 说明/建议 |
|---|---|---|
| P2 | 令牌走 URL query（`/ws?token=`） | 可能进入反代/access log/浏览器历史；协议侧建议后续改子协议或首帧携带，本次不改契约。 |
| P2 | `/api/token` 仅凭共享 `X-Control-Key` 可为任意 sid 签发 | 生产应按 `docs/security.md` 禁用或加网络白名单；建议后续加调用方身份与限流。 |
| P2 | 无 per-IP/全局限流、无房间总数上限 | 持有合法 token/控制面密钥时可大量建连；当前只靠 1 agent + 1 player/房间与写队列限制。 |
| P2 | 已连接令牌到期不重验 | 令牌只在握手时校验，长会话中过期不会断开；与协议“无鉴权刷新”一致。 |
| P2 | 慢客户端极端场景仍可能收不到关闭帧 | 写阻塞时关闭帧排在数据后；若客户端始终不读，3s 排空后进程退出，客户端可能看到 1006。4002/4003 的常规路径已验证。 |
| P3 | `hello.client` 无长度上限 | 仅用于日志（`%q` 转义），但最长可占 1MiB；建议后续按 64/128 字符截断。 |
| P3 | 超过 1MiB 由 gorilla 以 1009 断开 | 不是协议定义的 4004；客户端需同时处理 1009/1006。 |
| P3 | `/api/token` 超大请求体返回 400 而非 413 | 语义可优化，不影响功能。 |
| P3 | `role`/`sessionId` 接受前后空格并归一化 | 既有宽松行为；如要严格拒绝需评估客户端兼容性。 |
| P3 | 无 Prometheus/结构化指标 | 目前只有日志与 `/healthz` 计数；排障依赖日志。 |

## 6. 复检结论

- 任务清单中的 HTTP/WS 功能全部跑通；真实双端覆盖了 agent 先/player 先、断线重连、超大 SDP、1MiB 边界、重复角色、慢客户端、bye、4001-4004、ping/pong、优雅退出。
- 本次只做外科式修复，未改任何既有消息字段；仅新增内部 `RegisterResult.Rejected` 与退出期 `server_shutdown` 错误码取值。
- 建议后续排期：令牌传输方式、限流/房间上限、`hello.client` 截断、监控指标。

