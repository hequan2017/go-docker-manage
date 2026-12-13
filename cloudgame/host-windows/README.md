# Windows 宿主机底座脚本（host-windows）

面向「Windows 11 Pro/Enterprise 23H2+ 或 Windows Server 2022 + NVIDIA RTX 20 系以上（NVENC）」
的宿主机工程化落地脚本：预检、幂等调优、Hyper-V GPU-P / Server DDA 建机、交付验收与弱网测试入口。
全部为 Windows 原生方案，不依赖任何第三方虚拟化层。

在整条链路里的位置：

```
preflight.ps1 ──> configure-host.ps1 ──> 装游戏/装 agent ──> validate.ps1
                                       └──> gpu-p/New-GameVm.ps1（多开时，每台 VM 重复后三步）

母盘：gpu-p/New-GoldenVm.ps1 ──> 装 Windows/驱动/agent ──> sysprep ──> gpu-p/Export-GoldenImage.ps1（只读 L0/L1）
```

协议与串流实现见 [../docs/protocol.md](../docs/protocol.md)、[../README.md](../README.md)；
宿主机准备的整体说明见 [../docs/host-setup.md](../docs/host-setup.md)。

## 1. 脚本清单

| 文件 | 作用 | 需要管理员 | 会修改系统 | 退出码 |
|---|---|---|---|---|
| `preflight.ps1` | 只读预检，输出 PASS/WARN/FAIL 表格与修复建议 | 否（未提权时部分项 SKIP） | 否 | 0/1/2 |
| `configure-host.ps1` | 幂等调优：电源、休眠、屏保、Game Bar、全屏优化、显示、更新重启、长路径、网卡 | 是 | 是（支持 `-DryRun`） | 0 |
| `validate.ps1` | 交付验收，输出 JSON 报告 + 人读表格 | 否（VM 检查需提权） | 否 | 0/1 |
| `gpu-p/New-GameVm.ps1` | 建 GPU-P 分区 VM，或 Server DDA 独占 VM；复制宿主机 NVIDIA 驱动 | 是 | 是（建 VM、挂载 VHDX、DDA 卸载宿主 GPU） | 异常用 throw |
| `gpu-p/Remove-GameVm.ps1` | 删 VM：先关机再摘 GPU 分区/DDA 设备，默认保留 VHDX | 是 | 是（删除） | 0/1 |
| `gpu-p/New-GoldenVm.ps1` | 建黄金镜像模板 VM：Gen2、固定内存、可选 GPU-P、ISO 虚拟光驱、空白系统盘（**不自动装系统**） | 是 | 是（建 VM） | 异常用 throw |
| `gpu-p/Export-GoldenImage.ps1` | 导出只读 L0（复制 + 只读 + SHA-256 + `meta.json`），可选 `-CreateGameLayer` 建 L1 | 是 | 是（复制/覆盖镜像、停 VM、建差分盘） | 异常用 throw |
| `netem/README.md` | Windows 弱网模拟方案（clumsy 预设、测试矩阵） | — | — | — |
| `gpu-p/README.md` | GPU-P / DDA 原理、驱动版本要求、客户机清单 | — | — | — |

所有 `.ps1` 均为 **UTF-8 with BOM + CRLF**，中文注释/日志才能在 PowerShell 5.1 下正确显示。
PowerShell 7 也能跑，但本文档以 5.1 为基线（Windows 11 / Server 2022 自带）。

## 2. 前置条件

- Windows 11 Pro/Enterprise 23H2+（Build 22631+）或 Windows Server 2022（Build 20348+）。
- NVIDIA RTX 20 系及以上独显；驱动建议 552.22 以上（GPU-P 需要）。
- 8 核 16 线程以上、32GB 内存起、NVMe 数据盘、HDMI 假负载（无头机器必需）。
- 首次运行前确认执行策略（只放开当前用户，别用 Unrestricted）：

```powershell
Set-ExecutionPolicy -Scope CurrentUser RemoteSigned
```

- 多开路线：Windows Server + RDS，或 Hyper-V + GPU-P。**客户端 Windows 不允许商业多用户托管**，
  正式对外运营必须走 Server 授权或按 VM 单独授权，见第 7 节。

## 3. 执行顺序（首次部署）

### 步骤 1：只读预检

```powershell
cd cloudgame\host-windows
powershell -ExecutionPolicy Bypass -File .\preflight.ps1
# 4K144 档位、游戏盘在 D 盘：
powershell -ExecutionPolicy Bypass -File .\preflight.ps1 -Profile 4k144 -RootPath 'D:\Games'
```

