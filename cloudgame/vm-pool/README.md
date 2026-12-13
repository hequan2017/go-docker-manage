# 主机侧会话重置封装（vm-pool）

`Reset-SessionVm.ps1` 是宿主机上**单台 VM 的一次重置动作**：

- **Soft**：不重启，通过 PowerShell Direct 调客户机内 `C:\cg\reset-session.ps1`；
- **Hard**：强制关机 → 删除 L2 会话差分盘 → 用父盘重建 → 开机 → 等 Integration Services 心跳。

它**不维护预热池**：`pool.json`、VM 状态机、补池/销毁由 node-agent 单写。本目录只有这一个薄封装，
不引入第二份池状态，避免两边打架。

相关：

- [`../docs/node-runtime.md`](../docs/node-runtime.md)：池状态机、差分盘布局、软/硬重置指标（软 <3s、硬 <40s）；
- [`../guest/README.md`](../guest/README.md)：客户机内脚本的参数、日志与安全边界；
- [`../host-windows/gpu-p/New-GameVm.ps1`](../host-windows/gpu-p/New-GameVm.ps1)：建 GPU-P VM（差分盘与父盘的最初来源）。

## 1. 与 node-agent 的关系

```
node-agent（唯一写 pool.json）
  1. 分配/回收时把 VM 状态置 resetting
  2. 调本脚本（Soft 或 Hard）
  3. 成功 → 状态置 ready；失败 → failures+1，按策略转 Hard 或销毁

本脚本                 guest/reset-session.ps1
  ├─ Soft: Invoke-Command -VMName ──────────> 停进程/清临时/复位显示/重启 agent
  └─ Hard: Stop-VM → 删 L2 → New-VHD → Start-VM → 等 Heartbeat
```

要点：

- 一次只处理一台 VM；不要在 node-agent 的补池协程里并发调用同一台 VM。
- 调用方负责状态机；本脚本不读/写 `pool.json`，也不启动/停止 node-agent。
- Soft 需要客户机管理员凭据（PowerShell Direct）；Hard 不需要凭据也能完成，凭据只用于可选的 `cg-agent` 探测。
- 建议的超时预算：Soft 30 秒、Hard 心跳 120 秒；`node-agent` 的 `CommandTimeoutSeconds` 要大于两者之和（默认 300 秒足够）。

调用示例（node-agent 内部等价写法）：

```powershell
$cred = Get-Credential
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -SessionId $sessionId -Profile 1080p60 -Confirm
```

## 2. 软重置流程（目标 <5 秒）

```
前置检查：VM 存在且 Running，凭据存在
  -> Invoke-Command -VMName（后台 Job，带超时）
       -> guest 内 powershell.exe -File C:\cg\reset-session.ps1 -SessionId ... -Profile ... -Confirm
            -> 停白名单进程 -> 停 agent -> 清临时 -> 复位分辨率 -> 起 agent（≤10s）
  -> 解析 guest 退出码，打印 guest 输出与耗时
```

- guest 脚本的实时输出会缩进打印到宿主机控制台（便于 node-agent 日志排错）；
- 退出码非 0 时本脚本 `throw`，并提示 guest 日志路径 `C:\cg\logs\reset-<sessionId>.json`；
- guest 脚本不存在（例如镜像未预置）时返回 127，本脚本给出中文原因。

## 3. 硬重置流程（目标 <40 秒）

| 步骤 | 动作 | 典型耗时 |
|---|---|---|
| 1 | 读取 VM 当前硬盘，`Get-VHD` 取 `ParentPath`、校验 `VhdType=Differencing` | <1s |
| 2 | `Stop-VM -Force`，轮询直到 `Off`（默认最多 60s） | 1–3s |
| 3 | 删除 L2 会话差分盘（`sessions\<vm>\disk.vhdx`） | <1s |
| 4 | `New-VHD -Path <L2> -ParentPath <ParentPath> -Differencing` | 1–2s |
| 5 | 确认/恢复磁盘挂载（必要时 `Add-VMHardDiskDrive`） | <1s |
| 6 | `Start-VM` | <1s |
| 7 | 等 `(Get-VM).Heartbeat = Ok`（默认最多 120s） | 20–35s |
| 8 | 可选：PS Direct 探测 `cg-agent`（默认 20s，只警告） | 0–20s |

注意事项：

- **父盘来自 VM 当前硬盘的 `ParentPath`**，不是猜路径；所以「VM 已经挂错盘」不会被本脚本默默修好，只会报错。
- 差分盘重建后路径不变，Hyper-V 的挂载仍指向同一路径；只有检测到挂载丢失时才重挂。
- 启动后若 VM 又变 `Off`（OOBE/sysprep 关机、蓝屏重启），立即报错并保留现场。
- 心跳超时时 **不关机**，便于登进去看事件日志/`cg-agent`。

