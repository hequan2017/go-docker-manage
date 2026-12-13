# GPU 虚拟化：GPU-P 与 DDA

本目录脚本把一张 NVIDIA 显卡分给多台 Windows 客户机。两条路线能力差别很大，
先选路线再动手：

| 维度 | GPU-P（GPU 分区） | DDA（离散设备分配） |
|---|---|---|
| 隔离粒度 | 一张卡切成多个分区，多 VM 共享 | 整卡独占给一台 VM |
| 支持的宿主系统 | Windows 11 Pro/Enterprise、Windows Server 2022 | 仅 Windows Server 2016+ |
| 支持的显卡 | RTX 20 系及以上消费卡与专业卡 | 专业卡 / 数据中心卡（Quadro、RTX A、L4/A10 等） |
| 消费级 GeForce | 支持 | **不支持**，脚本会直接报错 |
| 客户机驱动 | 复用宿主机驱动 DLL，由脚本复制，**版本必须一致** | 客户机自行安装匹配版本驱动 |
| 检查点 / 快照 | 不支持 | 不支持 |
| 热迁移 | 不支持 | 不支持 |
| 分区间性能隔离 | 弱（共享编解码器与显存带宽） | 强（整卡） |
| 典型场景 | 云游戏多开、按路售卖 | 单台高性能工作站、需要独占算力 |

结论：**消费级 GeForce 只能走 GPU-P**；DDA 需要 Windows Server + 专业卡，且会让宿主机
失去这张卡。云游戏多开的默认路线是 GPU-P。

## 1. GPU-P 原理

Hyper-V 的 GPU 分区（GPU Partitioning，简称 GPU-P）把物理 GPU 的调度能力暴露给客户机：

1. 宿主机把 GPU 标记为「可分区」（`Get-VMHostPartitionableGpu` 能看到条目）；
2. 每台 VM 通过 `Add-VMGpuPartitionAdapter` 拿到一个分区适配器；
3. 客户机不装完整 NVIDIA 驱动包，而是使用**宿主机驱动目录里的同一批 DLL**
   （`DriverStore\FileRepository\nv*` 与 `nvapi64.dll`、`nvcuda.dll`、`nvEncodeAPI64.dll` 等）；
4. 客户机里的游戏/D3D/NVENC 调用最终落到宿主机 GPU 上，由 Hyper-V 做时间片与显存分配。

因此：

- **宿主机与客户机的驱动版本必须完全一致**。宿主机升级驱动后，客户机里的旧 DLL 会与新内核
  驱动不匹配，表现为花屏、编码初始化失败、设备管理器黄色感叹号。升级后必须重跑
  `New-GameVm.ps1 -VMName <名称> -DriverCopyOnly`。
- 客户机**不要**再装一遍 NVIDIA 官方驱动包（会覆盖复制进去的 DLL，且可能装错版本）；
  只有 DDA 才需要在客户机内独立安装驱动。
- 分区参数（脚本已设置，注意它们属于 **Set-VM**，不是 Set-VMGpuPartitionAdapter）：
  - `GuestControlledCacheTypes = $true`：允许客户机控制缓存类型，3D 应用必需；
  - `LowMemoryMappedIoSpace = 1GB`；
  - `HighMemoryMappedIoSpace = 32GB`：4K 分辨率与大显存场景需要更大的 MMIO 窗口，
    这是 4K144 档位能跑起来的前提之一。

## 2. DDA 原理与限制

DDA 把整张 PCIe 显卡从宿主机卸载（`Dismount-VMHostAssignableDevice`），
再以 `Add-VMAssignableDevice` 独占给一台 VM。客户机看到的是真实 PCI 设备，
需要自己安装驱动。

限制：

- 仅 Windows Server 2016 及以上；客户端 Windows 没有这套 cmdlet。
- **消费级 GeForce 不支持 DDA**（NVIDIA 在驱动/固件层限制），只能用 GPU-P。
- 卸载后宿主机失去该卡的显示与计算能力；如果宿主机只有这一张卡，控制台会没有画面，
  必须靠另一张卡/核显或远程管理。