作用：不改任何设置，先确认系统版本、CPU 虚拟化、内存、磁盘、GPU/驱动、显示模式、
PCIe 链路、Hyper-V、电源计划、NVENC、网卡链路与调优、巨帧、QoS、长路径、Game DVR、
更新重启策略。任一 FAIL 先按「修复建议」处理，再进入下一步。

### 步骤 2：演练调优（推荐先跑一次）

```powershell
# 管理员 PowerShell
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -DryRun
```

作用：打印每一步将做什么，不写注册表、不改电源方案。确认清单符合预期后再正式执行。

### 步骤 3：正式调优

```powershell
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1
# 需要网卡调优（RSS/中断节流/节能）+ 建本地游戏账号：
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -TuneNetwork -CreatePlayerUser
# 只对某个游戏关全屏优化，并把桌面锁到 2560x1440：
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -GameExePath 'D:\Games\Apex\apex.exe' -ResolutionWidth 2560 -ResolutionHeight 1440
```

每一步都会打印 `已设置 / 已存在 / 跳过 / 失败`，可重复执行（幂等）。
包含：卓越性能电源计划 + 处理器最小 100%、关睡眠/休眠/快速启动/屏保/锁屏、
关 Game Bar 与 Game DVR、关全屏优化（全局 + 可选 per-app）、固定分辨率、
阻止更新自动重启（带风险说明）、开长路径、可选建 `cgplayer`、可选网卡调优与 QoS。

### 步骤 4：装游戏与 agent

安装游戏/launcher，按 [../README.md](../README.md) 构建 `agent` 与 `player`，
把 agent 放到游戏用户会话里跑。首次逐个游戏验证：无边框窗口、目标档位分辨率与帧率。

### 步骤 5：交付验收

```powershell
powershell -ExecutionPolicy Bypass -File .\validate.ps1
# 指定档位、构建产物和 GPU-P VM：
powershell -ExecutionPolicy Bypass -File .\validate.ps1 -Profile 2k60 -VmName CG-01 -AgentPath 'D:\build\agent\Release\cloudgame-agent.exe' -PlayerPath 'D:\build\player\Release\cloudgame-player.exe'
```

作用：检查 agent/player 可执行文件、8443 端口、GPU 编码会话、显示模式（分辨率 + 刷新率）、
PCIe 链路、网卡带宽、电源计划、Hyper-V/GPU-P 或 DDA 状态，写
`validate-report.json`（UTF-8 无 BOM），退出码 0=通过、1=有 FAIL。

### 步骤 6（多开）：建 GPU 虚拟机

```powershell
# 第一次：先建 VM，跳过驱动复制（客户机还没装系统）
powershell -ExecutionPolicy Bypass -File .\gpu-p\New-GameVm.ps1 -VMName CG-01 -MemoryGB 12 -ProcessorCount 6 -SkipDriverCopy

# 客户机装完 Windows、打齐补丁、关机后，复制宿主机驱动
powershell -ExecutionPolicy Bypass -File .\gpu-p\New-GameVm.ps1 -VMName CG-01 -DriverCopyOnly

# 再启动（VM 已存在时会自动查找挂载的 VHDX）
Start-VM -Name CG-01
```

建 VM 时做的事：Gen2、固定内存、关动态内存、关检查点、自动停止动作 TurnOff、
`Add-VMGpuPartitionAdapter` 挂分区；`Set-VM` 设 GuestControlledCacheTypes / LowMMIO 1GB / HighMMIO 32GB、
挂 VHDX 后把宿主机 `DriverStore\FileRepository\nv*` 与 `nvapi64.dll` 等复制进客户机。

删除：

```powershell
powershell -ExecutionPolicy Bypass -File .\gpu-p\Remove-GameVm.ps1 -VMName CG-01 -Confirm
# 连磁盘一起删（模板盘不要加）
powershell -ExecutionPolicy Bypass -File .\gpu-p\Remove-GameVm.ps1 -VMName CG-01 -Confirm -DeleteVhd
```

DDA（仅 Windows Server + 专业卡/数据中心卡）：

```powershell
# 先取 LocationPath
Get-VMHostAssignableDevice
# 建独占 VM（会卸载宿主机上的这张卡，必须 -Confirm）
powershell -ExecutionPolicy Bypass -File .\gpu-p\New-GameVm.ps1 -VMName CG-DDA-01 -AssignmentMode Dda -DdaLocationPath 'PCIROOT(0)#PCI(0100)#PCI(0000)' -Confirm
```

