# node-agent 全功能复检报告

> 复检对象：`cloudgame/node-agent/**`（Windows GPU-P 节点代理）  
> 复检方式：逐功能代码走查 + 既有单测 + 新增回归测试 + 假 PowerShell / 假控制面进程级冒烟  
> 复检日期：2026-12-13  
> 约束：只修改 `cloudgame/node-agent/**`；新增本报告；HTTP 契约只新增字段/枚举值，未删除或改名字段。

## 1. 结论摘要

**整体可用。** 池状态机、预热补池、分配（命中/排队/幂等）、释放、reset/delete/replenish、launch、
`/api/pool` `/api/vms`、控制面心跳、APIToken、配置校验、`pool.json` 原子写、并发与重启恢复均已逐项验证通过。

复检中发现并修复 **9 个问题**，其中 3 个会造成真实业务损失，必须修复后才能上线：

| 级别 | 问题 | 影响 | 修复 |
| --- | --- | --- | --- |
| P1 | 巡检用 `CreatedAt` 判定“重置超时” | 复用实例的 `CreatedAt` 可能是几小时前，正常硬重置（<40s）会被巡检当成超时销毁，重置现场被中途删除、失败计数虚增 | 新增 `VM.ResetAt`，巡检按 `ResetAt` 判定 |
| P1 | 重复释放/延迟释放没有幂等与归属保护 | 同一条 release 重试会对同一实例重复软重置；实例被下一个会话复用后，延迟到达的旧 release 会把**别人正在玩的会话**重置掉 | ready 状态返回 `noop`；resetting 返回 `reset_in_progress`；release 支持可选 `sessionId` 做归属校验 |
| P1 | 冷启动排队期间释放返回 409 且不解除绑定 | 控制面放弃会话后实例创建完成会变成 allocated 并被已释放的会话永久占用，逐步吃光 `MaxVMs` | creating 状态释放改为解除会话绑定，创建完成后回到 ready（`cancel_create`） |
| P2 | `Close` 不中断后台创建/重置 | 服务停止时可能被 300s 命令超时拖住，被 SCM 强杀后遗留 `pool.json.lock`，下次启动必须人工删锁 | 新增池级 context，`Close` 先取消再等待协程 |
| P2 | `launchGates` 只增不减 | 每台分配过的 VM 永久留一个锁对象，节点长跑内存缓慢增长 | gate 改引用计数，最后一个使用者退出即从 map 删除 |
| P2 | `launch` 在等待 gate 期间 VM 可能已被释放 | 仍向已回收/重置的实例拉起 cg-agent，留下孤儿进程 | 持锁后重新读取 VM 状态再校验 |
| P3 | 创建脚本失败回滚会删除同名 VM 及其会话盘 | `pool.json` 丢失等名称冲突场景下，回滚可能误删非本次创建的实例 | 增加 VM 已存在保护 + `createdVm/createdDisk` 标记，只回滚自己创建的资源 |
| P3 | 并发创建名额归还过晚 | 虚拟机已 ready 但协程尚未归还 `activeCreates`，此时 `Replenish`/补池会误判没有并发额度而少建（既有 `TestReplenishRespectsLimits` 在高频重复执行下偶发失败） | 改为虚拟机离开 `creating` 时立即归还名额 |
| P3 | 配置/令牌/日志细节 | `ListenOn` 写错到运行期才报错；共享令牌比较按长度提前返回；`gameId` 可注入日志换行 | 启动期校验 `ListenOn`；比较改 SHA-256 摘要常量时间；`gameId` 增加长度/控制字符校验 |

验证结果：`go build`、`GOOS=windows` 交叉编译、`go vet`、`go test -race`（含 `-count=3` 重复执行）全部通过；
进程级冒烟 42/42 断言通过（分配 → launch → 软释放 → 重复释放 → 硬重置 → 补池 → 删除 → 心跳 → 优雅退出）。

## 2. 逐项功能复检

