# node-agent（Windows GPU-P 节点代理）

`cloudgame/node-agent` 是运行在 Windows 宿主机上的单实例代理，负责管理 GPU-P 虚拟机预热池：
**不重装系统、不复制系统盘，只丢弃会话差分盘**，让玩家“点开始”时直接命中一台已开机就绪的实例。

设计细节见 [`../docs/node-runtime.md`](../docs/node-runtime.md)、[`../docs/pc-farm.md`](../docs/pc-farm.md)，
控制面接口见 [`../docs/control-api.md`](../docs/control-api.md)。

## 1. 指标与实现对照

| 指标 | 目标 | 实现 |
|---|---|---|
| 池命中分配 | P95 < 1s | `POST /api/vms` 只做选池 + 写 `pool.json`，不执行 PowerShell |
| 池命中首帧 | < 5s | 预热实例已 `Start-VM` 并通过 Integration Services Heartbeat |
| 软重置 | < 3s | PowerShell Direct 执行 guest 内 `reset-session.ps1` |
| 硬重置 | < 40s，后台 | 关机 → 删 L2 → `New-VHD -Differencing` → 开机 → 等心跳 |
| 单机并发 | 8 路（按卡调整） | `MaxVMs`，GPU-P 分区 |
| 补池 | 每 2s 对账 | `ReconcileSeconds`，实际创建并发 ≤ `MaxConcurrentCreates` |
| 开机就绪 | 120s 超时 | 轮询 Integration Services Heartbeat，超时转 `failed` 销毁重建 |

## 2. 磁盘与状态

```text
C:\cg\
  images\<imageId>\
    system.vhdx            # L0：Windows + 驱动 + 运行库 + cg-agent，只读
    games\<gameId>.vhdx    # L1：差分盘，父盘 L0，装游戏/平台，只读
    meta.json              # 镜像流水线写入的版本/驱动/hash（node-agent 只读）
  sessions\<vmName>\
    disk.vhdx              # L2：差分盘，父盘 L1，可写，会话结束丢弃
    state.json             # 分配信息：sessionId/gameId/时间/重置次数
  pool.json                # 池状态，node-agent 单写（同目录 pool.json.lock）
  logs\
```

差分链：`disk.vhdx → games\<gameId>.vhdx → system.vhdx`。改父盘/换镜像必须先关机；
GPU-P 虚拟机**不能**使用 Hyper-V checkpoint/快照/热迁移，创建时会禁用检查点。
硬重置删 L2 前会校验 `VhdType=Differencing`、`ParentPath` 非空且父盘存在；
校验失败会拒绝删盘并转 `failed` 清理重建，避免误删基础镜像或把 VM 留在缺盘状态。

池状态机：

```text
creating → ready → allocated → resetting(soft) → ready
                      ↘ resetting(hard) → ready
任意状态 → failed → 销毁重建
```

`pool.json` 记录字段：`vmName/imageId/gameId/state/diffPath/createdAt/allocatedAt/readyAt/resetAt/sessionId/resets/failures/lastError`。
`resetAt` 是最近一次进入 `resetting` 的时间，巡检用它判定“重置超时”（不能用 `createdAt`，复用实例的创建时间可能已过去几小时）。
node-agent 是唯一写者：进程内互斥 + `pool.json.lock` 文件锁，写入使用临时文件 + rename 原子替换。

## 3. 目录结构

```text
cloudgame/node-agent/
  main.go                  # 配置加载、HTTP 服务、心跳、优雅退出
  etc/node-agent.yaml      # 配置示例
  internal/config/         # 配置校验与默认值
  internal/hyperv/         # PowerShell 封装：Create/Start/SoftReset/HardReset/Destroy
  internal/pool/           # 预热池、状态机、pool.json、补池与巡检
  internal/api/            # HTTP JSON 接口
  internal/control/        # 控制面心跳
  internal/deploy/         # 控制面部署任务轮询与 reset/reinstall/update 执行
  README.md
```

## 4. 构建与测试

仓库使用单一根 `go.mod`，node-agent **不新增任何依赖**（标准库 + go-zero conf/logx）。

```bash
# macOS / Linux 上编译（不执行 Hyper-V）
go build ./cloudgame/node-agent/...
go test ./cloudgame/node-agent/...
go vet ./cloudgame/node-agent/...

# 交叉编译 Windows 可执行文件
GOOS=windows GOARCH=amd64 go build -o cg-node-agent.exe ./cloudgame/node-agent
```