### 步骤 7：制作黄金镜像（母盘）

```powershell
# 1) 建模板 VM：只挂 ISO，不自动装系统（-StartAfterCreate 直接进安装界面）
powershell -ExecutionPolicy Bypass -File .\gpu-p\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -StartAfterCreate

# 2) 装完 Windows、打齐补丁、关机；复制宿主机 NVIDIA 驱动
powershell -ExecutionPolicy Bypass -File .\gpu-p\New-GameVm.ps1 -VMName CG-GOLDEN-01 -DriverCopyOnly

# 3) 客户机内：装运行库/游戏平台/agent，先自检再 sysprep（sysprep 会关机）
.\prepare-golden.ps1 -CheckOnly
.\prepare-golden.ps1 -Sysprep -Confirm

# 4) 宿主机：导出只读 L0（可选同时建空 L1）
powershell -ExecutionPolicy Bypass -File .\gpu-p\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -CreateGameLayer default
```

产物是 `C:\cg\images\win11-base\system.vhdx`（只读）+ `meta.json`（版本/驱动/hash）；
L1 在 `games\default.vhdx`，装游戏要挂到构建 VM 里做（见
[../docs/pc-farm.md](../docs/pc-farm.md) 第 3 节）。最后把 node-agent 的 `ImageID/GameID` 指过去、
设 `AutoCreateGameDisk: false`，重启 agent 或 `POST /api/pool/replenish`。

### 步骤 8：弱网验证

见 [netem/README.md](netem/README.md)：clumsy 预设覆盖 30/60/100ms RTT 与 1%/3%/5% 丢包、
10ms 抖动、20Mbps 限速，配合 agent/player 的 `stats` 字段验证丢包与关键帧恢复。

## 4. 参数速查

### preflight.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-Profile` | 1080p60 | 1080p60 / 2k60 / 4k144，决定期望分辨率、刷新率、网卡门槛 |
| `-RootPath` | 系统盘 | 检查该卷剩余空间（游戏盘） |
| `-MinFreeDiskGB` | 100 | 剩余空间下限 |
| `-MinMemoryGB` | 32 | 物理内存下限 |
| `-ExpectedResolution` / `-ExpectedRefreshRate` | 跟随档位 | 手动覆盖期望值 |
| `-MinDriverMajor` | 552 | NVIDIA 驱动营销版本号下限 |

### configure-host.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-DryRun` | 关 | 演练，不写系统 |
| `-CreatePlayerUser` / `-PlayerUserName` | 关 / cgplayer | 建无密码本地游戏账号 |
| `-GameExePath` | 空 | 给指定 exe 打「禁用全屏优化」兼容性标记 |
| `-ResolutionWidth` / `-ResolutionHeight` / `-RefreshRate` | 1920/1080/60 | 目标显示模式（刷新率需 NVIDIA 控制面板） |
| `-SkipUpdatePolicy` | 关 | 不写 Windows Update 策略 |
| `-SkipDisplay` | 关 | 不动显示模式 |
| `-TuneNetwork` | 关 | 网卡节能/中断节流/RSS/巨帧/QoS |
| `-EnableJumboFrame` | 关 | 巨帧 9014（要求全链路 MTU 一致） |
| `-QosDscp` / `-UdpPortStart` / `-UdpPortEnd` | 46 / 0 / 0 | 串流 UDP 打标；端口为 0 表示匹配全部 UDP |

### validate.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-Profile` | 1080p60 | 期望档位 |
| `-SignalingHost` / `-SignalingPort` | 127.0.0.1 / 8443 | 信令服务 |
| `-AgentPath` / `-PlayerPath` | 自动查找 | 可执行文件 |
| `-SearchRoot` | 仓库根 | 构建产物搜索根 |
| `-VmName` | 空 | 校验具体 GPU-P/DDA VM |
| `-OutputPath` | 脚本目录 validate-report.json | JSON 报告 |
| `-TcpTimeoutMs` | 2000 | TCP 超时 |