- 同样不支持检查点与热迁移；VM 一停，GPU 就空转。
- 一台 VM 只能分到整卡，不能把一张卡拆给两台 VM（那是 GPU-P 做的事）。

脚本用法：

```powershell
# 1. 查可分配设备（Server 才有）
Get-VMHostAssignableDevice

# 2. 建 DDA VM：会卸载宿主机上的这张卡，必须 -Confirm
.\New-GameVm.ps1 -VMName CG-DDA-01 -AssignmentMode Dda -DdaLocationPath 'PCIROOT(0)#PCI(0100)#PCI(0000)' -Confirm

# 3. 删除 VM 时把设备还回宿主机
.\Remove-GameVm.ps1 -VMName CG-DDA-01 -Confirm -RemountDda
```

`Get-PnpDevice` 的 `InstanceId` **不能**直接当 LocationPath 用，必须用
`Get-VMHostAssignableDevice` 返回的 `LocationPath`。

## 3. 为什么不支持快照 / 热迁移

GPU 分区与 DDA 都把物理设备的运行状态（显存内容、编解码会话、上下文）挂在宿主机上，
Hyper-V 无法把它们序列化进检查点，也无法在迁移目标机上复原。所以：

- `Set-VM -CheckpointType Disabled`（脚本已设），避免误操作产生不可用的检查点；
- 预热池只能靠「**关机模板 + 复制 VHDX + 重跑 -DriverCopyOnly**」，不能靠 checkpoint 恢复；
- 升级宿主机驱动、打补丁必须停机窗口，不能在线迁移规避；
- 母盘（模板 VM → 只读 L0 → L1）的完整制作流程见第 10 节。

## 4. Windows 授权提醒

- **客户端 Windows 不允许商业多用户托管**：Windows 11 Pro/Enterprise 的许可只覆盖
  单用户交互使用，不能把一台机器切成多个付费用户同时用。对外运营必须用
  Windows Server + RDS（含 RDS CAL），或每台 GPU-P VM 单独授权。
- GPU-P VM 里的 Windows 是独立安装，需要独立授权；用同一份 VHDX 复制出来的每台 VM
  都要算一台。
- RDS 路线同样需要 RDS CAL，且 RDS 会话内的 GPU 加速另有约束（不是本目录脚本能解决的）。
- NVIDIA：消费级 GeForce 驱动的商用/数据中心使用受 EULA 限制，正式运营前确认
  NVIDIA 的授权口径（vGPU/RTX vWS 等）。

## 5. 客户机内还需要做什么

1. **系统**：Windows Server 2022 或 Windows 11 Pro/Enterprise；装完打齐补丁再关机做模板
   （模板 VM 用 `New-GoldenVm.ps1` 建，导出用 `Export-GoldenImage.ps1`，见第 10 节）。
2. **集成服务**：Win11 自带；Server 安装 Hyper-V Integration Services。
   确认网络、心跳、时间同步正常（`Get-VMIntegrationService -VMName <名称>`）。
3. **驱动**：GPU-P 用脚本复制的 DLL，**不要**装官方驱动包；DDA 才装官方驱动。
   验收：设备管理器出现 NVIDIA 适配器，客户机内 `nvidia-smi` 能看到卡（脚本会复制
   `nvidia-smi.exe` 到 `Program Files\NVIDIA Corporation\NVSMI`）。
4. **调优**：在客户机里跑 `configure-host.ps1`（关更新重启、休眠、屏保、Game Bar、
   全屏优化、固定分辨率），再跑 `validate.ps1` 复核。
5. **显示**：VM 默认分辨率由 `Set-VMVideo` 设为 1920x1080；4K144 档位要在客户机内
   手动切到 3840x2160@144（需要显示器/虚拟显示器支持该模式），并关 HDR。