单元测试使用内存假后端，不会启动真实 Hyper-V；可在 macOS/CI 上直接运行。

## 5. 配置

完整示例见 [`etc/node-agent.yaml`](etc/node-agent.yaml)。核心字段：

| 字段 | 默认值 | 说明 |
|---|---|---|
| `ListenOn` | `0.0.0.0:8091` | HTTP 管理接口地址；建议只监听内网。 |
| `NodeID` / `NodeName` | `node-1` / NodeID | 节点标识；参与心跳路径与虚拟机名前缀。 |
| `VMRoot` | `C:\cg` | 数据根目录；服务方式运行必须写绝对路径。 |
| `ImagesRoot` | `<VMRoot>\images` | L0/L1 镜像目录。 |
| `SessionsRoot` | `<VMRoot>\sessions` | L2 会话盘与 `state.json`。 |
| `PoolStatePath` | `<VMRoot>\pool.json` | 池状态；同目录生成 `.lock`。 |
| `ImageID` / `GameID` | `win11-base` / `default` | 默认镜像/游戏；请求未指定时使用。 |
| `GoldenImage` | 空 | 兼容旧配置：默认镜像的 `system.vhdx` 不存在时作为 L0。 |
| `Pools` | 由默认 image/game 生成一个池 | 多游戏池：`ImageID/GameID/PrewarmCount`。 |
| `PrewarmCount` | `2` | 默认池预热水位；显式 0 表示不预热。 |
| `MaxVMs` | `8` | 单机虚拟机上限（含预热/占用/重置/异常）。 |
| `CPUs` / `MemoryMB` | `8` / `16384` | 每台虚拟机规格；GPU-P 必须关闭动态内存。 |
| `SwitchName` | `Default Switch` | Hyper-V 虚拟交换机。 |
| `EnableGpuPartition` | `true` | 是否 `Add-VMGpuPartitionAdapter`；无 GPU-P 的验证机设 false。 |
| `AutoCreateGameDisk` | `true` | L1 不存在时是否自动创建差分盘（生产建议由镜像流水线生成）。 |
| `ReconcileSeconds` | `2` | 预热补池对账间隔。 |
| `HealthCheckSeconds` | `15` | 实际 VM 心跳/状态巡检间隔。 |
| `MaxConcurrentCreates` | `2` | 同时创建（含开机等待）上限，避免开机风暴。 |
| `BootTimeoutSeconds` | `120` | 等 Integration Services Heartbeat 的超时。 |
| `CommandTimeoutSeconds` | `300` | 单条 PowerShell 超时。 |
| `SoftResetTimeoutSeconds` | `30` | 软重置超时（目标 <3s）。 |
| `SoftResetAllUserTemp` | `true` | 软重置时给 guest 脚本加 `-AllUserTemp`，清理所有用户临时目录。 |
| `HardResetEvery` | `20` | 自上次硬重置后，软重置 N 局后下一局改硬重置（建议 10–20）。 |
| `HardResetSessionSeconds` | `7200` | 单局超过 2 小时释放时直接硬重置。 |
| `ColdStartEstimateSeconds` | `40` | 池空时返回给控制面的预计等待秒数。 |
| `GuestUser` / `GuestPassword` | 空 | PowerShell Direct 凭据；未配置时释放自动走硬重置。 |
| `GuestCredentialFile` | 空 | guest 凭据 JSON 文件，优先于上两项；建议 ACL 限制。 |
| `ResetScriptPath` | `C:\cg\reset-session.ps1` | **guest 内**软重置脚本路径。 |
| `AgentExe` | `C:\cg\agent\cg-agent.exe` | **guest 内** cg-agent 路径；`launch` 接口启动它。 |
| `LaunchTimeoutSeconds` | `15` | 通过 PowerShell Direct 在 guest 内启动 cg-agent 的超时。 |
| `ControlURL` / `Token` | 空 | 控制面地址与该节点的独立令牌；`Token` 每台节点必须不同，并与管理端节点 `agentToken` 一致；为空关闭心跳。 |
| `TaskEnabled` | `true` | 部署任务轮询开关；`ControlURL`/`Token` 任一为空时自动关闭。 |
| `TaskPollSeconds` | `5` | 部署任务空闲轮询间隔；领取失败按 5s→30s 指数退避。 |
| `HeartbeatSeconds` | `10` | 心跳间隔。 |
| `APIToken` | 空 | 入站管理接口共享令牌（控制面调用时携带，对应 control 的 `NodeAgent.Token` / `CG_NODE_TOKEN`）；非空时 `/api/*` 需要 `Authorization: Bearer`。与上面的节点 `Token` 是两枚不同的令牌。 |
| `PowerShellPath` | `powershell.exe` | PowerShell 可执行文件。 |
| `VMPrefix` | `cg` | 虚拟机名前缀，同一宿主机唯一。 |

