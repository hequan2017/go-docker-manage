# Windows 宿主机准备手册（单实例 → 多开）

> 目标：一台带 NVIDIA NVENC 的 Windows 机器，30 秒内进入可玩桌面，1080p60 采集编码不吃满 CPU。
> 本手册只覆盖 Windows 路线，不涉及 Ubuntu / KVM / vfio。

## 1. 三条多开路线（先单开，再选路线）

| 路线 | 隔离方式 | 适用 | 限制 |
|---|---|---|---|
| A. 本机会话 | 一个交互用户会话 | 单实例验证、云网吧单座 | 同时只能一个用户操作控制台；切会话会黑屏 |
| B. RDS 会话主机 | 每个玩家一个 RDP 会话 | Windows Server + RDS CAL | 客户端 Windows 不允许商业多用户托管 |
| C. Hyper-V + GPU-P | 每个玩家一台 Windows VM | 正式多开、云游戏节点 | 需 Win11 Pro/Ent 或 Server；不支持快照/热迁移；驱动 DLL 要同步进 VM |

第 2 步单实例验证走 A；需要两人同时验证时走 C 的两台 VM（同一张卡做 GPU-P 分区）。

## 2. 硬件与系统

- GPU：NVIDIA RTX 20 系及以上（NVENC），显存 ≥ 12GB；消费级卡正式运营前确认数据中心授权。
- CPU：≥ 8 核 16 线程，开启 VT-x/SVM；内存 ≥ 32GB（多开按每路 8–12GB 预留）。
- 存储：NVMe，游戏盘与系统盘分开；每路会话盘建议独立。
- 显示：HDMI 假负载（Dummy Plug）或虚拟显示器驱动，否则无头机器可能没有可用输出。
- 系统：Windows 11 Pro/Enterprise 23H2+，或 Windows Server 2022；关闭“快速启动”。
- 网络：管理口与串流口分开更好；至少千兆，推荐 2.5G/万兆。

## 3. 宿主机步骤（对应 host-windows 脚本）

1. `preflight.ps1`：检查系统版本、GPU、驱动、NVENC、显示器、Hyper-V、电源计划。
2. `configure-host.ps1`：高性能电源、关闭休眠/快速启动、关闭游戏栏与 Game DVR、
   关闭全屏优化、固定分辨率与刷新率、延迟 Windows 更新重启、开启长路径。
3. 安装游戏与 launcher，逐个游戏验证：无边框窗口、1080p60、独占全屏是否可切。
4. `validate.ps1`：输出可交付检查表（GPU/编码器/会话/分辨率/网络）。
5. 多开时执行 `gpu-p/New-GameVm.ps1` 创建带 GPU 分区的 VM，并在 VM 内重复 2–4 步。
6. 母盘（模板 VM → 只读 L0 → L1）：`gpu-p/New-GoldenVm.ps1` 建模板，客户机内 `guest/prepare-golden.ps1 -CheckOnly`
   自检并 `-Sysprep`，宿主机 `gpu-p/Export-GoldenImage.ps1` 导出；完整流程见 [pc-farm.md](pc-farm.md) 第 3 节。

## 4. Windows 客户机 / 会话内清单

- 安装 NVIDIA 驱动（GPU-P VM 由宿主机驱动 DLL 提供，版本必须与宿主机一致）。
- 安装 virtio/QXL 之外的 Hyper-V 集成服务（网络、心跳、时间同步）。
- 关闭 Windows 自动更新重启、休眠、屏保、锁屏超时。
- 关闭 Game Bar、Game DVR、Xbox 录制；关闭“全屏优化”。
- 设置固定分辨率/刷新率（如 1920×1080@60），关闭 HDR 以免采集格式变化。
- 安装目标游戏，登录一次完成首启更新；之后用只读盘/快照思路做模板。
- 关掉“专注助手”和所有弹窗；输入法切英文。

## 5. 验收