6. **假负载**：无物理显示器的节点，客户机里同样需要虚拟显示器或假负载，否则采集无输出。
7. **游戏与反作弊**：部分反作弊会拒绝虚拟机，先确认目标游戏在 Hyper-V 下的可用性；
   必要时给 VM 加 `Set-VM -EnhancedSessionTransportType` 之外的处理不在本目录范围。
8. **agent**：把 `cloudgame-agent.exe` 放进客户机并加入启动项，用 `cgplayer`（或专用账号）
   会话运行。

## 6. 驱动复制：清单与排错

脚本从宿主机复制：

| 来源 | 目标（客户机） |
|---|---|
| `%SystemRoot%\System32\DriverStore\FileRepository\nv*`（目录） | `<系统盘>\Windows\System32\DriverStore\FileRepository\` |
| `nvapi64.dll`、`nvml.dll`、`nvcuda.dll`、`nvEncodeAPI64.dll`、`nvngx.dll`、`nvofapi64.dll`、`nvoptix.bin` | `<系统盘>\Windows\System32\` |
| `nvidia-smi.exe`（可选，便于验收） | `<系统盘>\Program Files\NVIDIA Corporation\NVSMI\` |

常见失败：

| 现象 | 原因 | 处理 |
|---|---|---|
| 复制时报文件占用 | VM 没关机，或 VHDX 被其他进程挂载 | 关机后重跑；`-DriverCopyOnly -Confirm` 可让脚本强制关机 |
| 「VHD 里没有已安装的 Windows」 | 新 VHDX 还没装系统 | 先装系统再 `-DriverCopyOnly` |
| 设备管理器黄色感叹号 / 代码 43 | 驱动 DLL 与宿主机版本不一致 | 宿主机升级驱动后重跑 `-DriverCopyOnly` |
| 客户机能识别卡但游戏花屏 | 客户机装过官方驱动包，覆盖了复制文件 | 卸载客户机驱动，重跑 `-DriverCopyOnly` |
| `nvidia-smi` 在客户机报错 | 只复制了 DLL，未复制 nvidia-smi 或 PATH 不含 | 手动把 nvidia-smi 放到 `NVSMI` 目录并加 PATH |
| 4K 下随机黑屏 / D3D 设备丢失 | HighMMIO 太小 | 用 Set-VM 确认 `HighMemoryMappedIoSpace` ≥ 32GB（脚本默认已设） |
| 执行 Set-VMGpuPartitionAdapter 报「找不到参数」 | 这组参数属于 Set-VM | 改用 `Set-VM -GuestControlledCacheTypes/-LowMemoryMappedIoSpace/-HighMemoryMappedIoSpace` |

## 7. 4K144 / 2K60 的额外注意

- **NVENC 并发**：单卡能同时跑几路编码由驱动 license 与芯片编码器数量决定。
  消费级新驱动约 8 路 1080p60；4K144 单路码率与像素吞吐都很高，实际能跑的路数要实测。
  用 `nvidia-smi --query-gpu=encoder.stats.sessionCount --format=csv` 观察。
- **PCIe 带宽**：当前 agent 采集后有 GPU→CPU 回读，4K144 NV12 约 1.8GB/s，
  建议 Gen4 x16；Gen3 x16 或 Gen4 x8 会成为瓶颈。
- **MMIO**：HighMMIO 32GB 是 4K 与多路大显存的前提；不要为了省地址空间调小。
- **内存**：4K144 客户机建议 16GB 起，宿主机还要给每台 VM 留出 Hyper-V 开销。
- **网卡**：4K144 目标码率 60-100Mbps，但突发与多路需要 2.5G 起步，推荐 10G。

## 8. 常用命令

```powershell
# 宿主机：可分区 GPU
Get-VMHostPartitionableGpu

# 某台 VM 的分区参数
Get-VMGpuPartitionAdapter -VMName CG-01 | Format-List *