guest 凭据也可以通过环境变量注入（`conf.UseEnv`）：

```yaml
GuestUser: cgadmin
GuestPassword: ${CG_GUEST_PASSWORD}
```

或使用 ACL 限制的 JSON 文件：

```json
{"username":"cgadmin","password":"..."}
```

## 6. 运行与注册 Windows 服务

以**管理员身份**启动 PowerShell：

```powershell
.\cg-node-agent.exe -f C:\cg\etc\node-agent.yaml
```

首次建议前台运行，确认日志出现“虚拟机池已启动”且 `GET /healthz` 正常，再注册服务：

```powershell
sc.exe create cg-node-agent binPath= "C:\cg\cg-node-agent.exe -f C:\cg\etc\node-agent.yaml" start= auto DisplayName= "CloudGame Node Agent"
sc.exe description cg-node-agent "云游戏 Windows GPU-P 节点代理：预热池/差分盘/软硬重置"
sc.exe failure cg-node-agent reset= 60 actions= restart/5000/restart/10000/restart/30000
sc.exe start cg-node-agent
sc.exe query cg-node-agent
```

停止/删除：

```powershell
sc.exe stop cg-node-agent
sc.exe delete cg-node-agent
```

注意：

- 服务默认以 `LocalSystem` 运行，需要对 Hyper-V、`C:\cg` 和 PowerShell 有管理员权限；
- 服务当前目录是 `System32`，配置里的路径必须是绝对路径（程序会自动转绝对路径并打印生效值）；
- 服务方式运行时建议把 `Log.Mode` 改成 `file`，`Log.Path` 指向 `C:\cg\logs`；
- 同一台宿主机只能运行一个 node-agent；`pool.json.lock` 存在时会拒绝启动。

## 7. GPU-P 前置条件

- Windows 10/11 Pro/Enterprise 或 Windows Server 2019/2022，开启 Hyper-V；
- BIOS 开启 VT-x/AMD-V、IOMMU；消费级 NVIDIA 驱动支持 GPU-P（Server + 专业卡可走 DDA，本 agent 不实现 DDA）；
- 宿主机 `Get-VMHostPartitionableGpu` 能看到可分区 GPU；
- guest 镜像内已复制宿主机 NVIDIA 驱动（DriverStore + `nvapi64.dll` 等），可参考 [`host-windows/gpu-p/New-GameVm.ps1`](../host-windows/gpu-p/New-GameVm.ps1)；
- L0 镜像已 sysprep、安装 Integration Services；guest 内启用 Heartbeat；
- guest 内放置 `C:\cg\reset-session.ps1`（由镜像流水线从 [`guest/reset-session.ps1`](../guest/reset-session.ps1) 安装）；
- 镜像制作时用 `guest/install-agent.ps1 -Arguments "<agent 启动参数>"`（参数名是 `-Arguments`，`-Args` 只是别名）；
- 每台 VM 预留低地址 MMIO 1GB / 高地址 MMIO 32GB（创建脚本已设置）；
- **不要**对 GPU-P VM 使用 checkpoint/快照/热迁移；
- 生产环境确认 Windows/游戏批量授权。

L0/L1 准备：

```text
# L0：装好系统/驱动/运行库/cg-agent，关机后复制为 system.vhdx
C:\cg\images\win11-base\system.vhdx
# L1：在 L0 之上安装游戏/平台，导出为 games\<gameId>.vhdx（差分盘）
C:\cg\images\win11-base\games\default.vhdx
```

`AutoCreateGameDisk: true` 时，缺失的 L1 会由 node-agent 用 `New-VHD -Differencing` 自动创建；
它只保证差分链可启动，**不会安装游戏**。生产应由镜像流水线生成 L1 后关闭该选项。