### gpu-p/New-GameVm.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | 字母/数字/点/下划线/连字符 |
| `-AssignmentMode` | GpuP | GpuP 或 Dda（Dda 仅 Server + 专业卡） |
| `-GpuIndex` | 0 | 第几张可分区 GPU |
| `-MemoryGB` / `-ProcessorCount` | 12 / 6 | 固定内存与 vCPU |
| `-VhdPath` | `<VmRoot>\<VMName>\Virtual Hard Disks\<VMName>.vhdx` | 系统盘 |
| `-SwitchName` | Default Switch | 虚拟交换机（需已存在） |
| `-VmRoot` | `%ProgramData%\CloudGame\Hyper-V` | VM 与磁盘根目录 |
| `-VhdSizeGB` | 80 | VHDX 不存在时新建大小 |
| `-SkipDriverCopy` | 关 | 客户机未装系统时必须用 |
| `-DriverCopyOnly` | 关 | 只补驱动，不动 VM |
| `-DdaLocationPath` | 空 | DDA 的 LocationPath（`Get-VMHostAssignableDevice`） |
| `-StartAfterCreate` | 关 | 建完立即启动 |
| `-Confirm` | 关 | 确认破坏性操作（重建 VM、停 VM、DDA 卸载宿主 GPU） |


### gpu-p/New-GoldenVm.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | 模板虚拟机名称（字母/数字/点/下划线/连字符） |
| `-ISO` | 必填 | Windows 安装 ISO，只挂虚拟光驱，不自动安装 |
| `-VhdPath` | `<VmRoot>\<VMName>\Virtual Hard Disks\<VMName>-system.vhdx` | 系统盘 |
| `-VhdSizeGB` | 80 | 空白 VHDX 大小（≥40） |
| `-MemoryGB` | 16 | 固定内存（≥8） |
| `-CPUs` | 8 | vCPU（别名 `-ProcessorCount`） |
| `-SwitchName` | Default Switch | 虚拟交换机（需已存在） |
| `-GpuIndex` | 0 | 第几张可分区 GPU |
| `-SkipGpuPartition` | 关 | 不挂 GPU-P（纯 CPU 镜像） |
| `-VmRoot` | `%ProgramData%\CloudGame\Hyper-V` | VM 与磁盘根目录 |
| `-RecreateVhd` | 关 | 删除已存在系统盘后重建（必须 `-Confirm`） |
| `-StartAfterCreate` | 关 | 建完立即启动装系统 |
| `-Confirm` | 关 | 确认破坏性操作（重建 VM、删除系统盘） |

### gpu-p/Export-GoldenImage.ps1

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | 模板虚拟机名称 |
| `-ImageID` | 必填 | 镜像目录名，须与 node-agent 的 `ImageID` 一致 |
| `-ImagesRoot` | `C:\cg\images` | 镜像根目录 |
| `-Version` | 当天 `yyyy.MM.dd` | 写入 `meta.json` 的版本号 |
| `-DriverVersion` | 宿主机 `nvidia-smi` | NVIDIA 驱动版本（可覆盖） |
| `-SourceVhdPath` | VM 第一块硬盘 | 系统盘路径 |
| `-CreateGameLayer` | 空 | GameID；建 `games\<GameID>.vhdx` L1 差分盘 |
| `-SkipPrecheck` | 关 | 跳过只读挂载预检 |
| `-VerifyCopy` | 关 | 比对源盘/目标盘 SHA-256 |
| `-Confirm` | 关 | 确认破坏性操作（停 VM、覆盖 L0/L1） |

## 5. 验收标准

| 档位 | 分辨率/刷新率 | 目标码率 | 网卡下限 | 备注 |
|---|---|---|---|---|
| 1080p60 | 1920x1080@60 | 15 Mbps | 1 Gbps | 基线档，PCIe 3.0 x8 以上可用 |
| 2k60 | 2560x1440@60 | 20-25 Mbps | 1 Gbps | 采集回读约 0.33GB/s |
| 4k144 | 3840x2160@144 | 60-100 Mbps | 2.5 Gbps（推荐 10G） | 回读约 1.8GB/s，建议 PCIe 4.0 x16；单卡 NVENC 吞吐接近上限，多开需按路数折算 |

通用验收项：

- 冷启动到桌面 ≤ 30 秒（本机）；GPU-P VM ≤ 45 秒。
- `nvidia-smi --query-gpu=encoder.stats.sessionCount --format=csv` 能看到编码会话。
- agent 日志 capture < 6ms、encode < 12ms（协议 `stats` 字段）。
- 采集帧率 ≥ 58fps（1080p60 档），无持续 `request-keyframe`。
- `validate.ps1` 退出码 0，FAIL 为 0。

## 6. 风险提示（执行前必读）

1. **注册表与电源修改**：`configure-host.ps1` 会写 HKLM/HKCU 若干键并切电源方案。
   批量机器建议先用 `-DryRun` 出清单，再由变更评审执行；回滚见第 7 节。
