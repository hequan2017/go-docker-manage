# PC Farm 与 Windows 镜像/重装方案

结论：**是，做成镜像 + 每会话差分盘，重装就是换差分盘/换父盘；但“快速启动”靠预热池和差分盘，
不是每次重装。** 云游戏场景里 99% 的“重装”其实是“把会话盘回滚到黄金镜像”，不是装系统。

## 1. 两种农场形态

| | A. GPU-P 虚拟机农场 | B. 裸机 PC Farm |
|---|---|---|
| 一台物理机 | 切成 2–8 台 Windows VM | 一台机器一个玩家 |
| 镜像 | 黄金 VHDX + 每 VM 差分盘 | 无盘 PXE/iSCSI，或本地盘 + 还原 |
| 重装 | 删除差分盘，挂新父盘 | 切母盘/重下发 WIM/FFU |
| 快速启动 | 预热池 + 差分盘秒级创建 | 无盘冷启动 20–30s，休眠 10–20s |
| 隔离 | 强（VM） | 弱（本机会话） |
| 适合 | 云游戏节点、正式多开 | 网吧/酒店/存量 PC 利旧 |

我们的 agent 跑在 Windows 会话里，两种形态都能用；正式多开优先 A。

## 2. 镜像分三层

```
L0 系统层  Windows + 驱动 + 运行库 + cg-agent        只读父盘，按机型/驱动包发版
   └─ L1 游戏层  游戏安装 + 平台客户端 + 反作弊        只读增量盘，按游戏版本发版
        └─ L2 会话层  用户存档/临时文件/注册表改动      可写差分盘，会话结束丢弃
```

- 挂载方式：VHDX 差分链（L2 的父盘是 L1，L1 的父盘是 L0）；无盘方案用 overlay 文件。
- 存档：L2 里的存档目录挂到独立小盘或对象存储，结束时同步，不随差分盘丢弃。
- 版本切换：新会话挂新 L1/L0；老会话不受影响，回滚只改父盘指针。
- L0/L1 都是**只读文件**：谁要写系统盘（复制驱动、打补丁、装游戏）都先取消只读，做完再恢复。

## 3. 母盘制作完整流程

一条流水线把“装系统”和“发镜像”分开：模板 VM 只装一次，之后所有会话 VM 都从只读 L0 拉差分盘。

```
New-GoldenVm.ps1                 guest/prepare-golden.ps1
建 Gen2 模板 VM  ──> 装 Windows/驱动/agent ──> -CheckOnly 自检 ──> -Sysprep -Confirm
                                                                      │
                                                                      ▼
                                                        Export-GoldenImage.ps1（宿主机）
                                                          ├─ images\<ImageID>\system.vhdx   只读 L0
                                                          ├─ images\<ImageID>\meta.json     版本/驱动/hash
                                                          └─ -CreateGameLayer <GameID>
                                                               └─ games\<GameID>.vhdx      只读 L1（差分盘）
                                                                      │
                                                                      ▼
                                                    node-agent Pools: ImageID / GameID / PrewarmCount
```

| 步骤 | 在哪执行 | 命令 | 产物 |
|---|---|---|---|
| 1. 建模板 VM | 宿主机 | `gpu-p\New-GoldenVm.ps1` | Gen2 VM + 空白系统 VHDX + ISO 光驱 |
| 2. 装系统/驱动/agent | 客户机 + 宿主机 | 手工装 Windows；`New-GameVm.ps1 -DriverCopyOnly`；`install-agent.ps1` | 可运行的系统盘 |
| 3. 自检 + sysprep | 客户机 | `prepare-golden.ps1 -CheckOnly`，再 `-Sysprep -Confirm` | 关机（Off）的模板盘 |
| 4. 导出 L0 | 宿主机 | `Export-GoldenImage.ps1 -ImageID <id>` | 只读 `system.vhdx` + `meta.json` |
| 5. 建 L1 | 宿主机 | `Export-GoldenImage.ps1 ... -CreateGameLayer <gameId>` | 只读 `games\<gameId>.vhdx` |
| 6. 池引用 | 宿主机 | 改 `node-agent` 的 `ImageID/GameID/Pools`，`POST /api/pool/replenish` | 预热池实例 |