| # | 功能 | 结论 | 主要验证方式 |
| --- | --- | --- | --- |
| 1 | 池状态机（creating/ready/allocated/resetting/failed） | 通过（修复重置超时基准） | `TestResetTimeoutUsesResetAt`、重启恢复测试、进程冒烟 |
| 2 | 预热补池与对账 | 通过（修复创建名额归还） | `TestStartPrewarmsAndPersists`、`TestReplenishRespectsLimits`、冒烟 |
| 3 | 分配：命中 / 排队 / 幂等 | 通过 | `TestAllocateFastPath`、`TestAllocateColdQueued`、`TestAllocateIdempotentBySession`、`TestConcurrentAllocateCapacity` |
| 4 | 释放：软重置 / 硬重置 / 丢弃 | 修复后通过 | `TestSoftResetRelease`、`TestReleaseHardResetThreshold`、`TestSoftResetFailureFallsBackToHard`、`TestReleaseWithoutResetDestroys` |
| 5 | 重复释放 / 延迟释放归属 | 修复后通过 | `TestReleaseDuplicateIsNoop`、`TestDelayedReleaseSessionMismatch`、`TestReleaseIdempotentAndSessionCheck` |
| 6 | reset / delete / replenish | 通过 | `TestResetEndpoint`、`TestDeleteEndpoint`、`TestReplenishEndpoint`、冒烟 |
| 7 | launch：幂等 / force / 错误码 / 凭据 | 修复后通过 | `TestLaunchErrorPaths`、`TestLaunchTimeoutReturns504`、`TestLaunchSerializedAndGateCleaned`、`hyperv` 脚本测试 |
| 8 | `/api/pool` 与 `/api/vms` 契约 | 通过 | `TestHealthPoolAndList`、进程冒烟字段断言 |
| 9 | 控制面心跳 | 通过 | `internal/control/heartbeat_test.go`、进程冒烟 |
| 10 | APIToken 鉴权 | 通过 | `TestTokenAuth`、进程冒烟 401/200 |
| 11 | 配置默认值与校验 | 通过 | `internal/config` 全部测试（新增 4 条） |
| 12 | pool.json 原子写与持久化 | 通过 | `TestStartPrewarmsAndPersists`、进程冒烟 |
| 13 | 并发 / 重启恢复 / 优雅退出 | 修复后通过 | `TestConcurrentAllocateCapacity`、`TestPersistedStateReload`、`TestCloseCancelsInflightCreate`、冒烟 |
| 14 | PowerShell 脚本安全 | 通过 | `TestPSQuote`、`TestCreateScriptGPU`、`TestCreateScriptProtectsExistingVM`、`TestHardResetRejectsNonDifferencingDisk` |

以下逐项说明结论与证据。

### 2.1 池状态机

- 状态迁移：`creating → ready → allocated → resetting(soft/hard) → ready`，任意状态 → `failed → 销毁重建`。
- 并发保护：所有状态读写都在 `p.mu` 内；`Release` 并发第二次会看到 `resetting` 并幂等返回，不会双重置；
  `Delete` 与后台 `cleanupVM` 通过 `cleaning` 集合互斥。
- 启动加载：`pool.json` 中 `creating/resetting` 视为上次中断，转 `failed` 由巡检销毁；未知状态/非法名称/越界 `diffPath` 直接拒绝启动。
- **修复**：巡检重置超时基准改为 `ResetAt`（`internal/pool/lifecycle.go:333,361`、`internal/pool/pool.go:150`）。
- 验证：`TestReleaseDuplicateIsNoop`、`TestResetTimeoutUsesResetAt`、既有 `TestPersistedStateReload`、`TestCorruptStateFailsStart`。
- 结论：**通过**。

### 2.2 预热补池

- `fillLoop` 每 `ReconcileSeconds` 对账，只补 `ready+creating < PrewarmCount` 的缺口；`fillRunning` 保证同一时间一轮；
  实际创建受 `MaxConcurrentCreates` 与 `MaxVMs` 双重限制；失败按 5s 起步、最长 60s 退避。
- 分配命中或释放后会 `triggerFill`，池空时先落 `creating` 记录再异步创建。
- **行为说明**：一次会话期间会额外补一台预热实例，会话释放后 `ready` 可能高于 `PrewarmCount`（高水位保留，不主动回收）。
  这是有意的低延迟取舍；如需严格水位需要新增“空闲回收”，本次未改（见 §6-3）。
- **修复**：`prewarmTarget` 统计排除 draining 池（`internal/pool/pool.go:428-432`），避免旧池拉高水位。
- **修复**：并发创建名额在虚拟机离开 `creating` 的同一临界区内归还，避免刚创建完成时 `Replenish` 误判额度不足（`internal/pool/lifecycle.go:192-215`）。
- 验证：`TestStartPrewarmsAndPersists`、`TestReplenishRespectsLimits`（连续 3 轮 `-race` 稳定通过）、进程冒烟“预热补池 ready=1”。
- 结论：**通过**。

### 2.3 分配（命中 / 排队 / 幂等）