## 8. 控制面心跳

`ControlURL` 非空时，每 `HeartbeatSeconds`（默认 10s）调用：

```http
POST {ControlURL}/api/admin/nodes/{nodeId}/heartbeat
Authorization: Bearer {Token}
Content-Type: application/json

{"activeSessions":2,"capacity":8,"status":"online"}
```

- 控制面按 `Authorization: Bearer {Token}` 的 SHA-256 哈希定位节点（见 [`../docs/integration.md`](../docs/integration.md) §0/§1）；node-agent 现有实现已按该格式发送，无需额外字段；
- **每个节点生成不同 `Token`**（例如 `openssl rand -hex 32`），在管理后台创建/编辑节点时填入同一个值；
  控制面只保存 SHA-256，按令牌定位节点并校验心跳路径 `nodeKey` 必须属于该节点，跨节点心跳返回 403。
  节点未配置独立令牌时才回退全局 `NodeAgent.Token`（仅开发，控制面会打安全警告）。
- `Token` 是节点心跳/领取任务的身份；`APIToken` 是控制面主动调用本节点管理接口的共享令牌，两者不要混用。
- `activeSessions` = 当前 `allocated` 数量；`capacity` = `MaxVMs`；
- 连续创建/重置失败 ≥3 次时 `status=degraded`，恢复后自动变回 `online`；
- 未配置不报；请求失败只记 `logx.Errorf`，不阻塞池操作，下一周期自动重试。
## 9. 部署任务执行（reset / reinstall / update）

控制面 [`pc-farm-api.md`](../docs/pc-farm-api.md) 的部署任务由 node-agent 主动轮询领取并串行执行；
同一节点同一时间只处理一个任务（控制面也限制每节点最多 1 个未完成任务）。

### 9.1 配置与协议

轮询复用控制面心跳的 `ControlURL` 与节点独立令牌 `Token`：

| 配置 | 默认 | 说明 |
|---|---|---|
| `TaskEnabled` | `true` | 部署任务轮询开关。 |
| `TaskPollSeconds` | `5` | 空闲轮询间隔。 |
| `ControlURL` / `Token` | 空 | 两者任一为空时轮询自动关闭并记录日志。 |

```http
GET {ControlURL}/api/node-agent/tasks
X-Node-Token: {Token}

POST {ControlURL}/api/node-agent/tasks/{id}/result
X-Node-Token: {Token}
Content-Type: application/json

{"status":"success","progress":100,"message":"reset 完成：..."}
```

- 控制面按令牌哈希定位节点，query `nodeId` 可带可不带；只有 `NodeID` 为纯数字时才会附带，
  用于未配置独立令牌的全局令牌回退模式。
- 空任务返回 `{"task":null}`，节点继续按 `TaskPollSeconds` 轮询。
- 领取失败（网络错误、5xx、401 等）按 5s → 10s → 20s → 30s 指数退避，成功后恢复空闲间隔。
- 成功回报固定 `progress=100`；失败回报 `status=failed` 并带中文原因（≤255 字符），
  管理员可在后台「失败重试」把任务重置为 pending。
- 控制面 `/result` 只接受终态 success/failed，因此进度随终态一次性回报，不做中途进度上报。

### 9.2 执行语义

| 动作 | 行为 |
|---|---|
| `reset` | 对**所有** ready 实例通过 PowerShell Direct 执行 guest 内 `reset-session.ps1` 软重置；`allocated` 跳过，不打断正在游戏的会话。单台软重置失败立即同步硬重置；硬重置仍失败的实例置 `failed` 交给巡检销毁重建，任务回报 failed 并列出实例名。 |
| `reinstall` | 先把所有 `allocated` 实例标记 `draining`：本次会话结束后销毁，不再回到池中复用。然后销毁全部 ready 实例，并按 `Pools` 当前配置触发补池重建。 |
| `update` | 与 reinstall 相同，但只处理与任务镜像匹配的池：优先 `Pools[].ImageID == task.imageName`（推荐），其次匹配数字 `task.imageId` 的字符串形式；没有匹配的活动池时直接 failed 并说明。 |

- 因此节点 `Pools[].ImageID` 应与控制面镜像 `name` 一致，或直接写成镜像主键字符串；否则 update 会以
  「没有与镜像 ... 匹配的活动预热池」失败。