### 3.1 建模板 VM（宿主机）

```powershell
cd cloudgame\host-windows\gpu-p
.\New-GoldenVm.ps1 -VMName CG-GOLDEN-01 -ISO 'D:\ISO\Win11_23H2.iso' -MemoryGB 16 -CPUs 8 -SwitchName 'Default Switch'
```

脚本建 Gen2 + 固定内存 + 关检查点 + 可选 GPU-P 分区（`-SkipGpuPartition` 可关）+ ISO 虚拟光驱 + vTPM/Secure Boot，
**不自动装系统**，结束会打印后续步骤。参数表见 [gpu-p/README.md](../host-windows/gpu-p/README.md) 第 10 节。

### 3.2 装 Windows、驱动与 agent（客户机）

1. 启动 VM，从 ISO 装 Windows（Server 2022 或 Win11 Pro/Ent），打齐补丁，装 Hyper-V 集成服务（Server）。
2. 关机，宿主机复制 NVIDIA 驱动（GPU-P 客户机**不要**自己装官方驱动包）：

```powershell
.\New-GameVm.ps1 -VMName CG-GOLDEN-01 -DriverCopyOnly
```

3. 启动 VM，装 VC++ 运行库、DirectX、游戏平台与 cg-agent：

```powershell
.\install-agent.ps1 -Source D:\build\agent\Release -User cgplayer
.\prepare-golden.ps1 -Profile 1080p60 -CreateUser -SkipSysprep
```

4. 在显示设置 / NVIDIA 控制面板锁定分辨率与刷新率，关闭 HDR 与动态刷新率。

### 3.3 自检 + sysprep（客户机）

```powershell
# 1) 只读自检：不写注册表、不建用户、不装 agent、不清理、不 sysprep
.\prepare-golden.ps1 -CheckOnly

# 2) 全绿后 generalize（会关机；必须 -Confirm）
.\prepare-golden.ps1 -Sysprep -Confirm
```

检查清单（`-CheckOnly` 与 `-Sysprep` 前都会跑，失败项会拦住 sysprep）：

| 检查项 | 通过标准 | 不通过的后果 |
|---|---|---|
| GPU 适配器 | 设备管理器出现 NVIDIA 卡且状态 OK | 会话里没有 GPU，编码/采集全废 |
| GPU-P DLL | `nvapi64.dll`、`nvcuda.dll`、`nvEncodeAPI64.dll`、`nvml.dll` 齐全 | 花屏、D3D 设备丢失、NVENC 初始化失败 |
| nvidia-smi | 客户机里能读到 driver_version，且与宿主机同版本 | 版本漂移，必须重跑 `-DriverCopyOnly` |
| cg-agent | `C:\cg\agent\cg-agent.exe` + 计划任务 `CgAgent` | 池分配后起不了 agent，只能手工救 |
| guest 重置脚本 | `C:\cg\reset-session.ps1` 存在 | 软重置不可用，每局退化为硬重置 |
| 分辨率 | 当前分辨率 = 档位（1080p60/2k60/4k144），刷新率锁定 | 串流画面模糊/低帧，需重做镜像 |
| HDR / 动态刷新率 | 已关闭 | 采集在 8bit/10bit 间跳变，颜色异常 |
| 挂起的重启 | 无 Windows Update/CBS/PendingFileRename 标记 | sysprep 失败或半装状态固化进镜像 |
| 更新服务 | 补丁已装完（`wuauserv` 运行中会告警） | 镜像里留着未完成更新，首次开机卡配置 |
| 游戏账户 | 本地账号（默认 `cgplayer`）存在 | agent 登录任务无法运行 |
| 自动登录 | 未启用（推荐 node-agent 拉起），或已知会被 sysprep 清掉 | 明文密码留在注册表 / 发布后登录失败 |
| sysprep 历史 | `GeneralizationState` 未到 3 次上限 | 同一镜像 generalize 超过 3 次会失败 |