# 修正分区参数（属于 Set-VM；Set-VMGpuPartitionAdapter 只有 VRAM/编解码/计算权重）
Set-VM -Name CG-01 -GuestControlledCacheTypes $true -LowMemoryMappedIoSpace 1GB -HighMemoryMappedIoSpace 32GB

# 分区整体情况
Get-VM | ForEach-Object { Get-VMGpuPartitionAdapter -VMName $_.Name -ErrorAction SilentlyContinue }

# 客户机内（GPU-P 复制了 nvidia-smi 时）
& 'C:\Program Files\NVIDIA Corporation\NVSMI\nvidia-smi.exe'
```

## 9. 风险

1. DDA 卸载宿主机 GPU 后，本机控制台可能黑屏，远程管理通道要提前准备好。
2. GPU-P 分区间没有强隔离：一路跑满编码会挤压其他路，必须按实测容量售卖。
3. 驱动版本漂移是 GPU-P 最常见的故障源；把「升级宿主机驱动 → 重跑 -DriverCopyOnly」
   写进变更流程。
4. 删除 VM 时默认保留 VHDX，别顺手加 `-DeleteVhd` 把模板删了。
5. 客户机 Windows 授权、RDS CAL、NVIDIA 商用条款都要单独确认（见第 4 节）。
## 10. 黄金镜像流水线脚本（New-GoldenVm / Export-GoldenImage）

两个脚本把「装一次系统」变成可重复的母盘发布：

```
New-GoldenVm.ps1（建模板 VM）
   -> 装 Windows / 驱动 / agent
   -> prepare-golden.ps1 -CheckOnly（自检）→ -Sysprep -Confirm（关机）
   -> Export-GoldenImage.ps1（只读 L0 + meta.json，可选 -CreateGameLayer 建 L1）
   -> node-agent Pools 池引用
```

> 与 `New-GameVm.ps1` 的分工：`New-GameVm.ps1` 造**会话** VM（挂 GPU-P 分区 + 复制驱动）；
> `New-GoldenVm.ps1` 造**母盘** VM（先挂 ISO 装系统）。两者硬件规格一致，装完系统后仍用
> `New-GameVm.ps1 -DriverCopyOnly` 复制驱动。完整流程见 [../../docs/pc-farm.md](../../docs/pc-farm.md) 第 3 节。

### 10.1 New-GoldenVm.ps1

```powershell
# 建模板 VM（不自动装系统），装完系统后再补驱动
.\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -MemoryGB 16 -CPUs 8
# 纯 CPU 镜像（宿主机没有可分区 GPU）
.\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -SkipGpuPartition
# 重建同名 VM 与系统盘（客户机内容会丢）
.\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -RecreateVhd -Confirm
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | 字母/数字/点/下划线/连字符，且以字母或数字开头 |
| `-ISO` | 必填 | Windows 安装 ISO（`.iso`），只挂到虚拟光驱，不自动安装 |
| `-VhdPath` | `<VmRoot>\<VMName>\Virtual Hard Disks\<VMName>-system.vhdx` | 系统盘路径 |
| `-VhdSizeGB` | 80 | 空白 VHDX 大小（≥40） |
| `-MemoryGB` | 16 | 固定内存（≥8，动态内存强制关闭） |
| `-CPUs` | 8 | 虚拟处理器（别名 `-ProcessorCount`） |
| `-SwitchName` | Default Switch | 必须已存在的虚拟交换机 |
| `-GpuIndex` | 0 | 第几张可分区 GPU（`Get-VMHostPartitionableGpu` 下标） |
| `-SkipGpuPartition` | 关 | 不挂 GPU-P 分区（纯 CPU 镜像） |
| `-VmRoot` | `%ProgramData%\CloudGame\Hyper-V` | VM 与磁盘根目录 |
| `-RecreateVhd` | 关 | 删除已存在的系统盘后重建（必须同时 `-Confirm`） |
| `-StartAfterCreate` | 关 | 建完立即启动，进控制台装系统 |
| `-Confirm` | 关 | 确认破坏性操作（重建同名 VM、删除系统盘） |