- 命中路径只做选池（同 image/game 中 `ReadyAt` 最久优先）+ 状态落盘，不执行 PowerShell；
  冒烟实测 `elapsedMs` < 1s（远低于 1s 目标）。
- 同一 `sessionId` 重试：已 `allocated` 返回原实例 `reused=true`；`creating` 返回排队 `queued=true`；不会分配第二台。
- 池空且未满：预占 `creating` 记录，返回 202 + `estimatedReadySeconds`（按排队位置 × 冷启动估算）。
- 池满：409 `40902`；未配置/draining 池：409 `40903`；参数非法：400。
- **修复**：池关闭中拒绝分配（`internal/pool/allocate.go:86`）。
- 验证：`TestAllocateFastPath`、`TestAllocateColdQueued`、`TestAllocateIdempotentBySession`、`TestPoolFull`、
  `TestConcurrentAllocateCapacity`、`TestAllocateAndReplenishRejectedAfterClose`、进程冒烟命中分配。
- 结论：**通过**。

### 2.4 释放（软重置 / 硬重置 / 丢弃）

- `reset=true`：优先软重置；未配置 guest 凭据、达到 `HardResetEvery`、单局超过 `HardResetSessionSeconds`、软重置失败时转后台硬重置；
  硬重置返回 202 + `action=hard_reset`。
- `reset=false` 或 draining 池：`action=destroy`，丢弃 L2 后销毁重建。
- **修复（幂等/归属）**：`internal/pool/allocate.go:223-268`
  - `ready` 且非 draining → `action=noop`（重复释放不再重置，可能已被下一个会话复用）；
  - `creating` → 解除会话绑定，`action=cancel_create`，创建完成后回到 ready；
  - `resetting` → `action=reset_in_progress`，不触发第二次重置；
  - 可选 `sessionId` 与实际绑定不一致 → 409 `ErrSessionMismatch`。
- 验证：`TestReleaseDuplicateIsNoop`、`TestDelayedReleaseSessionMismatch`、`TestReleaseDuringCreateKeepsVMPooled`、
  `TestReleaseHardResetThreshold`、`TestSoftResetFailureFallsBackToHard`、`TestReleaseWithoutResetDestroys`、
  `TestDrainingPoolRejectsAndDestroys`、API 测试 `TestReleaseIdempotentAndSessionCheck`、进程冒烟。
- 结论：**修复后通过**。

### 2.5 reset / delete / replenish

- `POST /api/vms/{name}/reset?hard=1`：同步软重置或后台硬重置；`hard` 解析失败 400；不存在 404；creating/resetting/failed 409。
- `DELETE /api/vms/{name}?deleteDisk=true`：默认删 L2；`cleaning` 防重入；失败保留 failed 记录由巡检重试。
- `POST /api/pool/replenish`：`count=0` 补到水位；`count>0` 受容量/并发上限约束并返回 `capacityLimited`。
- 三者均验证过不存在/非法状态/忙碌分支。
- 验证：`TestResetEndpoint`、`TestDeleteEndpoint`、`TestDeleteWithAndWithoutDisk`、`TestReplenishEndpoint`、进程冒烟硬重置 202。
- 结论：**通过**。

### 2.6 launch（幂等 / force / 错误码 / 凭据）

- 仅允许 `allocated` 实例；VM 不存在 404、未分配 409、未配置 guest 凭据 412、超时 504、PowerShell 失败 500；
  参数校验覆盖 `sessionNo/signalingUrl/token/width/height/fps/bitrateKbps`（含 ws/wss、偶数分辨率、范围）。
- 幂等与 `force` 由 guest 内脚本按 `Win32_Process.CommandLine` 中的 `--session <sessionNo>` 判定；`force=true` 先杀同 exe 进程并最多等 5s。
- 同一台 VM 的 launch 通过 gate 串行；**修复** gate 清理与持锁后状态复核（`internal/api/server.go:299-322,428-455`）。
- httptest 实测：并发 6 个 launch 最大并发 1；结束后 gate 数量为 0；超时 504 且不重试。
- 遗留：可选地校验 `vm.SessionID` 与 `sessionNo` 一致（控制面当前两者相同），不一致目前只记 error 日志，不拒绝（见 §6-5）。
- 验证：`TestLaunchErrorPaths`、`TestLaunchTimeoutReturns504`、`TestLaunchSerializedAndGateCleaned`、
  `TestLaunchAfterReleaseConflict`、`internal/hyperv/client_test.go`、进程冒烟 launch。