sysprep 之后系统关机，这台 VM 就是模板；**模板 VM 不要再开机**（再开机会走 OOBE，把模板状态破坏掉）。

### 3.4 导出只读 L0（宿主机）

```powershell
cd cloudgame\host-windows\gpu-p
.\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -Version 2026.12.13
```

脚本做的事：

1. 要求模板 VM 已关机（状态不是 Off 时需 `-Confirm` 才会 `Stop-VM -Force`）；
2. 只读挂载系统盘预检：找不到已安装的 Windows 直接失败；没有 sysprep 成功标记只告警（`-SkipPrecheck` 可跳过）；
3. 复制为 `<ImagesRoot>\<ImageID>\system.vhdx`，校验大小，可选 `-VerifyCopy` 比对源盘/目标盘 SHA-256；
4. 置只读（文件属性 + `Set-VHD -ReadOnly`）并计算 SHA-256；
5. 写 `meta.json`；
6. 可选 `-CreateGameLayer <GameID>` 建 L1。

覆盖已存在的 `system.vhdx` 属破坏性操作，必须 `-Confirm`：旧的 L1 差分链会全部失效，脚本会列出受影响的 L1 名字但不自动删除。

`meta.json` 示例（字段稳定，排障与发布记录都用它）：

```json
{
  "schemaVersion": 1,
  "kind": "L0",
  "imageId": "win11-base",
  "version": "2026.12.13",
  "vmName": "CG-GOLDEN-01",
  "systemVhd": "system.vhdx",
  "sizeBytes": 42949672960,
  "sha256": "3f2a...c9",
  "sha256Algorithm": "SHA-256",
  "readOnly": true,
  "driver": { "nvidiaVersion": "552.22", "source": "host-nvidia-smi" },
  "guest": { "windowsInstalled": true, "sysprepTagFound": true, "readOnlyMountPrecheck": true },
  "games": [],
  "createdAt": "2026-12-13T17:30:00.0000000+08:00",
  "createdBy": "CG-HOST\\cgadmin",
  "exportedBy": "Export-GoldenImage.ps1"
}
```

| 字段 | 用途 |
|---|---|
| `imageId` / `version` | 与 `ImagesRoot` 目录、控制面 image 记录对齐；换驱动/补丁就换版本 |
| `driver.nvidiaVersion` | GPU-P 要求客户机与宿主机同版本；升级宿主机驱动后据此判断哪些镜像要重发 |
| `sha256` / `sizeBytes` | 节点间分发时校验完整性；怀疑镜像损坏先对 hash |
| `guest.sysprepTagFound` | 记录导出时是否检到 sysprep 成功标记；false 说明镜像可能没 generalize |
| `games` | 该镜像下已有的 L1 清单（gameId/file/大小/时间） |
| `createdAt` / `createdBy` | 发布审计 |

### 3.5 建 L1 游戏层

```powershell
# 只建空差分盘，父盘指向刚导出的 system.vhdx（已存在同名 L1 时需 -Confirm）
.\Export-GoldenImage.ps1 -VMName CG-GOLDEN-01 -ImageID win11-base -CreateGameLayer default
```

L1 建出来是空盘，游戏要挂到构建 VM 里装，装完再固化：

```powershell
$vhd = 'C:\cg\images\win11-base\games\default.vhdx'
$item = Get-Item -LiteralPath $vhd -Force; $item.IsReadOnly = $false   # 先取消只读
Add-VMHardDiskDrive -VMName CG-BUILD-01 -Path $vhd                     # 关机状态下挂到构建 VM
# 进客户机装游戏/平台/反作弊 -> 关机 -> 重新置只读
$item = Get-Item -LiteralPath $vhd -Force; $item.IsReadOnly = $true
```

约束：

- L1 只读、父盘固定为同目录 `system.vhdx`；**换 L0 必须重建全部 L1**，不要原地覆盖。
- 不要用 `-CreateGameLayer` 覆盖已装好游戏的 L1（会清空）；重建是显式的 `-Confirm` 操作。
- 一台构建 VM 可以同时挂 L0（只读）与 L1（可写）来装游戏；装完把 L1 置回只读。