- 冷启动到桌面 ≤ 30 秒（本机）；GPU-P VM ≤ 45 秒。
- `nvidia-smi` 能看到编码会话；任务管理器 GPU 的 Video Encode 有占用。
- 目标游戏 1080p60 稳定，采集帧率 ≥ 58fps。
- agent 日志中 capture/encode 耗时：采集 < 6ms，编码 < 12ms。

## 6. 已知坑

- **独占全屏采不到**：DXGI Desktop Duplication 只能采桌面合成后的画面，游戏需改无边框窗口。
- **无显示器无画面**：必须插假负载或装虚拟显示器驱动，否则输出可能被禁用。
- **NVENC 并发会话数**：消费级驱动历史上限 2–3 路，新驱动提升到 8 路，但仍需实测；专业卡按 license。
- **反作弊**：部分游戏拒绝 SendInput/虚拟机，输入层要可替换（SendInput → 虚拟 HID → 驱动级）。
- **GPU-P 不能快照/热迁移**：预热池只能靠“关机模板 + 快速克隆”，不能靠 checkpoint。
- **Windows 授权**：多用户托管、RDS、VM 内 Windows 都要单独确认授权。

## 7. 宿主机脚本清单（`host-windows/`）

脚本与本文第 3 节的步骤一一对应，全部 PowerShell 5.1 兼容（UTF-8 with BOM），
详细参数与风险见 [`host-windows/README.md`](../host-windows/README.md)。

| 脚本 | 对应步骤 | 作用 | 管理员 | 改系统 |
|---|---|---|---|---|
| `preflight.ps1` | 第 3 节第 1 步 | 只读预检：系统/CPU/内存/磁盘/GPU/驱动/显示模式/PCIe/Hyper-V/电源/NVENC/网卡/巨帧/QoS/更新策略，输出 PASS/WARN/FAIL 与修复建议 | 否 | 否 |
| `configure-host.ps1` | 第 3 节第 2 步 | 幂等调优，支持 `-DryRun`；每步打印「已设置 / 已存在 / 跳过 / 失败」 | 是 | 是 |
| `validate.ps1` | 第 3 节第 4 步 | 交付验收：可执行文件、8443 端口、编码会话、显示模式、PCIe、网卡、电源、GPU-P/DDA，输出 JSON + 表格，退出码 0/1 | 否（VM 检查需提权） | 否 |
| `gpu-p/New-GameVm.ps1` | 第 3 节第 5 步 | 建 GPU-P 分区 VM 或 DDA 独占 VM，复制宿主机 NVIDIA 驱动；破坏性操作需 `-Confirm` | 是 | 是 |
| `gpu-p/Remove-GameVm.ps1` | 收尾 | 先关机再摘 GPU 分区/DDA 设备后删 VM，默认保留 VHDX | 是 | 是 |
| `gpu-p/New-GoldenVm.ps1` | 母盘第 1 步（[pc-farm.md](pc-farm.md) 第 3 节） | 建黄金镜像模板 VM：Gen2、固定内存、可选 GPU-P、挂 Windows ISO、空白系统盘；不自动装系统 | 是 | 是 |
| `gpu-p/Export-GoldenImage.ps1` | 母盘第 4–5 步 | 导出只读 L0（复制 + 只读 + SHA-256 + `meta.json`），可选 `-CreateGameLayer` 建 L1；覆盖类操作需 `-Confirm` | 是 | 是 |

执行顺序（首次部署）：

```powershell
cd cloudgame\host-windows
powershell -ExecutionPolicy Bypass -File .\preflight.ps1 -Profile 1080p60
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -DryRun      # 先看清单
powershell -ExecutionPolicy Bypass -File .\configure-host.ps1 -TuneNetwork  # 正式执行
# 装游戏与 agent 后
powershell -ExecutionPolicy Bypass -File .\validate.ps1 -Profile 1080p60
```

约定：预检/验收脚本的 FAIL 必须在进入下一步前清零；`configure-host.ps1` 可反复执行，
不会重复改配置。

## 8. 交付档位：1080p60 / 2K60 / 4K144

