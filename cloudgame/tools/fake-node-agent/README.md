# fake-node-agent（开发用假 node-agent）

`cloudgame/tools/fake-node-agent` 是一个只用 Go 标准库实现的假节点代理。它不依赖 Windows、Hyper-V 或
guest 镜像，用内存池模拟 node-agent 的虚拟机管理接口，让控制面在 macOS 上也能走通：

```text
控制面创建会话 -> POST /api/vms（200 或 202）-> POST /api/vms/{name}/launch
             -> 会话 running -> 停止会话 -> POST /api/vms/{name}/release -> VM 回池
```

接口契约与 [`../../node-agent/internal/api/server.go`](../../node-agent/internal/api/server.go)、
[`../../docs/integration.md`](../../docs/integration.md) 保持一致；HTTP 统一返回
`{"code":0,"msg":"ok","data":...}`，错误码和 HTTP 状态也按 node-agent 的规则映射。

## 1. 能做什么

- `GET /healthz`、`GET /api/pool`、`GET /api/vms` 的真实形状数据；
- `POST /api/vms` 分配一台内存 VM，默认 200 直接 `allocated`；
- `-queue` 时返回 202 + `queued/estimatedReadySeconds`，2-5 秒后由后台协程转 `allocated`；
- `POST /api/vms/{name}/launch` 记录 sessionNo、token、分辨率、帧率、码率和 gameId，返回伪造 PID；
- 同一 VM + 同一 sessionNo 重复 launch 返回 `already=true`，`force=true` 时重新生成 PID；
- `POST /api/vms/{name}/release` 默认软重置回池，重复释放幂等返回 `noop`；
- `DELETE /api/vms/{name}` 从内存池删除；
- `POST /api/pool/replenish` 手动补 ready 实例；
- 配置 `-token` 后，`/api/*` 校验 `X-Node-Token` 或 `Authorization: Bearer`，与 node-agent 一致；
- 每次请求打印方法、路径、状态码和耗时；分配/launch/release 另有中文业务日志。

## 2. 不能做什么

- 不创建真实 VM、不做差分盘、不跑 PowerShell、不拉起 `cg-agent.exe`；
- `launch` 只记录参数并返回假 PID，不会连接信令，也不会产生真实画面；
- 不发送反向心跳、不轮询部署任务（reset/reinstall/update）；
- 状态只在内存中，进程退出即丢失；没有 `pool.json`，也没有超时自愈和巡检；
- 不校验镜像/游戏池配置：任意 `imageId`/`gameId` 都能分配，ready 实例可被任意游戏复用；
- `GET /api/vms` 的每台 VM 会额外带一个 `launch` 字段（fake 专用，token 不会返回）。

## 3. 构建与启动

仓库使用单一根 `go.mod`，本工具**不新增任何第三方依赖**：

```bash
go build -o /tmp/fake-node-agent ./cloudgame/tools/fake-node-agent
go vet ./cloudgame/tools/fake-node-agent/...

# 直接运行；默认监听 :18091，不要占用控制面的 8090 和信令的 8443
go run ./cloudgame/tools/fake-node-agent -addr :18091 -token dev-node-token -prewarm 2 -max 8
```

模拟冷启动排队（控制面会拿到 202，轮询到 `allocated` 后再 launch）：

```bash
go run ./cloudgame/tools/fake-node-agent -addr :18091 -token dev-node-token -prewarm 1 -max 4 -queue -queue-min 2 -queue-max 5
```

不配置 `-token` 时 `/api/*` 不鉴权，适合临时排障；`/healthz` 和 `/` 始终不鉴权（与 node-agent 相同）。