### 3.6 池引用（node-agent）

```yaml
# etc/node-agent.yaml
ImageID: win11-base          # -> C:\cg\images\win11-base\system.vhdx
GameID: default              # -> C:\cg\images\win11-base\games\default.vhdx
AutoCreateGameDisk: false    # L1 已由流水线生成，别再自动建空盘
Pools:
  - ImageID: win11-base
    GameID: default
    PrewarmCount: 2
```

重启 node-agent（或 `POST /api/pool/replenish`）后，`GET /api/pool` 应看到 `ready` 增长；
`GET /api/vms` 里实例的 `diffPath` 应该是 `sessions\<vm>\disk.vhdx`，父盘是 `games\<gameId>.vhdx`。

### 3.7 常见错误

| 现象 | 原因 | 处理 |
|---|---|---|
| 导出报“系统盘是差分盘” | 模板 VM 的系统盘本身就是某个 L1 | 先合并为独立盘（或从 L0 复制一份独立盘）再导出 |
| 导出报“没有已安装的 Windows” | 选错磁盘 / 系统还没装完 | 确认 `-SourceVhdPath`，或先在客户机装完系统 |
| 导出报“找不到 sysprep 成功标记” | 没跑 sysprep，或 sysprep 失败 | 看 `C:\Windows\System32\Sysprep\Panther\setuperr.log`，修好后重跑 |
| 复制后大小不一致 | 目标盘空间不足 / 复制被中断 | 清理空间重跑；`-VerifyCopy` 可确认内容一致 |
| L1 挂不上 / 报父盘错误 | L0 被覆盖过，或 L1 复制时漏了父盘 | 重建 L1（`-CreateGameLayer ... -Confirm`） |
| `-DriverCopyOnly` 报文件占用 | L0/L1 还是只读，或 VM 没关机 | 取消只读、关机后重跑 |
| 池里实例起不来 | sysprep 后首次开机停在 OOBE，或心跳没起来 | 手工开一台模板副本走完 OOBE 验证，再检查集成服务 |

## 4. 用完怎么回收（不重装系统）

正常结束**不重装、不重置 Windows**，只处理“会话层”：

1. 停游戏/平台进程，回收会话（agent 退出）。
2. 删除本次会话的差分盘（L2）——1–3 秒，效果等于“回到刚装好的状态”。
3. VM 关机回池，或直接销毁由预热池补位。
4. 下一局：新建差分盘 + 分配预热实例，首帧 <5s。

| 回收策略 | 操作 | 耗时 | 适用 |
|---|---|---|---|
| 差分盘回滚 | 删 L2、保留 VM | 1–3s | 默认，所有会话 |
| 会话内重置 | 不重启，杀进程 + 清临时目录 + 还原注册表/用户配置 | <1s | 连续复用、轻量游戏 |
| 销毁重建 | 删 VM，预热池补新实例 | 3–10s（池命中） | 异常、换镜像 |

Windows 自带的“重置此电脑/重装”是分钟级，只能用于换镜像版本或系统损坏，**不能每局做**。
“重装”只发生在：镜像版本升级、驱动更新、系统损坏、批量换游戏层。

## 5. 快速启动的真实来源

| 方式 | 到桌面/首帧 | 说明 |
|---|---|---|
| 冷启动 VM | 25–40s | 兜底，不用于高峰 |
| 预热池（已启动、未分配） | <5s | 云游戏“秒开”的关键 |
| 差分盘克隆 | 1–3s | 只创建子盘，不复制系统 |
| 休眠/快速启动（裸机） | 10–20s | 需固定硬件与驱动 |
| 无盘 PXE（网吧） | 20–30s | 重启即还原 |

预热池水位：按游戏/画质分组，保留 5–10% 空闲实例；命中直接分配，未命中再冷启动。

## 6. Windows“重装”怎么做（只在换镜像/修系统时）