- 结论：**修复后通过**。

### 2.7 /api/pool 与 /api/vms

- `/api/pool`：`Stats` 平铺 + `nodeName/uptimeSeconds`；含 ready/allocated/creating/resetting/failed/capacity/prewarmTarget/drainingPools/degraded/pools。
- `/api/vms`：`items/total/pool`，`VM` 字段未改，仅新增 `resetAt`（omitempty）。
- HTTP 202/200 语义、`{code,msg,data}` 信封、错误码映射保持兼容。
- 验证：`TestHealthPoolAndList`、进程冒烟字段断言。
- 结论：**通过**。

### 2.8 控制面心跳

- 启动立即上报一次，此后每 `HeartbeatSeconds`；路径 `/api/admin/nodes/{nodeId}/heartbeat`，`Authorization: Bearer <Token>`，
  body `{activeSessions,capacity,status}`；`activeSessions` 取 allocated 数，`status` 由 degraded 推导。
- 失败只记日志，不阻塞池；恢复后打一条“已恢复”。
- 冒烟：假控制面收到心跳（本次 2 次），路径/令牌/字段均正确。
- 验证：`internal/control/heartbeat_test.go`、进程冒烟。
- 结论：**通过**（无退避，故障期每 10s 一条 error 日志，见 §6-6）。

### 2.9 APIToken

- `APIToken` 非空时 `/api/*` 校验 `Authorization: Bearer` 或 `X-Node-Token`；`/healthz` 不鉴权；
- 配置校验 fail-closed：监听非回环且未设 `APIToken` 时拒绝启动。
- **修复**：常量时间比较前先做 SHA-256 摘要（`internal/api/server.go:662-668`），不再按长度提前返回。
- 验证：`TestTokenAuth`、冒烟 401/200 断言。
- 结论：**通过**。

### 2.10 配置校验

- 覆盖默认值、指针字段（显式 0 预热）、路径转绝对、image/game/prefix 字符合法性、池总和 ≤ MaxVMs、各项范围、
  `ControlURL` scheme、guest 凭据成对/文件读取、`AgentExe` 必须是 guest 绝对 `.exe`。
- **修复**：新增 `ListenOn` 的 host:port 与端口范围校验（`internal/config/config.go:134,457-473`），避免运行期才报 “missing port”。
- 验证：`TestNormalizeDefaults`、`TestNormalizeValidation`（新增 4 条）、`TestLoadExampleYAML`。
- 结论：**通过**。

### 2.11 pool.json 原子写

- 临时文件 + rename；写入失败会回滚内存状态（分配路径）或记日志（周期落盘）。
- **修复**：`writeFileAtomic` 增加 `fsync`，`pool.json` 与每台 VM 的 `state.json` 共用（`internal/pool/state.go:159-190,227`），
  断电/强杀不会留下半截 JSON。
- 冒烟：运行中与退出后 `pool.json` 均为合法 JSON，无 `.tmp` 残留。
- 验证：`TestStartPrewarmsAndPersists`、进程冒烟。
- 结论：**通过**。

### 2.12 并发与重启恢复

- 并发：`Allocate` 容量竞争由二次加锁 + `reserveVMLocked` 兜底；`Release/Reset/Delete` 状态互斥；`-race` 全绿。
- 重启：`pool.json` 中 ready（Running+心跳 OK）保留、allocated 保留绑定、creating/resetting 转 failed、孤儿 VM 清理。
- **修复**：`Close` 取消池级 context，后台创建/重置/销毁最多在秒级返回；正常退出删除锁文件。
- 验证：`TestConcurrentAllocateCapacity`、`TestPersistedStateReload`、`TestCloseCancelsInflightCreate`、`TestLockPreventsSecondInstance`、
  进程冒烟 SIGTERM 后锁文件删除且 `pool.json` 完整。
- 结论：**修复后通过**。

### 2.13 PowerShell 脚本安全

- 全部外部值经 `psQuote`（单引号翻倍）；脚本走 `-EncodedCommand`；guest 参数用数组 splat，无命令拼接；
  `vmName` 只来自池生成，`imageId/gameId` 过 `validID`，会话 ID 不参与路径。
- **修复**：创建脚本先检查同名 VM，失败回滚只清理 `$createdVm/$createdDisk`（`internal/hyperv/scripts.go:69-110`），
  避免 pool.json 丢失等场景误删其它实例的会话盘。