## 4. 参数

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-addr` | `:18091` | HTTP 监听地址；只监听本机时可用 `127.0.0.1:18091`。 |
| `-token` | 空 | 共享令牌；非空时 `/api/*` 需要 `X-Node-Token` 或 `Authorization: Bearer`。 |
| `-node-id` | `fake-node-1` | 节点标识，写入响应并参与 VM 名。 |
| `-node-name` | 同 `-node-id` | 节点显示名。 |
| `-image-id` | `win11-base` | 分配请求未带 `imageId` 时的默认值。 |
| `-game-id` | `default` | 分配请求未带 `gameId` 时的默认值。 |
| `-prefix` | `cg` | VM 名前缀，最终形如 `cg-fake-node-1-0001`。 |
| `-prewarm` | `2` | 启动时创建的 ready VM 数量。 |
| `-max` | `8` | 内存池容量上限。 |
| `-queue` | `false` | 模拟冷启动：每次分配先返回 202，延迟后转 allocated。 |
| `-queue-min` | `2` | 排队最短秒数。 |
| `-queue-max` | `5` | 排队最长秒数。 |

## 5. 接口速查

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/healthz` | 进程/池健康，`status=ok`。 |
| GET | `/api/pool` | 池汇总：ready/allocated/creating/capacity/prewarmTarget/pools。 |
| GET | `/api/vms` | 全部 VM 快照、`total` 与池汇总；控制面用它轮询 202 后的状态。 |
| POST | `/api/vms` | 分配；默认 200，`-queue` 时 202。 |
| POST | `/api/vms/{name}/launch` | 记录 launch 参数并返回 `{ok,vmName,sessionNo,pid,already}`。 |
| POST | `/api/vms/{name}/release` | 释放回池；`{"reset":false}` 直接删除。 |
| DELETE | `/api/vms/{name}` | 从内存池删除；支持 `?deleteDisk=true`（仅回显）。 |
| POST | `/api/pool/replenish` | `{"count":n}`；`count=0` 补到 `-prewarm` 水位。 |

分配请求：

```json
{"sessionId":"CG202612130001","imageId":"win11-base","gameId":"3"}
```

200 分配成功（节选）：

```json
{"code":0,"msg":"ok","data":{
  "vmName":"cg-fake-node-1-0001",
  "sessionId":"CG202612130001",
  "queued":false,"reused":false,"guestHost":"",
  "vm":{"vmName":"cg-fake-node-1-0001","state":"allocated","sessionId":"CG202612130001"},
  "pool":{"ready":1,"allocated":1,"capacity":8}
}}
```

`-queue` 时 HTTP 202：

```json
{"code":0,"msg":"accepted","data":{
  "vmName":"cg-fake-node-1-0001",
  "queued":true,"estimatedReadySeconds":3,
  "vm":{"state":"creating","sessionId":"CG202612130001"}
}}
```

launch 请求与响应：

```json
{
  "sessionNo":"CG202612130001",
  "signalingUrl":"ws://127.0.0.1:8443/ws",
  "token":"<guest agent token>",
  "width":1920,"height":1080,"fps":60,"bitrateKbps":15000,
  "gameId":"3","force":false
}
```

```json
{"ok":true,"vmName":"cg-fake-node-1-0001","sessionNo":"CG202612130001","pid":4321,"already":false}
```

重复调用同一 `sessionNo` 返回 `already:true` 和原 PID；`force:true` 会生成新 PID。launch 参数只记录在内存，
`GET /api/vms` 的 `launch` 字段会展示 sessionNo/分辨率/码率/PID，但**不返回 token**。

释放的 `action`：

| VM 当前状态 | 结果 |
|---|---|
| `allocated` | `soft_reset`，回到 ready，`resets+1`。 |
| `ready` | `noop`，重复释放不会再次重置。 |
| `creating` | `cancel_create`（202），解除会话绑定，延迟结束后回 ready。 |
| `allocated` + `reset=false` | `destroy`（202），直接从内存池删除。 |
| 不存在 | 404。 |
| 会话不匹配 | 409。 |

## 6. 控制面配置

控制面 `etc/control.yaml` 打开节点代理，并让令牌与 fake 的 `-token` 一致：

```yaml
NodeAgent:
  # 控制面调用 node-agent 的共享令牌，对应 fake 的 -token；请求头是 X-Node-Token
  Token: "dev-node-token"
  # 建会话时向节点的 agentUrl 申请 VM
  Enabled: true
  # 分配成功后自动调用 launch；fake 会立即返回成功
  LaunchAgent: true
  ImageID: win11-base
  TimeoutMs: 5000
  # 202 排队时的轮询间隔；联调可以调小，方便观察 creating -> allocated
  PollIntervalMs: 500
  ReadyTimeoutSeconds: 30
```

然后给控制面节点配置 `agentUrl` 与 `agentKey`（管理后台节点编辑，或走管理接口）：

```bash
# 1) 管理员登录，取 token
TOKEN=$(curl -s -X POST http://127.0.0.1:8090/api/auth/login \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"admin123"}' | jq -r ".data.token")

# 2) 更新已有节点（把 1 换成实际节点 ID），或 POST /api/admin/nodes 新建
curl -s -X PUT http://127.0.0.1:8090/api/admin/nodes/1 \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agentKey":"fake-node-1","agentUrl":"http://127.0.0.1:18091"}'
```

- `NodeAgent.Token` 是控制面主动调用节点的共享令牌，必须等于 fake 的 `-token`；
- 节点独立 `agentToken` 用于 node-agent 反向心跳/领取任务；fake 不反向心跳，所以不配置也能联调；
- 节点容量 `capacity` 建议不大于 fake 的 `-max`；
- 后续创建会话会先进入 `creating`，分配返回 200 后立即 launch 并转 `running`；
- 若 fake 使用 `-queue`，控制面会按 `PollIntervalMs` 轮询 `GET /api/vms`，看到 `allocated` 后 launch。

## 7. curl 演示

```bash
BASE=http://127.0.0.1:18091
TOKEN=dev-node-token

# 健康检查（无需令牌）
curl -s $BASE/healthz | jq

# 池状态；其他 /api/* 请求带 X-Node-Token 或 Authorization: Bearer
curl -s -H "X-Node-Token: $TOKEN" $BASE/api/pool | jq

# 分配：默认 200；带 -queue 启动时这里返回 202
ALLOC=$(curl -s -X POST $BASE/api/vms \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{"sessionId":"CG-DEMO-0001","imageId":"win11-base","gameId":"3"}')
echo "$ALLOC" | jq
VM=$(echo "$ALLOC" | jq -r ".data.vmName")

# 拉起 guest agent（fake 只记录参数）
curl -s -X POST "$BASE/api/vms/$VM/launch" \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{
    "sessionNo":"CG-DEMO-0001",
    "signalingUrl":"ws://127.0.0.1:8443/ws",
    "token":"guest-token-demo",
    "width":1920,"height":1080,"fps":60,"bitrateKbps":15000,
    "gameId":"3"
  }' | jq

# 再调一次：already=true，PID 不变
curl -s -X POST "$BASE/api/vms/$VM/launch" \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{"sessionNo":"CG-DEMO-0001","signalingUrl":"ws://127.0.0.1:8443/ws",
       "token":"guest-token-demo","width":1920,"height":1080,"fps":60,
       "bitrateKbps":15000,"gameId":"3"}' | jq

# 查看 VM 与最近一次 launch 记录
curl -s -H "X-Node-Token: $TOKEN" $BASE/api/vms | jq

# 释放回池
curl -s -X POST "$BASE/api/vms/$VM/release" \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{"reset":true,"sessionId":"CG-DEMO-0001"}' | jq

# 重复释放：action=noop
curl -s -X POST "$BASE/api/vms/$VM/release" \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{"reset":true,"sessionId":"CG-DEMO-0001"}' | jq

# 补一台 ready；count=0 表示补到 -prewarm 水位
curl -s -X POST $BASE/api/pool/replenish \
  -H "Content-Type: application/json" -H "X-Node-Token: $TOKEN" \
  -d '{"count":1}' | jq

# 删除
curl -s -X DELETE "$BASE/api/vms/$VM" -H "X-Node-Token: $TOKEN" | jq
```

`jq` 只是方便查看；没有安装时直接看原始 JSON 即可。

## 8. 与真 node-agent 的差异

| 项目 | 真 node-agent | fake-node-agent |
|---|---|---|
| 运行环境 | Windows + Hyper-V + PowerShell Direct | 任意平台，纯 Go 标准库 |
| VM 与差分盘 | 实际创建/重置/销毁 | 内存记录，`diffPath` 是 `memory://...` 假路径 |
| 分配耗时 | 池空需要真实开机（秒级到分钟级） | 默认立即 200；`-queue` 用 2-5 秒模拟排队 |
| launch | 在 guest 内启动 `cg-agent.exe`，自检进程 | 记录参数，返回随机 PID，不启动进程 |
| 池命中条件 | 必须匹配已配置的 `(imageId, gameId)` 池 | 任意 image/game 均可复用 ready 实例 |
| guestHost | 当前也留空，由 agent 注册/心跳补全 | 恒为空 |
| 释放 | 软重置/硬重置/销毁，可能返回 202 | 立即回 ready；`reset=false` 直接删除 |
| 反向心跳 | 有，`POST /api/admin/nodes/{nodeKey}/heartbeat` | 无；控制面只主动调用本工具 |
| 部署任务 | 轮询 reset/reinstall/update | 无 |
| 持久化 | `pool.json` + 会话目录，重启可恢复 | 无，重启清零 |
| 自愈/巡检 | 有 | 无 |
| `GET /api/vms` | 只返回 pool.VM 字段 | 额外返回 `launch` 观测字段（不含 token） |

## 9. 联调检查清单

1. 启动 fake：日志出现 `内存池初始化：ready=N 台` 和 `fake-node-agent 监听 :18091`；
2. `curl -s http://127.0.0.1:18091/healthz | jq` 返回 `status=ok`；
3. 控制面 `NodeAgent.Enabled=true`，节点 `agentUrl=http://127.0.0.1:18091`，`NodeAgent.Token` 与 `-token` 一致；
4. 创建会话：控制面会话先 `creating`，fake 日志出现分配/launch，随后会话 `running`；
5. `GET /api/vms` 中该 VM 为 `allocated`，`launch.sessionNo` 与请求一致；
6. 停止会话：fake 日志出现 `软重置完成`，VM 回到 `ready`，`resets` 加一；
7. 想看 202 流程时用 `-queue` 重启 fake，再创建会话，观察控制面轮询和 `creating -> allocated`；
8. 结束联调后 Ctrl+C，fake 会优雅退出并打印 `已退出`。

## 10. 本地验证命令

```bash
go build -o /tmp/fake-node-agent ./cloudgame/tools/fake-node-agent
go vet ./cloudgame/tools/fake-node-agent/...

# 启动 18091，用 curl 跑一遍分配/launch/release；不会占用 8090/8443
go run ./cloudgame/tools/fake-node-agent -addr :18091 -token dev-node-token -prewarm 2
```

注意：fake 只用于开发联调，不要部署到生产或暴露到公网。
