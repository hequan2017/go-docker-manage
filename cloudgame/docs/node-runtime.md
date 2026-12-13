# 节点运行时：预热池 + 差分盘（Windows 底层）

目标：玩家点“开始”到看见画面 <5 秒，且**不重装系统**、不复制系统盘。

## 1. 指标

| 指标 | 目标 |
|---|---|
| 池命中分配 | P95 < 1s |
| 池命中首帧 | < 5s |
| 深回收（关机→删盘→重建→开机） | < 40s，后台异步 |
| 软重置（不重启） | < 3s |
| 单机并发 | 8 路（GPU-P，按卡调整） |

## 2. 磁盘布局

```
C:\cg\
  images\<imageId>\
    system.vhdx            # L0：Windows + 驱动 + 运行库 + cg-agent，只读
    games\<gameId>.vhdx    # L1：差分盘，父盘 L0，装游戏/平台，只读
    meta.json              # 版本、驱动、hash、创建时间
  sessions\<vmName>\
    disk.vhdx              # L2：差分盘，父盘 L1，可写，会话结束丢弃
    state.json             # 分配信息：sessionId/gameId/创建时间/重置次数
  pool.json                # 池状态（node-agent 单写）
  logs\
```

差分链：`disk.vhdx → games\<game>.vhdx → system.vhdx`。
改父盘/换镜像必须关机；GPU-P VM **不能**用 Hyper-V checkpoint。

镜像目录（L0 + `meta.json` + L1）由 `host-windows/gpu-p/Export-GoldenImage.ps1` 生成，
母盘完整流程与 `meta.json` 字段见 [pc-farm.md](pc-farm.md) 第 3.4 节。

## 3. VM 规格（每路）

```powershell
New-VM -Name $vm -Generation 2 -MemoryStartupBytes 16GB -VHDPath $diff -SwitchName $switch
Set-VMProcessor $vm -Count 8 -ExposeVirtualizationExtensions $false
Set-VMMemory $vm -DynamicMemoryEnabled $false
Set-VM $vm -AutomaticStopAction TurnOff -CheckpointType Disabled
Add-VMGpuPartitionAdapter -VMName $vm
Set-VMGpuPartitionAdapter -VMName $vm -MinPartitionVRAM 2GB -MaxPartitionVRAM 8GB
Set-VM -VMName $vm -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace 1GB -HighMemoryMappedIoSpace 32GB
```

## 4. 池状态机

```
creating → ready → allocated → resetting(soft) → ready
                      ↘ resetting(hard) → creating → ready
任意状态 → failed → 销毁重建
```

`pool.json` 每条：`{vmName,imageId,gameId,state,diffPath,createdAt,allocatedAt,sessionId,resets,failures,lastError}`。
node-agent 是唯一写者，操作加进程内锁 + 文件锁。

## 5. 分配（fast path）

1. 控制面请求 `POST /api/vms {sessionId,imageId,gameId}`。
2. 从 `ready` 里挑同 image/game 的 VM（最久空闲优先），加锁置 `allocated`。
3. 返回 `{vmName, guestHost, resetCount}`；控制面把 agent 启动参数下发给 VM 内 agent
   （当前手工/后续 guest 服务轮询）。
4. 分配耗时只含选池 + 状态落盘，目标 < 1s。

## 6. 回收

### 6.1 软重置（默认，不重启，<3s）

通过 PowerShell Direct 在 guest 内执行 `C:\cg\reset-session.ps1`：

```powershell
Invoke-Command -VMName $vm -Credential $cred -ScriptBlock {
  & 'C:\cg\reset-session.ps1' -SessionId $using:sessionId -Confirm
}
```

guest 脚本做：
1. 停游戏/平台/浏览器进程（按进程名白名单），等待 2s，强杀残留；脚本需要 `-Confirm`（自动化调用方必须显式传入）。
2. 停 `cg-agent`，清理其日志/临时文件。
3. 清 `%TEMP%`、`%LOCALAPPDATA%\Temp`、回收站、下载目录（可配）。
4. 重置分辨率/刷新率到默认，关闭 HDR。
5. 重启 explorer（可选），重启 `cg-agent`。
6. 写 `reset-ok` 标记与耗时。

软重置不还原注册表/驱动，适合连续复用；同一 VM 每 10–20 局做一次硬重置。