### GPU-P VM（推荐）
1. 关机模板 VM，导出/复制黄金 VHDX（L0+L1）：`Export-GoldenImage.ps1` 见第 3.4、3.5 节。
2. 新会话：`New-VHD -Differencing -ParentPath <golden>.vhdx`，挂到新 VM。
3. 结束：删差分盘；异常：重建差分盘 = 重装完成。
4. 注意：**GPU-P 不支持 Hyper-V 检查点/快照/热迁移**，不要用 checkpoint 做快速恢复。

### 裸机（存量 PC）
- 无盘：PXE/iSCSI 启动，母盘在服务器；换镜像 = 换母盘，重启生效。
- 本地盘 + VHDX 原生启动：父盘只读，差分盘可写；启动项切差分盘。
- 还原卡/Deep Freeze：重启还原，适合单机，不适合集中管理。
- 批量重装：WDS/MDT/SCCM 下发 WIM/FFU；同型号用 FFU，异构机型必须做驱动库 + sysprep。

### 授权（必须提前确认）
- 只有批量授权（VL）允许重新镜像；OEM 预装系统只能用原厂恢复介质。
- 多用户托管需要 Windows Server + RDS CAL，或每 VM 独立 Windows 授权。
- 激活：KMS/ADBA；镜像里不要封装 MAK。

## 7. PC Farm 管理面需要什么

| 模块 | 能力 |
|---|---|
| 资产 | 机器/VM、硬件指纹、GPU、磁盘、IP、门店/区域、在线状态 |
| 镜像 | 版本、父盘、驱动包、发布/回滚、局域网分发（组播/P2P） |
| 部署 | 批量重装任务、PXE 引导、差分盘重建、预热池水位 |
| 运行 | 心跳、CPU/GPU/温度/磁盘、会话数、异常重启、WOL/IPMI 开关机 |
| 远程 | 串流接管、远程命令、日志采集、截图 |
| 计费/合规 | 会话计费、Windows/游戏授权、实名与防沉迷 |

## 8. 落地顺序（第 4 步）

1. `node-agent`（Windows 服务）：注册、心跳、上报容量；创建/销毁差分盘与 VM；执行重装任务。
2. 控制面：images / deploy_tasks 表 + API；管理后台加“镜像管理、批量重装、预热池”。
3. 镜像流水线：母盘制作（sysprep + 驱动注入 + agent 预装）、版本发布、节点分发。
4. 预热池：按游戏/画质预启动，命中直接分配。

验收：
- 单机 3 分钟内完成一次“重装”（换差分盘）并回到可玩桌面；
- 预热池命中首帧 <5s；
- 10 台批量重装成功率 100%，失败任务可重试、可回滚。

## 9. 与现有代码的衔接

- [`host-windows/gpu-p/New-GoldenVm.ps1`](../host-windows/gpu-p/New-GoldenVm.ps1)：建模板 VM（Gen2/固定内存/可选 GPU-P/ISO 光驱/空白系统盘），不自动装系统。
- [`host-windows/gpu-p/Export-GoldenImage.ps1`](../host-windows/gpu-p/Export-GoldenImage.ps1)：导出只读 L0、写 `meta.json`、可选 `-CreateGameLayer` 建 L1。
- [`guest/prepare-golden.ps1`](../guest/prepare-golden.ps1)：客户机内准备 + `-CheckOnly` 自检 + `-Sysprep`。
- [`host-windows/gpu-p/New-GameVm.ps1`](../host-windows/gpu-p/New-GameVm.ps1)：会话用 GPU-P VM 与 `-DriverCopyOnly` 驱动复制，后续被 node-agent 调用。
- `node-agent`：按 `Pools` 的 `(ImageID, GameID)` 建预热池；`AutoCreateGameDisk` 生产环境应关闭，由流水线提供 L1。
- `control` 增加 images/deploy_tasks；`admin-web` 增加镜像与部署页。
- agent 的启动参数里带会话 id 与令牌，由 node-agent 拉起，不再手工执行。