## 4. 参数速查

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | Hyper-V 虚拟机名（字母/数字/点/下划线/连字符） |
| `-Mode` | `Soft` | `Soft` 或 `Hard` |
| `-GuestCredential` | 空 | guest 管理员凭据；Soft 必填，Hard 可选（仅探测 agent） |
| `-SessionId` | `manual-<时间戳>` | 透传 guest，用于 guest 日志名 |
| `-Profile` | `1080p60` | 透传 guest 的分辨率档位 |
| `-GuestScriptPath` | `C:\cg\reset-session.ps1` | guest 内路径 |
| `-VhdPath` | 空 | 多块硬盘时必须显式指定要重建的会话盘 |
| `-GuestTimeoutSec` | 30 | Soft 等 guest 返回的秒数 |
| `-HeartbeatTimeoutSec` | 120 | Hard 等心跳的秒数 |
| `-StopTimeoutSec` | 60 | Hard 等 `Off` 的秒数 |
| `-SkipGuestReady` | 关 | Hard 不探测 guest 内 agent |
| `-GuestReadyTimeoutSec` | 20 | Hard 探测 agent 的秒数（仅警告） |
| `-DryRun` | 关 | 只打印流程/磁盘信息，不做任何修改 |
| `-Confirm` | 关 | 破坏性操作必须加；否则直接报错 |
## 5. 执行示例

```powershell
# 先看流程（推荐每次都先 DryRun）
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -DryRun

# 软重置（会话回收默认路径）
$cred = Get-Credential
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -Confirm

# 硬重置（每 20 局 / 软重置失败 / agent 异常）
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -Confirm

# 多盘 VM：明确指定会话盘
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -VhdPath 'C:\cg\sessions\CG-01\disk.vhdx' -Confirm
```

## 6. 手工验证步骤（Windows 宿主机）

### 6.1 准备

1. 宿主机启用 Hyper-V，agent 所在 VM 已装好客户机脚本（`C:\cg\reset-session.ps1`）；
2. 用 `Get-VM`、`Get-VMHardDiskDrive`、`Get-VHD` 确认 VM 与会话盘（`VhdType=Differencing`、`ParentPath` 指向 L1）；
3. 记下 VM 当前磁盘的文件时间/大小，便于对比重建结果。

### 6.2 Soft

```powershell
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -DryRun
powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Soft -GuestCredential $cred -Confirm
```

验收：

- 控制台逐步打印 guest 输出与「guest 软重置（x.xx 秒）」；
- VM 不重启，`explorer` 仍在，白名单游戏/浏览器消失；
- guest 内 `C:\cg\logs\reset-<sessionId>.json` 的 `result=ok`，`agentPid` 非 0；
- 连续执行 3 次都成功（幂等）。

### 6.3 Hard

```powershell
Measure-Command { powershell -ExecutionPolicy Bypass -File .\Reset-SessionVm.ps1 -VMName CG-01 -Mode Hard -Confirm }
Get-VM CG-01 | Select-Object State, Heartbeat
Get-VMHardDiskDrive CG-01 | Select-Object Path, ControllerType, ControllerNumber, ControllerLocation
Get-VHD (Get-VMHardDiskDrive CG-01).Path | Select-Object VhdType, ParentPath, Size
```

验收：

- 会话盘文件 `CreationTime` 变新、`VhdType=Differencing`、`ParentPath` 与硬重置前一致；
- VM `State=Running`、`Heartbeat=Ok`；
- 若提供凭据且未 `-SkipGuestReady`，最后一步显示 `cg-agent 已运行`；
- 总耗时 <40 秒（不含 Windows 首次开机/OOBE）。

### 6.4 失败演练（必须做一次）

| 演练 | 期望 |
|---|---|
| 把 `-VhdPath` 指向 L1/父盘 | 报错「不是差分盘」，**不删除**任何文件 |
| 临时改名父盘后 Hard | 在关机前报「父盘不存在」并中止 |
| 多盘 VM 不指定 `-VhdPath` | 报错并列出所有磁盘，要求明确指定 |
| 软重置时 VM 已关机 | 报错「要求 Running」，提示改用 Hard |
| 去掉 `-Confirm`/`-DryRun` | 报错并说明影响，不执行 |

## 7. 失败恢复

### 7.1 删除 L2 后父盘丢失（重建失败）

脚本在删除后、重建前会再次检查父盘；仍失败时 VM 处于缺盘状态：

```powershell
# 1) 恢复父盘（从备份/镜像仓库拷回，或重新发布 L1）
# 2) 手工重建并挂回
New-VHD -Path 'C:\cg\sessions\CG-01\disk.vhdx' -ParentPath 'C:\cg\images\<imageId>\games\<gameId>.vhdx' -Differencing
Add-VMHardDiskDrive -VMName CG-01 -Path 'C:\cg\sessions\CG-01\disk.vhdx' -ControllerType SCSI -ControllerNumber 0 -ControllerLocation 0
Start-VM -Name CG-01
```

