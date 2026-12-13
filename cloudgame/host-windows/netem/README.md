# Windows 弱网模拟（netem 的 Windows 替代）

**Windows 没有 `tc` / `netem`**，也没有等价的内核 qdisc。本文只给 Windows 上真实可用的方案，
不提供（也不伪造）tc 脚本；如果你在 Linux 网关上做整形，那是另一套东西，不在本目录范围。

弱网属于第 3 步「测量与弱网」的输入条件：先用它把链路变差，再用 agent/player 的 `stats`
字段判断协议与编码在什么条件下开始退化。

## 1. 方案对比

| 方案 | 延迟 | 抖动 | 丢包 | 限速 | 依赖 | 适用 |
|---|---|---|---|---|---|---|
| **clumsy**（推荐） | 固定值 | 无原生抖动 | 支持 | 支持（KB/s） | WinDivert 驱动、管理员 | 快速造弱网、单机验证 |
| NetLimiter 4 | 支持 | 支持 | 部分版本 | 支持 | 商业软件 | 需要真实抖动分布 |
| WANem | 支持 | 支持 | 支持 | 支持 | 一台 Linux 虚拟机做网桥 | 需要接近真实的链路模型 |
| 交换机 / 路由器 QoS | 不支持 | 不支持 | 不支持 | 支持 | 网络设备权限 | 只压带宽，不加延迟 |
| Windows QoS 策略 | 不支持 | 不支持 | 不支持 | 支持（内核级） | 管理员 | 稳定限速，不干扰驱动 |

clumsy 的定位是「够用、快、可热切换」，不是精确的链路仿真器。抖动要用 NetLimiter 或 WANem。

## 2. clumsy 使用步骤

1. 从官方仓库下载 clumsy（0.2 或 0.3），**以管理员身份**运行；它会加载 WinDivert 驱动。
2. 在 `Filter` 里限定只影响串流流量，避免把整机网络搞坏：
   - 按进程：勾选 `cloudgame-agent.exe` / `cloudgame-player.exe`；
   - 或按端口：`udp and port 50000-50100`（端口以 `stream-info.udpPort` 实际值为准），
     需要同时影响输入时再加 `tcp and port 8443`。
3. 勾选需要的功能并填参数：`Lag`（ms）、`Drop`（%）、`Throttle`（KB/s）。
4. 点 `Start` 生效，`Stop` 立即恢复；测试期间保持窗口打开。

注意单位：clumsy 的 Throttle 是 **KB/s**，20 Mbps ≈ 2500 KB/s（20 × 1000 ÷ 8）。
不同版本 UI 文案略有差异，填完用一次大文件传输或 `stats.bitrateKbps` 反查确认。

## 3. 预设表

RTT 是往返时延；clumsy 的 Lag 是**单程**延迟，所以单程 = RTT / 2。
只在链路一端加延迟，两端都加会翻倍。

| 预设 | 目的 | clumsy 配置 | 预期观感 |
|---|---|---|---|
| P0 基线 | 对照组 | 全关 | 局域网 1080p60 无卡顿 |
| P1 RTT 30ms | 同城接入 | Lag 15ms | 轻微操作延迟 |
| P2 RTT 60ms | 跨城接入 | Lag 30ms | 可感知延迟，画面仍流畅 |
| P3 RTT 100ms | 远距离/弱网 | Lag 50ms | 操作明显滞后，适合验证预测与缓冲 |
| P4 丢包 1% | 轻微拥塞 | Drop 1% | 偶发花屏，1 秒内恢复 |
| P5 丢包 3% | 中等拥塞 | Drop 3% | 周期性 keyframe 请求，码率波动 |
| P6 丢包 5% | 严重拥塞 | Drop 5% | 持续花屏/卡顿，用于观察降级行为 |
| P7 抖动 10ms | 抖动场景 | 见 3.1 | 解码队列波动，帧间隔不均 |
| P8 限速 20Mbps | 带宽受限 | Throttle 2500 KB/s | 码率被压到目标值以下，编码器降档 |
| P9 组合 | 真实弱网 | Lag 30ms + Drop 3% + Throttle 2500 KB/s | 跨城 + 拥塞 + 带宽受限 |

推荐测试矩阵（每组 5 分钟，记录 `stats`）：