- 硬重置删盘前仍校验 `VhdType=Differencing` + `ParentPath` 存在，拒绝删基础镜像。
- 验证：`TestCreateScriptGPU`、`TestCreateScriptProtectsExistingVM`、`TestHardResetRejectsNonDifferencingDisk`、`TestPSQuote`。
- 结论：**通过**。

## 3. 修复清单（文件:行）

| # | 文件:行 | 内容 |
| --- | --- | --- |
| 1 | `internal/pool/pool.go:150-152,588` | `VM.ResetAt`、池级 context/`opContext` |
| 2 | `internal/pool/allocate.go:223-268` | 释放幂等与归属校验（noop/cancel_create/reset_in_progress/ErrSessionMismatch） |
| 3 | `internal/pool/allocate.go:285,295,346` | 进入 resetting 时写 `ResetAt` |
| 4 | `internal/pool/lifecycle.go:333,361,592-600` | 巡检按 `ResetAt` 判定重置超时 |
| 5 | `internal/pool/lifecycle.go:61,228,474,536` | 后台操作改用池级 context |
| 6 | `internal/pool/pool.go:393` | `Close` 取消池级 context |
| 7 | `internal/pool/allocate.go:86,507` | 关闭中拒绝分配/补池 |
| 8 | `internal/pool/state.go:159-190,227` | 原子写 + fsync（pool.json/state.json） |
| 9 | `internal/pool/pool.go:428-432` | `prewarmTarget` 排除 draining 池 |
| 10 | `internal/api/server.go:299-322,428-455` | launch gate 引用计数清理 + 持锁后状态复核 |
| 11 | `internal/api/server.go:455-485,644` | release 可选 `sessionId` 与 409 映射 |
| 12 | `internal/api/server.go:662-668` | APIToken SHA-256 常量时间比较 |
| 13 | `internal/api/server.go:387` | launch `gameId` 长度/控制字符校验 |
| 14 | `internal/config/config.go:134,457-473` | `ListenOn` 启动期校验 |
| 15 | `internal/hyperv/scripts.go:69-110` | 创建脚本同名保护 + 精确回滚 |
| 16 | `internal/pool/lifecycle.go:192-215,254,270,281,301` | 并发创建名额在离开 `creating` 时立即归还 |

契约影响（均为新增，不破坏现有调用方）：

- `POST /api/vms/{name}/release` 请求体新增可选 `sessionId`；不传时行为与旧版一致（仅新增幂等语义）。
- `release` 响应 `action` 新增枚举值 `noop` / `cancel_create` / `reset_in_progress`；`soft_reset` / `hard_reset` / `destroy` 未变。
- `/api/vms` 的 VM JSON 新增 `resetAt`（omitempty）。
- 其余路径、字段名、错误码未改。

## 4. 新增/加强的测试

| 文件 | 覆盖 |
| --- | --- |
| `internal/pool/release_test.go` | 重置超时基准、重复释放幂等、延迟释放归属、创建中释放、Close 取消后台创建、关闭后拒绝分配 |
| `internal/api/launch_test.go` | launch 404/409/412、超时 504、并发串行、gate 清理、释放后 launch 冲突、重复释放与 sessionId 校验 |
| `internal/pool/pool_test.go` | 假后端新增 `createWait`，支持阻塞创建以测试并发/关闭路径 |
| `internal/api/server_test.go` | 测试 Server 支持注入 `Option` 并暴露内部 Server 以便断言 gate |
| `internal/config/config_test.go` | `ListenOn` 格式/端口/非回环无令牌校验 |
| `internal/hyperv/client_test.go` | 创建脚本同名保护与精确回滚 |

## 5. 验证命令与结果

```bash
cd /Users/he/devops/go-docker-manage
go build ./cloudgame/node-agent/...                                   # 通过
GOOS=windows GOARCH=amd64 go build -o /tmp/cg-node-agent.exe \
  ./cloudgame/node-agent                                             # 通过
go vet ./cloudgame/node-agent/...                                    # 通过
go test -race -count=1 ./cloudgame/node-agent/...                    # 全部 ok
```

`go test -race` 结果：

```text
ok  cloudgame/node-agent/internal/api
ok  cloudgame/node-agent/internal/config
ok  cloudgame/node-agent/internal/control
ok  cloudgame/node-agent/internal/hyperv
ok  cloudgame/node-agent/internal/pool
```