### 7.2 心跳超时

VM 保持运行。按顺序查：

1. `Get-VMIntegrationService -VMName CG-01`（Heartbeat 是否 Enabled）；
2. guest 控制台是否停在 OOBE/sysprep、蓝屏、启动修复；
3. 差分盘父盘是否与 guest 内驱动/镜像版本匹配（换过 L1 要先关机再改父盘）；
4. Hyper-V 事件日志（`Microsoft-Windows-Hyper-V-Worker`）；
5. 放宽 `-HeartbeatTimeoutSec` 重试；仍失败则销毁重建（node-agent 侧）。

### 7.3 删除差分盘失败

通常是 VM 未完全 `Off` 或文件被占用：

```powershell
Get-VM CG-01 | Select-Object State
Get-Process | Where-Object { $_.Name -match 'vmwp|vmms' }
# 确认无其他 VM/备份任务占用该文件后再重试
```

## 8. 安全边界

- **只删差分盘**：`VhdType` 必须是 `Differencing` 且 `ParentPath` 非空、存在；否则拒绝。
- **不猜盘**：VM 挂多块硬盘时必须 `-VhdPath`，避免把游戏层/系统层当会话层删掉。
- **破坏性操作需确认**：Soft/Hard 都必须 `-Confirm`（或 `-DryRun` 预览）；脚本会把 `-Confirm` 透传给 guest。
- **不动池状态**：不读写 `pool.json`，不修改 node-agent 配置、网络、GPU 分区。
- **凭据不落盘**：`-GuestCredential` 为 `PSCredential`，脚本不打印密码、不写文件。
- **失败不静默**：所有路径都用 `throw` 带上下文（VM、盘、父盘、当前状态、恢复命令）。

## 9. 验证状态

开发机为 macOS，没有 Windows Hyper-V；已完成的验证：

- PowerShell 7.7.1 `[Parser]::ParseFile`：0 语法错误；
- 用 mock 的 `Get-VM`/`Get-VMHardDiskDrive`/`Get-VHD`/`Stop-VM`/`New-VHD`/`Start-VM`/`Invoke-Command` 跑通：
  - Soft 成功（guest 输出回显、退出码 0）与 guest 失败（退出码 1、中文原因）；
  - Hard 完整序列（关机到心跳），`New-VHD` 参数与父盘路径正确；
  - 安全拒绝分支：非差分盘、无 ParentPath、父盘缺失、多盘未指定、Soft 时 VM 非 Running、缺少 `-Confirm`。

**仍需在 Windows 宿主机（Hyper-V + PowerShell 5.1）实测**：

1. 对一台测试 VM 依次跑 `-DryRun`、`-Mode Soft`、`-Mode Hard`；
2. 记录软重置 P95 与硬重置耗时，对齐 `docs/node-runtime.md` 指标；
3. 按第 6.4 节做失败演练；
4. 连续 20 次 Hard 后检查 `sessions\<vm>\disk.vhdx` 链是否仍指向正确父盘；
5. 与 node-agent 联调：状态 `resetting`、失败转 Hard、3 次失败销毁告警。

## 10. 故障排查

| 现象 | 原因 / 处理 |
|---|---|
| `找不到 Hyper-V PowerShell 模块` | 未启用 Hyper-V 管理工具，或在非管理员会话执行 |
| `无法通过 PowerShell Direct 连接 guest` | 凭据不是 guest 管理员、集成服务未运行、VM 未启动 |
| `guest 脚本不存在`（退出码 127） | 镜像未预置 `C:\cg\reset-session.ps1`；在黄金镜像里补上 |
| `等待虚拟机进入 Off 超时` | 关机卡住/保存状态；`Stop-VM -TurnOff` 后重试 |
| `删除会话差分盘失败` | 文件被占用/只读；确认 VM 完全关闭后重试 |
| `目标磁盘不是差分盘` | `-VhdPath` 指错（指到了 L0/L1）；用 `Get-VHD` 确认 |
| `父盘不存在` | L1 被移动/删除；先恢复镜像再重试 |
| `Heartbeat 超时` | 集成服务、OOBE、差分链、驱动；VM 保持运行便于排查 |
| `guest 软重置失败：退出码 1` | 看 guest 日志 `C:\cg\logs\reset-<id>.json` 的 `failures` |

## 11. 相关文档

- [`../guest/README.md`](../guest/README.md)：guest 脚本参数、日志 schema、重置白名单、自动登录风险
- [`../docs/node-runtime.md`](../docs/node-runtime.md)：池状态机、预热池、故障处理
- [`../docs/pc-farm.md`](../docs/pc-farm.md)：镜像分三层与「重装 = 换差分盘」
- [`../host-windows/README.md`](../host-windows/README.md)：宿主机预检/调优/验收