| 组 | 延迟 | 丢包 | 限速 |
|---|---|---|---|
| 1 | 基线 | 0 | 不限 |
| 2 | 15ms | 0 | 不限 |
| 3 | 15ms | 1% | 不限 |
| 4 | 30ms | 3% | 不限 |
| 5 | 50ms | 5% | 不限 |
| 6 | 30ms | 3% | 2500 KB/s |
| 7 | 50ms | 1% | 2500 KB/s |

### 3.1 抖动（10ms）怎么近似

clumsy 的 Lag 是固定值，没有 jitter 参数。三种可行做法：

1. **两档交替**：准备 Lag 25ms 与 Lag 35ms 两个配置，手工每 30 秒切换一次（粗粒度，够看趋势）；
2. **NetLimiter**：直接给进程设 `延迟 + 抖动`，最接近真实；
3. **WANem**：在虚拟机里配 delay 30ms jitter 10ms，播放端网关指向它。

不要用「把 Lag 调大」冒充抖动——那只是加了固定延迟，测不出队列抖动的影响。

## 4. 配合第 3 步测试

1. 起 signaling（8443）→ 宿主机 agent（游戏会话内）→ 播放端 player，先跑 P0 五分钟。
2. 打开 agent/player 的 `stats` 输出（协议见 [../../docs/protocol.md](../../docs/protocol.md)），
   重点字段：`rttMs`、`jitterMs`、`packetsLost`、`fps`、`bitrateKbps`、
   `captureMs`、`encodeMs`、`queueMs`、`decodeMs`。
3. 按矩阵逐组执行：每组开始前 `Start`，结束后 `Stop`；同一组内至少包含一次
   `request-keyframe` 触发的观察（丢包组会自然触发）。
4. 判定参考：
   - P4（1% 丢包）：帧率跌幅 < 2fps，花屏后在 1 秒内恢复，关键帧请求 ≤ 1 次/秒；
   - P5（3% 丢包）：允许周期性关键帧请求，但不出现持续黑屏或音频中断；
   - P6（5% 丢包）：允许明显降级，用来验证不会雪崩（码率能降下来、能自行恢复）；
   - P8（20Mbps）：实际码率收敛到 ≤ 20Mbps，编码器不报错，`queueMs` 不持续增长。
5. 区分「网络问题」与「编码问题」：只加丢包时 `encodeMs` 应基本不变；若它同步升高，
   问题在宿主机（电源计划、PCIe 链路、NVENC 会话抢占），回到 `preflight.ps1` 查。
6. 记录模板：

| 日期 | 节点 | 预设 | 丢包 | 平均 RTT | 抖动 | 卡顿次数 | 结论 |
|---|---|---|---|---|---|---|---|
|  |  | P4 | 1% |  |  |  |  |

## 5. 抓包与验证

- Windows 自带 `pktmon`：`pktmon start --capture --comp nics`，`pktmon stop` 后
  `pktmon etl2pcap` 转 pcap 用 Wireshark 看 UDP 序列与丢包。
- Wireshark 过滤：`udp.port == <udpPort>`，看 `frame_id` 是否跳号、分片是否齐全。
- clumsy 自身有丢包计数，可与 agent 的 `packetsLost` 对照。

## 6. 限速的替代做法（更稳）

不想让 clumsy 参与带宽时，用 Windows 自带 QoS 做内核级限速（只限速、不加延迟）：

```powershell
# 给 agent 进程限到 20Mbps（出方向）
New-NetQosPolicy -Name 'CloudGame-Throttle' -AppPathNameMatchCondition 'cloudgame-agent.exe' -ThrottleRateActionBitsPerSecond 20000000 -Confirm:$false
# 清理
Remove-NetQosPolicy -Name 'CloudGame-Throttle' -Confirm:$false
```

注意 `-ThrottleRateActionBitsPerSecond` 是**比特/秒**，20Mbps 填 20000000。

## 7. 清理与风险

1. clumsy 依赖 WinDivert 内核驱动：正常 `Stop` 后关闭；进程崩溃可能残留过滤器，
   表现为整机断网——重启即可恢复。
2. 部分杀毒软件/反作弊会拦截 WinDivert 加载；测试请在专用测试机，不要在生产宿主机常开。
3. 弱网配置会同时影响 agent 的心跳与 stats 上报，判断时先确认连接没断。
4. 测试结束必须确认 clumsy 已关闭（任务栏无图标、网络恢复正常），再发版或交付；
   建议把每次的预设参数截图存档，避免「复现不了」。
5. 本文不提供 tc 脚本：Windows 上没有 tc，任何声称在 Windows 上跑 `tc qdisc` 的方案都是错的。