| 档位 | 分辨率@刷新率 | 目标码率 | 网卡下限 | 采集回读（NV12，GPU→CPU） | PCIe 建议 |
|---|---|---|---|---|---|
| 1080p60 | 1920x1080@60 | 15 Mbps | 1 Gbps | 约 0.19 GB/s | Gen3 x8 以上 |
| 2k60 | 2560x1440@60 | 20-25 Mbps | 1 Gbps | 约 0.33 GB/s | Gen3 x16 |
| 4k144 | 3840x2160@144 | 60-100 Mbps | 2.5 Gbps（推荐 10G） | 约 1.79 GB/s | Gen4 x16 |

回读带宽按 `宽 × 高 × 1.5 字节（NV12）× 帧率` 估算；当前 agent 采集后有一次 GPU→CPU 拷贝，
所以 4K144 档位对 PCIe 链路非常敏感。后续改成 D3D11 纹理直送 NVENC 后这一项才会消失。

4K144 / 2K60 的额外校验项（`preflight.ps1` / `validate.ps1` 已内置）：

1. **显示模式**：分辨率与刷新率必须精确匹配档位。刷新率通常在 NVIDIA 控制面板 > 更改分辨率
   里锁定；「设置 > 系统 > 显示 > 高级显示」确认没有开启动态刷新率（DRR）。
2. **HDR 关闭**：HDR 会让采集在 8bit/10bit 之间跳变，4K144 下尤其容易出现格式协商失败。
3. **NVENC 并发会话**：`nvidia-smi --query-gpu=encoder.stats.sessionCount --format=csv`
   看当前路数；上限由驱动 license 与芯片编码器数量决定，消费级新驱动约 8 路 1080p60，
   4K144 单路已接近单卡吞吐上限，多开必须按实测折算。
4. **PCIe 链路**：`nvidia-smi --query-gpu=pcie.link.gen.current,pcie.link.width.current`。
   空闲时可能降到 Gen1 x16（省电），要在有编码负载时复测；4K144 要求 Gen4 x16 级别。
5. **网卡带宽**：4K144 单路 60-100Mbps，看似 1G 够用，但突发、多路与 TCP 重传会放大占用，
   边缘节点按「路数 × 码率 × 3」预留。

## 9. GPU 直通：GPU-P 与 DDA

| 维度 | GPU-P | DDA |
|---|---|---|
| 隔离 | 一张卡分多个分区，多 VM 共享 | 整卡独占一台 VM |
| 宿主系统 | Windows 11 Pro/Ent、Server 2022 | 仅 Windows Server 2016+ |
| 显卡 | RTX 20 系及以上（含消费级） | 仅专业卡/数据中心卡 |
| 消费级 GeForce | 支持 | **不支持**（脚本直接报错） |
| 客户机驱动 | 复制宿主机驱动 DLL，版本必须一致 | 客户机自行安装匹配驱动 |
| 检查点/热迁移 | 不支持 | 不支持 |

要点：

- 消费级 GeForce **只能 GPU-P**，DDA 在驱动层就不允许。
- GPU-P 客户机不要装官方驱动包；宿主机升级驱动后必须重跑
  `New-GameVm.ps1 -VMName <名称> -DriverCopyOnly`。
- 分区参数固定为 `GuestControlledCacheTypes=1`、`LowMMIO=1GB`、`HighMMIO=32GB`，
  4K 与大显存场景不要调小。
- 两条路线都不支持检查点与热迁移，预热池只能靠「关机模板 + 复制 VHDX + 补驱动」。
- DDA 会卸载宿主机上的整张卡，属破坏性操作，必须 `-Confirm`，并提前准备好远程管理通道。

细节与排错见 [`host-windows/gpu-p/README.md`](../host-windows/gpu-p/README.md)。

## 10. 网络调优与边缘节点部署清单

### 10.1 宿主机网卡调优

`configure-host.ps1 -TuneNetwork` 会处理：