- 重建由池内补池协程异步完成（受 `PrewarmCount`、`MaxVMs`、`MaxConcurrentCreates` 约束），
  任务在销毁与补池触发后回报成功；新实例就绪情况可用 `GET /api/pool` 观察。
- 批量操作只处理**任务开始时**的快照：执行期间被新分配的实例不会被误删；单台失败不阻断其余实例。
- reinstall/update 只重建虚拟机与会话差分盘，**不替换** `images/<image>/system.vhdx` / `games/*.vhdx`；
  镜像文件本身需由镜像流水线或运维先更新到节点，再下发任务。
- 锁粒度：`pool.json`/状态迁移在进程内互斥锁内完成，对 Hyper-V 的软硬重置与销毁在锁外执行，
  不阻塞分配、释放与补池。
- `draining` 标记写入 `pool.json` 的 `draining` 字段，重启后仍然生效；释放时直接销毁，不再复用。

### 9.3 失败、重试与退出

- 任务失败后控制面状态为 `failed`，后台重试会重置为 `pending`；reset/reinstall/update 都按
  “当前池状态 + 当前配置”重新收敛，可安全重复执行。
- `ctx` 取消（Ctrl+C / 服务停止）后停止轮询；正在执行的任务会中断底层 PowerShell，
  并用独立 10s 超时尽量回报 failed（说明任务未完成、请重试）。
- 结果回报失败会短重试 3 次；仍失败则只记日志，任务在控制面保持 running。
  当前控制面只支持 failed 任务重试，running 任务需要管理员核查处理。

### 9.4 验证

```bash
go test -race ./cloudgame/node-agent/...
```

- 单测使用假控制面 + 假 Hyper-V 后端覆盖：reset 软/硬重置与双重失败、reinstall 的 drain 与重建、
  update 的镜像过滤与无匹配池、空任务轮询、401 退避、退出时回报 failed、长消息截断。
- 真机验收：控制面创建 reset/reinstall/update 任务 → 任务 running → success（progress=100）；
  节点 `GET /api/pool` 的 ready 数量按池配置恢复；失败任务 message 带中文原因且可重试。

## 10. HTTP API