建好后的规格：Gen2、固定内存、关动态内存/检查点/自动启动、ISO 设为第一启动项、
Secure Boot（MicrosoftWindows 模板）+ vTPM（Win11 安装要求 TPM 2.0，失败只告警）、
可选 GPU-P（`GuestControlledCacheTypes` + LowMMIO 1GB + HighMMIO 32GB）、默认 1920x1080。

### 10.2 Export-GoldenImage.ps1

```powershell
# 首次导出 L0（模板 VM 已关机、sysprep 已完成）
.\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -Version 2026.12.13
# 同时建空 L1 游戏层（游戏要之后挂进构建 VM 安装）
.\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -CreateGameLayer default
# 覆盖已发布的 L0（旧 L1 全部失效，必须 -Confirm）
.\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -Confirm -VerifyCopy
```

| 参数 | 默认 | 说明 |
|---|---|---|
| `-VMName` | 必填 | 模板虚拟机名称 |
| `-ImageID` | 必填 | 镜像目录名，必须与 node-agent 的 `ImageID` 一致 |
| `-ImagesRoot` | `C:\cg\images` | 镜像根目录（与 node-agent `ImagesRoot` 对应） |
| `-Version` | 当天 `yyyy.MM.dd` | 版本号，写入 `meta.json`；换驱动/补丁要换版本 |
| `-DriverVersion` | 宿主机 `nvidia-smi` | NVIDIA 驱动版本，读不到时写 `unknown` |
| `-SourceVhdPath` | VM 第一块硬盘 | 模板 VM 的系统盘 |
| `-CreateGameLayer` | 空 | GameID；用 `New-VHD -Differencing` 建 `games\<GameID>.vhdx`（L1） |
| `-SkipPrecheck` | 关 | 跳过只读挂载预检（磁盘被占用时兜底） |
| `-VerifyCopy` | 关 | 复制后比对源盘/目标盘 SHA-256（多一遍全盘读取） |
| `-Confirm` | 关 | 确认破坏性操作（强制关机、覆盖 L0、覆盖 L1） |

产物：

```
C:\cg\images\win11-base\
  system.vhdx          L0 系统盘，只读；SHA-256 记在 meta.json
  meta.json            版本 / 驱动 / 时间 / hash / 预检结果 / L1 清单
  games\default.vhdx   L1 差分盘，父盘为 system.vhdx，只读
```

行为与边界：

- 模板 VM 必须 `Off`；不是 `Off` 且没加 `-Confirm` 直接报错，加了才会 `Stop-VM -Force`。
- 系统盘必须是独立盘（Dynamic/Fixed）；差分盘会被拒绝（L0 不能是别人的子盘）。
- 预检只读挂载：找不到已安装的 Windows → 失败；没有 sysprep 成功标记 → 告警但继续。
- 覆盖 `system.vhdx` 或同名 L1 必须 `-Confirm`，且旧差分链会失效（脚本会列出受影响的 L1 名字）。
- L0/L1 会置文件只读 + `Set-VHD -ReadOnly`；之后 `-DriverCopyOnly`、打补丁、装游戏都要先取消只读。
- 退出码：成功 0；参数/前置检查失败用 `throw`（非 0）。导出是重 IO 操作，没有 `-DryRun`。

### 10.3 排错入口

| 现象 | 处理 |
|---|---|
| 导出报“系统盘是差分盘” | 模板 VM 的系统盘是别的 L1；先合并成独立盘再导出 |
| 导出报找不到 Windows | 确认 `-SourceVhdPath`，或先在客户机装完系统 |
| 复制后大小不一致 | 目标盘空间不足/复制中断；清理后重跑，`-VerifyCopy` 确认内容 |
| `-DriverCopyOnly` 报文件占用 | L0 还是只读，或 VM 没关机 |

更完整的错误表见 [../../docs/pc-farm.md](../../docs/pc-farm.md) 第 3.7 节。