| 项 | 目标 | 原因 |
|---|---|---|
| 网卡节能 | 关闭「允许计算机关闭此设备」 | 省电会导致唤醒延迟与丢包 |
| 中断节流（Interrupt Moderation） | Disabled | 降低小包突发时的抖动 |
| RSS | 开启 | 多核分担收包，降低单核软中断 |
| 巨帧（可选） | 9014，仅全链路一致时 | 串流 UDP 包 ≤1200 字节，非必需 |
| QoS | 串流 UDP 打 DSCP 46（EF） | 拥塞时优先转发（需交换机信任） |

注意：

- 巨帧必须网卡、交换机、对端 MTU 全一致，混合 MTU 会丢大包，反而更差。
- DSCP 标记只在本机出方向生效，公网通常被清零；只有自建边缘、专线或可信交换机才有意义。
- 网卡高级属性修改后需要重启网卡或重启系统才生效。

### 10.2 边缘节点部署清单

| 项 | 要求 | 说明 |
|---|---|---|
| 选址 | 到目标用户 RTT ≤ 30ms（理想 ≤ 15ms） | 就近接入是云游戏体验的第一要素，比堆硬件更重要 |
| 上联带宽 | 并发路数 × 码率 × 3 的冗余 | 20 路 1080p60@15Mbps ≈ 300Mbps 有效，按 ≥ 1Gbps 上联规划 |
| 链路类型 | 多线 BGP 或专线；避免家用宽带 | 家用宽带上行小、抖动大、NAT 复杂 |
| 公网入口 | TCP 8443（信令）+ UDP 端口段（媒体） | 防火墙/NAT 要放通整段 UDP；端口段与 agent 配置一致 |
| 交换机 | 万兆上联、支持 DSCP 信任与队列 | 否则 QoS 打标没有意义 |
| MTU | 全链路一致（默认 1500 最稳） | 要开巨帧就必须端到端统一 |
| 时间同步 | NTP 正常 | 令牌过期、日志对齐都依赖时钟 |
| 监控 | 丢包率、RTT、编码会话数、GPU 温度/功耗 | 与 `validate.ps1` 的检查项对齐，接入现有监控 |
| 带外管理 | IPMI/BMC 或独立管理网 | DDA/GPU 驱动故障时控制台可能黑屏 |
| 灰度与回滚 | 一次只变更一个节点池 | 驱动升级、电源策略变更都要可回滚 |

带宽估算参考：

| 档位 | 单路码率 | 20 路有效 | 建议上联 |
|---|---|---|---|
| 1080p60 | 15 Mbps | 300 Mbps | 1 Gbps |
| 2k60 | 25 Mbps | 500 Mbps | 1-2.5 Gbps |
| 4k144 | 80 Mbps | 1.6 Gbps | 10 Gbps |

## 11. 弱网测试入口

Windows 上没有 `tc`/`netem`，用 clumsy（WinDivert）或 NetLimiter 造弱网，
预设覆盖 RTT 30/60/100ms、丢包 1%/3%/5%、抖动 10ms、限速 20Mbps，
配合 agent/player 的 `stats` 字段判断退化点。详见
[`host-windows/netem/README.md`](../host-windows/netem/README.md)。

## 12. 授权与合规

- **客户端 Windows 不允许商业多用户托管**：Windows 11 Pro/Enterprise 的许可只覆盖单用户
  交互使用。把一台客户端 Windows 切成多个付费用户同时串流，属于违反许可的行为。
- 正式多开只有两条合规路线：
  1. **Windows Server + RDS**：每个并发用户需要 RDS CAL，Windows Server 需要相应授权；
  2. **Windows Server / 专业版 + GPU-P VM**：每台 VM 里的 Windows 单独授权。
- GPU-P/DDA VM 用同一份 VHDX 复制出来的每一台都算一台独立安装，需要独立授权。
- NVIDIA：消费级 GeForce 的商用/数据中心使用受 EULA 限制，正式运营前确认
  NVIDIA 的授权口径（vGPU / RTX vWS 等）。
- 项目里所有脚本只做技术配置，不改变上述授权义务。

## 13. 下一步

- 会话管理器（服务）：创建/登录用户会话、拉起 agent、会话结束清理。
- 预热池：预启动 VM/会话，缩短首帧时间。
- 节点 agent 与控制面：容量上报、调度、计费。