统一响应：`{"code":0,"msg":"ok","data":...}`；错误 HTTP 状态由 `code/100` 推导。
配置 `APIToken` 后，除 `/healthz` 外都需要 `Authorization: Bearer <token>`（或 `X-Node-Token`）。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/healthz` | 进程/池健康；`status=ok/degraded`。 |
| GET | `/api/pool` | 各池 `ready/allocated/creating/resetting/failed`、`capacity`、`prewarmTarget`。 |
| GET | `/api/vms` | 全部 VM 快照与池汇总。 |
| POST | `/api/vms` | 分配；命中返回 200，池空返回 202 + 排队信息。 |
| POST | `/api/vms/release-by-session` | 分配超时/5xx 时控制面按 `sessionId` 兜底释放；幂等（找不到 404，已回池 noop）。 |
| POST | `/api/vms/{name}/launch` | 在已分配的 VM 内启动 cg-agent；同一 `sessionNo` 幂等。 |
| POST | `/api/vms/{name}/release` | 释放；默认软重置回池，`{"reset":false}` 丢弃重建；重复释放幂等（见下）。 |
| POST | `/api/vms/{name}/reset?hard=1` | 管理端重置；`hard=1` 后台硬重置，默认软重置。 |
| DELETE | `/api/vms/{name}?deleteDisk=true` | 销毁 VM，默认删除 L2 差分盘。 |
| POST | `/api/pool/replenish` | 手动补池；`{"count":n}`，`count=0` 补到水位。 |

分配请求：

```json
{"sessionId":"demo-session-1","imageId":"win11-base","gameId":"default"}
```

`imageId` 也兼容旧字段 `image`；省略时用配置默认值。池命中返回：

```json
{"code":0,"msg":"ok","data":{"vm":{...},"vmName":"cg-node-1-0001","sessionId":"demo-session-1","queued":false,"guestHost":"","resetCount":3,"elapsedMs":2,"pool":{...}}}
```

池空时 HTTP 202，`queued=true` 并带 `estimatedReadySeconds`；控制面应轮询 `GET /api/vms` 或重试分配。
`guestHost` 当前留空，由控制面通过 guest agent 注册/心跳获取地址。

### 在 guest 内启动 cg-agent

`POST /api/vms/{name}/launch` 在**已分配**（`state=allocated`）的虚拟机内通过 PowerShell Direct 启动
`AgentExe`，参数为
`--signaling <url> --session <sessionNo> --token <token> --width ... --height ... --fps ... --bitrate ...`。

```json
{
  "sessionNo": "CG202612130001",
  "signalingUrl": "ws://10.0.0.5:8443/ws",
  "token": "<agent token>",
  "width": 1920, "height": 1080, "fps": 60, "bitrateKbps": 15000,
  "gameId": "3",
  "force": false
}
```

成功返回：

```json
{"ok":true,"vmName":"cg-node-1-0001","sessionNo":"CG202612130001","pid":4321,"already":false}
```

- 幂等：guest 内已有命令行含相同 `--session <sessionNo>` 的 cg-agent 时返回 `already=true`（带已有 PID），不会重复拉起；
- `force=true` 时先 `Stop-Process` 结束 guest 内同 `AgentExe` 的已有进程（最多等 5 秒），再启动；
- `width/height` 缺省 1920x1080（必须为正偶数），`fps` 缺省 60，`bitrateKbps` 缺省 15000；
- 虚拟机不存在返回 404，未分配/状态不是 `allocated` 返回 409；
- 未配置 guest 凭据返回 **412** 与中文提示；超时返回 504，PowerShell Direct/启动失败返回 500 并带原因；
- 启动后约 800ms 自检进程存活，进程立即退出（例如缺 DLL）会按失败返回。

### 释放的幂等语义

控制面重试/延迟到达的 release 不应误伤实例，`release` 按当前状态幂等处理：

| 当前状态 | 响应 | action | 说明 |
|---|---|---|---|
| `allocated` | 200 / 202 | `soft_reset` / `hard_reset` / `destroy` | 正常释放，见上文阈值 |
| `ready`（非 draining） | 200 | `noop` | 已回池（可能已被下一个会话复用），不再重置或销毁 |
| `creating` | 202 | `cancel_create` | 解除会话绑定，创建完成后回到 `ready`，避免实例被已放弃的会话占用 |
| `resetting` | 202 | `reset_in_progress` | 重置已在进行，不触发第二次重置 |
| `failed` | 409 | — | 请调用 `DELETE` 销毁重建 |

建议控制面在 release 请求体里带上分配的会话标识，节点会校验归属：

```json
{"reset": true, "sessionId": "CG202612130001"}
```

会话不一致返回 409，避免“旧会话的延迟释放”重置掉已经复用同一实例的新会话。

### 按会话兜底释放（分配超时）

控制面调用 `POST /api/vms` 时可能遇到网络超时或网关 5xx：节点侧已经分配成功，但控制面没拿到
`vmName`，随后也无法调用 `POST /api/vms/{name}/release`。这时控制面用分配时的 `sessionNo` 调：

`POST /api/vms/release-by-session`

```json
{"sessionId": "CG202612130001", "reset": true}
```

- `sessionId` 必填；节点按 `VM.SessionID` 查找实例，释放语义与按名释放完全一致（软/硬重置、
  `reset=false` 销毁、`creating` 解除绑定、`resetting` 不重复重置）。
- 幂等：找不到绑定该会话的实例返回 **404**（已释放或从未分配）；实例已 `ready` 但绑定仍在时返回
  `200 {action:"noop",released:false}`（正常释放会清空绑定，重复调用即 404）；重复调用不会再次重置
  （`reset_in_progress` 为 202）。
- 成功返回 `{sessionId,vmName,vm,action,accepted,released,elapsedMs,pool}`；`accepted=true` 时 HTTP 202。
- 控制面只在分配结果不确定时调用（best effort，3 秒超时）；按名释放路径保持不变，两者重复也安全。

PowerShell 调用示例：

```powershell
$base = "http://127.0.0.1:8091"
$headers = @{ Authorization = "Bearer $env:CG_NODE_TOKEN" }
Invoke-RestMethod "$base/healthz" -Headers $headers
Invoke-RestMethod "$base/api/pool" -Headers $headers

$body = '{"sessionId":"demo-1","imageId":"win11-base","gameId":"default"}'
$alloc = Invoke-RestMethod "$base/api/vms" -Method Post -ContentType application/json -Body $body -Headers $headers
$alloc.data.vmName