### 6.2 硬重置（后台，<40s）

1. `Stop-VM -Force`，等待 Off。
2. 删 `sessions\<vm>\disk.vhdx`。
3. `New-VHD -Differencing -ParentPath <game>.vhdx -Path disk.vhdx`，挂回 VM。
4. `Start-VM`，等 Integration Services Heartbeat = OK（超时 120s）。
5. 等 guest 内 agent 就绪（复用现有心跳或 PS Direct 探测 `cg-agent` 进程）。

触发条件：每 20 局、单局 > 2 小时、软重置失败、agent 异常、镜像版本变化。

### 6.3 租约回收（控制面分配超时）

`POST /api/vms` 里的 `sessionId` 同时是本次分配的租约标识：VM 一旦进入 `allocated` 就绑定该
`sessionId`，直到释放。控制面可能因网络超时、连接中断或网关 5xx 拿不到 `vmName`，但节点侧
其实已经分配成功；没有兜底时实例会一直停在 `allocated`，占用 `MaxVMs` 名额并让池逐步“泄漏”。

回收接口：`POST /api/vms/release-by-session`，body `{"sessionId":"...","reset":true}`。

- 节点按 `VM.SessionID` 查找实例，复用 `release` 的状态机、软/硬重置阈值与 `reset=false` 销毁语义；
- 找不到绑定该会话的 VM 返回 404（已释放或从未分配）；已 `ready` 但绑定仍在时返回 `noop`；
  `creating` 返回 202 `cancel_create`（创建完成后回池）；`resetting` 返回 202 `reset_in_progress`；
- 幂等，可安全重复调用；与 `POST /api/vms/{name}/release` 并发也不会二次重置。

控制面在分配网络错误/超时/5xx、202 轮询超时、launch 失败且没有 `vmName` 时，用 `sessionNo`
调用该接口（best effort，3 秒超时，失败只记日志）；原有的按 `vmName` 释放保持不变。

租约**不设节点侧过期时间**：控制面是会话生命周期的权威，节点不按时间自动回收 `allocated`，
避免把慢启动或控制面短暂不可用期间的正常会话误释放。

## 7. 预热池

- 按 `(imageId, gameId)` 维护 `PrewarmCount`（默认 2）台 `ready`。
- 补池协程每 2s 对账；同时创建不超过 2 台，避免开机风暴。
- 新镜像发布：新池先建，旧池 `draining`，旧 VM 释放后删除。
- 池空时分配走“现场创建”，返回 202 + 预计时间，客户端显示排队。

## 8. 故障处理

| 现象 | 处理 |
|---|---|
| 开机 120s 无心跳 | 销毁重建，failure+1，3 次后节点降级 |
| GPU-P 适配器丢失 | 重建 VM；仍失败则上报节点不可用 |
| 软重置超时 | 转硬重置 |
| guest agent 不在 | 硬重置；连续失败告警 |
| 差分盘损坏 | 删除重建，记录事件 |
| 控制面分配超时但节点已 `allocated` | 控制面调 `POST /api/vms/release-by-session` 按 `sessionId` 回收；节点侧幂等 |

## 9. 观测

`pool_ready{image,game}`、`pool_allocated`、`alloc_seconds`、`reset_seconds{soft|hard}`、
`boot_seconds`、`failures_total`、每 VM `resets`。node-agent `/metrics` 或日志汇总。

## 10. 与 HTTP API 的映射

| 操作 | API | 说明 |
|---|---|---|
| 查看池 | GET /api/pool | ready/allocated/上限 |
| 分配 | POST /api/vms | 池空则现场创建 |
| 按会话释放 | POST /api/vms/release-by-session | 分配超时/5xx 时凭 `sessionId` 兜底回收 |
| 释放 | POST /api/vms/{name}/release | 默认软重置回池 |
| 硬重置 | POST /api/vms/{name}/reset?hard=1 | 后台执行 |
| 销毁 | DELETE /api/vms/{name} | 删 VM + 差分盘 |
| 补池 | POST /api/pool/replenish | 手动触发 |

## 11. 安全

- PowerShell Direct 需要宿主机管理员；guest 凭据用 DPAPI/凭据管理器保存，不落明文。
- node-agent 的 HTTP 端口只监听内网，控制面调用带共享 token。
- guest 内 reset 脚本只允许固定白名单操作，不接受任意命令。