进程级冒烟（假 PowerShell + 假控制面）：**42/42 PASS**，覆盖
`healthz` / `/api/pool` / `/api/vms` / APIToken / 预热 / 命中分配 / launch / 软释放 / 重复释放 noop /
ready 实例 launch 409 / 硬重置 202 / 会话不一致 409 / 补池 / DELETE / 404/400/409 错误码 / 心跳 /
`pool.json` 原子写 / SIGTERM 优雅退出与锁文件清理。

> 端口说明：本次冒烟使用 `127.0.0.1:18194`（假控制面）与 `127.0.0.1:18195`（node-agent）。
> 原计划的 18093 在复检期间被另一测试进程（`control`，PID 81519）占用，未使用 8090/8443。

## 6. 仍存问题与风险（未在本次修改）

| # | 级别 | 问题 | 建议 |
| --- | --- | --- | --- |
| 1 | P1 | `allocated` 实例没有租约回收：控制面请求超时/失败后，VM 会一直停在 allocated（go-review P1-5） | 控制面按 `sessionId` 反查释放，或节点侧增加“allocated 超时 + 控制面无此会话”的租约回收；需要跨组件约定 |
| 2 | P1 | release 不带 `sessionId` 时仍无法区分“延迟释放”和“正常释放” | 控制面 `releaseVMAsync` 带上 `sessionId`；节点已支持并会返回 409 |
| 3 | P2 | `ready` 采用高水位保留，不回收超出 `PrewarmCount` 的空闲实例 | 如需压缩内存占用，可增加“空闲 N 分钟且 ready > 水位则 DELETE”的策略 |
| 4 | P2 | 创建失败的 `failed` 实例要等 `HealthCheckSeconds`（默认 15s）巡检才销毁，期间占用 `MaxVMs` | 可在 `failCreate` 后立即触发一次清理（注意与既有退避/测试语义保持一致） |
| 5 | P2 | launch 的 `sessionNo` 与 VM 绑定 `sessionId` 不一致时只记日志 | 控制面两者已一致；建议后续改为 409（需同步 README 手动示例） |
| 6 | P3 | 心跳失败无退避，控制面长时间故障时每 `HeartbeatSeconds` 一条 error 日志 | 增加指数退避或只在状态翻转时打日志 |
| 7 | P3 | guest 内 cg-agent 的 token 通过命令行传入，guest 内任意进程可读（go-review P1-6） | 改为 guest 内文件/环境变量或一次性握手；属跨组件改造 |
| 8 | P3 | 错误 method 打到已知路径时，Go 1.22 mux 返回纯文本 405，不是 JSON 信封 | 如需完全统一，可在 mux 外做 405 捕获并输出 `{code,msg,data}` |
| 9 | P3 | `persistLocked` 失败只记日志，内存状态与磁盘可能不一致 | 关键状态（分配/释放）已尽量同步报错；可增加落盘失败告警或重试 |
| 10 | P3 | 进程被强杀（非 SIGTERM）时 `pool.json.lock` 仍会残留 | 保持 fail-fast；本次已让正常 Close 快速返回降低概率；可后续用 pid 存活检测 |

## 附录 A：进程级冒烟方法

1. 准备 `VMRoot/images/<image>/system.vhdx` 与 `games/<game>.vhdx` 占位文件（假 PowerShell 不读内容）。
2. 用 shell 脚本伪装 `powershell.exe`：解析 `-EncodedCommand`（base64 → UTF-16LE），按脚本特征返回
   `created <vm>` / `already-running` / `OK` / `stopped` / `off` / `removed` / `soft-reset-ok` / `started|<pid>`，
   并用一个临时目录记录“已创建 VM”，供 `List` / `Heartbeat` / `State` 复用。
3. 假控制面用 Python `http.server` 监听，只记录 `POST /api/admin/nodes/{nodeId}/heartbeat` 的 path/auth/body 并返回 200。
4. `config.yaml` 关键项：`ListenOn: 127.0.0.1:18195`、`PowerShellPath: <fake>`、`PrewarmCount: 1`、`MaxVMs: 5`、
   `ReconcileSeconds: 1`、`HealthCheckSeconds: 5`、`BootTimeoutSeconds: 40`、`APIToken`/`Token` 分离。
5. 依次 curl：`/healthz` → `/api/pool` → `POST /api/vms` → `launch` → `release`（两次）→ `reset?hard=1` → `replenish` → `DELETE`；
   最后 `kill -TERM` 检查锁文件与 `pool.json`。

本机复检时脚本位于 `/tmp/na-smoke/`（临时目录，不入库）；按上面 5 步可复现。