# 在 guest 内启动 cg-agent（同一 sessionNo 重复调用返回 already=true）
$launch = @{
  sessionNo    = "CG202612130001"
  signalingUrl = "ws://10.0.0.5:8443/ws"
  token        = "<agent token>"
  width        = 1920; height = 1080; fps = 60; bitrateKbps = 15000
  gameId       = "3"
} | ConvertTo-Json
Invoke-RestMethod "$base/api/vms/$($alloc.data.vmName)/launch" -Method Post -ContentType application/json -Body $launch -Headers $headers

# 释放：默认软重置；请求体传空对象，避免部分客户端不发 POST 体
Invoke-RestMethod "$base/api/vms/$($alloc.data.vmName)/release" -Method Post -ContentType application/json -Body '{}' -Headers $headers
# 分配超时拿不到 vmName 时，按 sessionId 兜底释放
Invoke-RestMethod "$base/api/vms/release-by-session" -Method Post -ContentType application/json -Body '{"sessionId":"demo-1"}' -Headers $headers
# 强制硬重置
Invoke-RestMethod "$base/api/vms/$($alloc.data.vmName)/reset?hard=1" -Method Post -Headers $headers
# 手动补池
Invoke-RestMethod "$base/api/pool/replenish" -Method Post -ContentType application/json -Body '{"count":1}' -Headers $headers
```

## 11. 池化验证步骤（分配 → 释放 → 再分配）

以下步骤在真实 Windows + Hyper-V 节点执行，用于验收“用完不重装、只丢弃会话盘”：

**准备**：设置 `PrewarmCount: 1`、`MaxVMs: 2`、`AutoCreateGameDisk: true`，确认 L0 存在。

1. 启动 node-agent，日志应出现：
   - `已加载池状态...`；
   - `虚拟机创建成功：cg-...`；
   - `/healthz` 返回 `status=ok`，`/api/pool` 的 `ready=1`。
2. 确认差分链：

   ```powershell
   Get-VM | Where-Object Name -like 'cg-*' | Format-Table Name,State
   Get-VHD 'C:\cg\sessions\cg-node-1-0001\disk.vhdx' | Format-List Path,ParentPath,DiskType
   ```

   应看到 `DiskType=Differencing`，父盘是 `games\default.vhdx`。
3. **池命中分配**：记录 `POST /api/vms` 的 `elapsedMs`，目标 < 1000ms；
   日志应为“池命中分配”，不应出现新建 VM/`New-VHD`。
4. **释放（软重置）**：调用 `release`，默认返回 `action=soft_reset`；日志有“软重置完成”耗时，
   `resetCount` +1；VM 保持 Running，差分盘不变。
5. **再分配**：再次 `POST /api/vms`，应复用同一台 VM，仍然 < 1s。
6. **硬重置**：把 `HardResetEvery` 设为 1（或调用 `reset?hard=1`），释放后观察：
   - 返回 202/`action=hard_reset`；
   - 后台依次关机、删 `disk.vhdx`、重建差分盘、开机、心跳 OK；
   - 日志“硬重置完成”耗时，目标 < 40s（取决于宿主机）。
7. **冷启动排队**：设 `PrewarmCount: 0` 重启 agent，`POST /api/vms` 应返回 202 +
   `estimatedReadySeconds`；轮询 `GET /api/vms` 直到状态 `allocated`。
8. **故障自愈**：外部 `Stop-VM` 一台 ready 实例，等待一个 `HealthCheckSeconds`，
   日志应出现“标记为 failed”“已销毁异常虚拟机”，补池后重新出现 ready。

## 12. 重启、持久化与镜像切换

- 正常退出会保存 `pool.json`；重启后加载记录并对照 Hyper-V：
  - `ready` 仍 Running 且心跳 OK → 保留；
  - `allocated` 仍 Running → 保留会话绑定；
  - `creating/resetting` → 视为上次中断，转 `failed` 销毁重建；
  - 找不到或状态异常 → `failed` → 销毁，补池；
  - 同前缀但不在 `pool.json` 的孤儿 VM → 清理。
- 换镜像：在 `Pools` 中加入新 `(imageId, gameId)`，重启 node-agent；
  不在当前 `Pools` 里的旧池自动视为 `draining`：ready 实例被销毁，allocated 实例释放后销毁，不再补池。
- 单实例：`pool.json.lock` 防止两个进程同时写；进程异常退出留下的锁需要确认无实例后手动删除。
- 异常退出留下的 `creating` 记录会占用 `MaxVMs` 名额，启动巡检会销毁并释放。
## 13. 安全与运维

- HTTP 只监听内网；启用 `APIToken`，控制面调用带 `Authorization: Bearer`。
- 每个节点使用独立 `Token` 并在管理端登记（只存哈希）；不要在多台节点复用同一个节点令牌，
  泄露时只需在管理端重置该节点令牌并同步修改本机 `Token`。
- guest 凭据优先级：`GuestCredentialFile` > `GuestUser/GuestPassword`；
  推荐 ACL 限制的 JSON 文件或 `${ENV}` 注入，不要把密码提交到仓库。
- PowerShell Direct 需要宿主机管理员；guest 账号只需本地管理员权限。
- 密码通过 `-EncodedCommand` 传入，不会以明文出现在 PowerShell 命令行，但 base64 可逆；
  **权限边界是凭据文件的 ACL 和宿主机管理员权限**，不是这种编码。
- guest 内 `reset-session.ps1` 只接受固定路径 + `-SessionId`，不接受任意命令；
  脚本只按白名单结束游戏/平台进程，不还原注册表/驱动。
- guest 脚本把杀进程/删文件视为破坏性操作，**必须带 `-Confirm`**（或 `-DryRun`）；
  node-agent 会在 PowerShell Direct 调用里自动追加 `-Confirm`，并按 `SoftResetAllUserTemp` 追加 `-AllUserTemp`。
- 常见问题：

| 现象 | 排查 |
|---|---|
| 启动报 `锁文件 ... 已存在` | 确认没有第二个 node-agent；确认后删除 `pool.json.lock`。 |
| `L0 系统盘不存在` | 检查 `ImagesRoot/ImageID/system.vhdx` 或 `GoldenImage`。 |
| `L1 差分盘不存在` | 生成 game 差分盘，或临时开 `AutoCreateGameDisk`。 |
| `Add-VMGpuPartitionAdapter` 失败 | 检查 `Get-VMHostPartitionableGpu`、驱动、管理员权限；无 GPU-P 时设 `EnableGpuPartition: false`。 |
| 开机 120s 无心跳 | guest 未装 Integration Services/未进系统；日志会转 failed 并销毁重建；连续 3 次节点 `degraded`。 |
| 软重置失败/未配置凭据 | 配 `GuestCredentialFile`；失败会自动转后台硬重置。 |
| 分配 409 池满 | 查看 `/api/pool` 的 allocated/failed/draining；清理异常实例或提高 `MaxVMs`。 |
| 服务启动即退出 | 用前台运行看日志；服务路径必须绝对，`Log.Mode` 建议 file。 |

## 14. 已知限制

- `guestHost` 暂不由 node-agent 填写，控制面需要 guest agent 注册/心跳获取地址；
- 当前不支持 Hyper-V checkpoint/快照/热迁移（GPU-P 本身不支持）；
- 配置不支持热加载：改 `Pools`/镜像需重启；旧池通过 draining 自然退出；
- 未实现 `/metrics`，观测以日志与 `/api/pool` 汇总为准；
- guest 内重置脚本不处理注册表/驱动回滚，异常系统状态应走硬重置或换镜像；
- 未实现会话存档同步、DDA 整卡独占、裸机 PC Farm 形态。

## 15. 测试覆盖

`go test ./cloudgame/node-agent/...` 使用假 PowerShell/Hyper-V 后端覆盖：

- 配置默认值、指针字段、池校验、guest 凭据文件；
- PowerShell 脚本内容（差分盘/GPU-P/单引号转义）、心跳解析、超时与错误包装；
- 预热启动、池命中、冷启动排队、池满、软重置、硬重置阈值/失败回退、`reset=false` 丢弃、
  `DELETE` 删/留差分盘、补池并发上限、异常 ready 销毁重建、孤儿清理、文件锁、状态重启恢复；
- HTTP 路由、202/200 语义、错误码、共享令牌；
- 控制面心跳请求体/路径/Token/失败容错。
- 部署任务：假控制面空任务轮询/401 退避/终态回报/退出回报，reset 跳过 allocated 与软重置失败转硬重置、
  reinstall 的 drain + 销毁重建、update 的镜像过滤与无匹配池、`DrainAllocated` 释放后销毁不复用。