2. **关闭更新自动重启**：只阻止「有登录用户时自动重启」，补丁仍会下载安装。
   长期不重启会停在「待重启」，安全性由维护窗口兜底；不要把 `wuauserv` 直接停用。
3. **无密码本地账号**：`-CreatePlayerUser` 建的是无密码账号，只适合物理隔离、机房内受控的宿主机。
   不要在公网可及的机器上配自动登录。
4. **DDA 是破坏性操作**：`-AssignmentMode Dda` 会把整张 GPU 从宿主机卸载，宿主机随即失去该卡
   的显示/计算能力，必须 `-Confirm`。消费级 GeForce 不支持 DDA（脚本会直接报错）。
5. **删除 VM 默认保留磁盘**：`-DeleteVhd` 才会删文件；模板盘、共享盘不要加这个参数。
6. **驱动复制的一致性**：GPU-P 客户机用的是宿主机复制的 DLL，宿主机升级驱动后必须重跑
   `-DriverCopyOnly`，否则客户机与宿主机版本不一致会花屏/编码失败。
7. **巨帧**：`-EnableJumboFrame` 要求网卡-交换机-对端 MTU 全链路一致，混合 MTU 会丢大包；
   串流 UDP 包 ≤1200 字节，非必需。
8. **QoS 打标**：只在本机出方向生效，交换机/路由器需信任 DSCP 并按队列调度；
   公网通常会被清零，只有专线/自建边缘链路才有意义。
9. **显示相关项不可脚本化**：HDR、动态刷新率、部分刷新率切换必须手工在「设置 / NVIDIA 控制面板」完成。
10. **覆盖 L0 会断掉 L1**：`Export-GoldenImage.ps1` 覆盖 `system.vhdx` 后，引用它的 L1 差分链全部失效，
    必须重建 L1；在线镜像换版本应当换 `ImageID`/目录，而不是原地覆盖。
11. **Windows 授权**：客户端 Windows 不允许商业多用户托管；RDS 需要 RDS CAL；
    GPU-P VM 里的 Windows 也要单独授权。正式多开用 Windows Server + RDS 或 GPU-P VM，
    并确认 NVIDIA 对消费级卡的商用限制。

## 7. 回滚指引（手工）

脚本不自动回滚，以下为逐项还原方法：

| 变更 | 回滚 |
|---|---|
| 电源计划 | `powercfg /setactive 381b4222-f694-41f0-9685-ff5bb260df2e`（平衡） |
| 睡眠/显示器超时 | `powercfg /change standby-timeout-ac 30` 等按需恢复 |
| 休眠/快速启动 | `powercfg /hibernate on`，并把 `HiberbootEnabled` 置 1 |
| 屏保/锁屏 | HKCU `Control Panel\Desktop` 下 ScreenSaveActive / ScreenSaveTimeOut 恢复原值；删除 `NoLockScreen` |
| Game Bar / Game DVR | 删除 HKLM `...\Policies\Microsoft\Windows\GameDVR\AllowGameDVR`，HKCU 两项置 1 |
| 全屏优化 | 删除 HKCU `System\GameConfigStore` 下 GameDVR_FSE* 键；AppCompatFlags\Layers 删除对应值 |
| 更新重启策略 | 删除 HKLM `...\WindowsUpdate\AU\NoAutoRebootWithLoggedOnUsers` |
| 长路径 | `LongPathsEnabled` 置 0 |
| 网卡调优 | 网卡高级属性恢复默认；`Remove-NetQosPolicy -Name CloudGame-Stream` |
| cgplayer | `Remove-LocalUser -Name cgplayer`（先确认没有正在跑的会话） |
| GPU-P VM | `gpu-p/Remove-GameVm.ps1 -VMName <名称> -Confirm` |
| DDA | `Remove-VMAssignableDevice` 后 `Mount-VMHostAssignableDevice -LocationPath <路径>` |

## 8. 与其他目录的关系

| 目录 | 关系 |
|---|---|
| `../agent/` | 在 `cgplayer`（或当前交互用户）会话里运行，依赖本目录的电源/显示/网卡调优 |
| `../player/` | 播放端；验收脚本会检查其可执行文件 |
| `../protocol/` | 线格式；与脚本无关，但端口（8443）和 UDP 端口范围由协议决定 |
| `../../../app/signaling/` | 信令服务，`validate.ps1` 检查其 8443 端口 |
| `../docs/host-setup.md` | 宿主机整体手册（硬件、三条多开路线、边缘部署清单） |
