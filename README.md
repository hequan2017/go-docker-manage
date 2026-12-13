# 云游戏平台 · Windows GPU-P + WebRTC

[![CI](https://github.com/hequan2017/go-docker-manage/actions/workflows/ci.yml/badge.svg)](https://github.com/hequan2017/go-docker-manage/actions/workflows/ci.yml)

面向 PC 游戏的云游戏平台：Windows 节点上用 GPU-P 跑虚拟机，实例 agent 做 DXGI 采集 + NVENC 编码，
播放端通过 WebRTC 收流，控制面负责账号、游戏、会话、按分钟计费、镜像与部署任务。

本仓库同时保留原 **GPU 容器云**（app/、web/、deploy/），两套系统共用一个 Go module，见文末。

---

## 0. 设计目标

| 指标 | 目标 | 当前实现 |
|---|---|---|
| 池命中分配 | < 1s | 选池 + 状态落盘，不复制系统盘 |
| 池命中首帧 | < 5s | 预热 VM + 差分盘 + 自动 launch |
| 软重置 | < 3s | guest 内停进程/清临时目录/重启 agent，不重启 VM |
| 硬重置 | < 40s | 关机 → 删 L2 → 新建差分盘 → 开机 |
| 端到端时延 | 局域网 < 50ms，边缘 < 40ms | 1080p60 需 Windows 真机校准 |
| 并发密度 | 单机 8 路（按卡调整） | GPU-P 分区，受显存/NVENC 会话数限制 |

三条硬约束决定了架构：

1. **时延**：采集、编码、网络、解码、渲染必须压在 40ms 内，所以媒体不走中心云、不做服务端转码。
2. **成本**：不能每局装系统，所以用只读母盘 + 每局差分盘 + 预热池。
3. **隔离**：一个玩家一个 Windows 实例，所以用 GPU-P VM，而不是同机多用户会话。

---

## 1. 端到端原理

### 1.1 一次“开始游戏”发生了什么

~~~mermaid
sequenceDiagram
    autonumber
    participant C as 客户端
    participant CT as control :8090
    participant S as signaling :8443
    participant N as node-agent :8091
    participant V as GPU-P VM
    participant A as cg-agent

    C->>CT: POST /api/sessions {gameId, quality}
    CT->>CT: 校验余额/预授权 30min、选节点、建会话、签 agent/player 令牌
    CT->>N: POST /api/vms {sessionId, imageId, gameId}
    N->>N: 选预热 VM（池空则建 L2 差分盘并开机）
    N-->>CT: 200 vmName / 202 排队
    CT->>N: POST /api/vms/{vm}/launch {token, 分辨率, 码率}
    N->>V: PowerShell Direct 启动 cg-agent
    A->>S: WS hello(role=agent, sessionId)
    C->>S: WS hello(role=player, sessionId)
    S-->>A: peer-joined
    A->>S: offer (H.264)
    S-->>C: offer
    C->>S: answer + ice
    S-->>A: answer + ice
    A-->>C: WebRTC SRTP 媒体（视频/音频）
    C->>S: DataChannel 输入事件
    S-->>A: 输入事件（二进制帧）
    loop 每 10s
        C->>CT: heartbeat {rtt, fps, loss}
        CT-->>C: remainingSeconds / shouldStop
    end
    C->>CT: POST /api/sessions/{id}/stop
    CT->>N: release {reset:true}
    N->>V: 软重置，回池
~~~

关键点：

- **控制面不碰媒体**。它只做鉴权、调度、令牌、计费；SDP/ICE 与音视频都走 signaling/WebRTC。
- **令牌是本地签发的**。control 与 signaling 共享 secret（**pkg/streamtoken**），control 不依赖 signaling 在线。
- **agent 是 offerer**。player 只 answer；agent 在 peer-joined / ready.peerCount>=2 时发起协商。
- **输入走 DataChannel**。按键/滚轮用可靠通道，鼠标移动用不可靠通道；不再走 WS 文本。

### 1.2 时延预算（1080p60，同省边缘）

| 环节 | 预算 | 说明 |
|---|---|---|
| 桌面采集 + BGRA→NV12 | 3–5ms | DXGI Desktop Duplication；独占全屏采不到 |
| NVENC 编码 | 5–8ms | CBR、无 B 帧、zerolatency |
| 网络单程 | 5–10ms | 边缘节点到玩家 |
| 抖动缓冲 | 5–10ms | WebRTC jitter buffer |
| 解码 | 4–6ms | D3D11VA 硬解 |
| 渲染 | 2–3ms | flip-model，Present(0) |
| **合计** | **24–42ms** | 端到端 |

测量方法：agent/player 每帧打点上报 + **tools/latency-flash** 按键闪屏，240fps 手机拍屏校准。

---

## 2. 总体架构

![云游戏架构](cloudgame/docs/architecture.png)

可交互版本（hover 追踪 / Guided View / 导出）：[architecture.html](cloudgame/docs/architecture.html)

~~~mermaid
flowchart LR
  subgraph U[用户侧]
    Win[Windows 登录端]
    Mac[macOS 登录端]
    Web[Web 播放器]
    Admin[管理后台]
  end

  subgraph C[控制面]
    Control[control :8090]
    DB[(SQLite)]
  end

  subgraph N[Windows GPU-P 节点]
    NA[node-agent :8091]
    IMG[(镜像 L0/L1)]
    VM[GPU-P VM<br/>cg-agent + 游戏]
  end

  Sig[signaling :8443]

  Win -->|REST/JWT| Control
  Mac -->|REST/JWT| Control
  Admin -->|管理 API| Control
  Control --> DB
  Control -->|分配/拉起/释放| NA
  NA --> IMG
  NA -->|PowerShell Direct| VM
  Win -.->|WS/SDP/ICE| Sig
  Web -.->|WS/SDP/ICE| Sig
  VM -.->|WS/SDP/ICE| Sig
  VM ==WebRTC 媒体/输入==> Win
  VM ==WebRTC 媒体/输入==> Web
~~~

### 2.1 组件与端口

| 组件 | 技术 | 端口 | 职责 |
|---|---|---|---|
| control | Go + SQLite | 8090 | 账号、游戏、会话、计费、镜像/部署、/player/ 静态页 |
| signaling | Go + WebSocket | 8443 | 房间、令牌校验、SDP/ICE 中继、心跳 |
| node-agent | Go（Windows 服务） | 8091 | VM 池、差分盘、软/硬重置、launch、心跳 |
| cg-agent | C++17 | UDP 随机 | DXGI、NVENC、WASAPI、SendInput、WebRTC |
| cg-player | C++17 | UDP 随机 | WebRTC 收流、D3D11 渲染、Raw Input |
| 管理后台 | Vue3 + Element Plus | 5173/8181 | 9 个页面 |
| Web 播放器 | HTML/JS WebRTC | — | 浏览器/内嵌播放 |

### 2.2 三条数据流

| 流 | 路径 | 特点 |
|---|---|---|
| 控制流 | 客户端 → control → node-agent | 低频、可靠、JWT |
| 信令流 | 客户端/agent → signaling | 可靠、小消息、SDP/ICE/统计 |
| 媒体流 | agent → 客户端 | UDP/SRTP，不经过控制面 |

---

## 3. Windows 节点原理

### 3.1 为什么用 GPU-P，而不是直通/多用户

| 方案 | 隔离 | 密度 | 限制 |
|---|---|---|---|
| GPU-P 分区 | VM 级 | 单卡 2–8 路 | 需 Win11 Pro/Server；不支持快照/热迁移 |
| DDA 直通 | VM 级 | 一卡一 VM | 仅 Server + 专业卡；GeForce 不支持 |
| 本机会话 | 无 | 1 路 | 只能单实例，切会话黑屏 |
| RDS 会话 | 用户级 | 多路 | 需要 Server + CAL，游戏兼容性差 |

云游戏正式多开走 **GPU-P**：每个玩家一台 VM，显存/编码器按分区切分。

### 3.2 三层镜像与差分盘

~~~mermaid
flowchart LR
  L0[L0 system.vhdx<br/>Windows + 驱动 + 运行库 + cg-agent<br/>只读] --> L1[L1 games/game.vhdx<br/>游戏 + 平台客户端<br/>只读]
  L1 --> L2[L2 sessions/vm/disk.vhdx<br/>本局可写<br/>结束丢弃]
  L2 --> VM[VM 只挂叶子盘<br/>父链由 Hyper-V 解析]
~~~

- L0 装一次，所有 VM 共享；L1 按游戏一个；L2 每局一个。
- 分配只需 **New-VHD -Differencing**，1–3 秒，不复制系统。
- 结束删 L2，等价于“刚装好的状态”；不需要重装系统。
- 游戏更新发新 L1 目录，旧池 drain 后切换；不改父盘。

### 3.3 预热池状态机

~~~mermaid
stateDiagram-v2
  [*] --> creating
  creating --> ready: 开机 + Integration Services 心跳 OK
  ready --> allocated: 分配给会话
  allocated --> resetting: 释放
  resetting --> ready: 软重置成功
  resetting --> creating: 硬重置（删 L2 重建）
  creating --> failed: 超时/启动失败
  failed --> [*]: 销毁
~~~

- 每个 **（imageId, gameId）** 维护 **PrewarmCount** 台 ready（默认 2）。
- 补池每 2s 对账，同时最多建 2 台，避免开机风暴。
- 池空时分配返回 **202 + estimatedReadySeconds**，控制面轮询到 ready 后 launch。

### 3.4 软重置 vs 硬重置

| | 软重置 | 硬重置 |
|---|---|---|
| 操作 | 停游戏进程、清临时目录、复位分辨率、重启 cg-agent | 关机 → 删 L2 → New-VHD → 开机 → 等心跳 |
| 耗时 | < 3s | < 40s |
| 触发 | 每次释放 | 每 20 局、单局 >2h、软重置失败、镜像升级 |
| 前提 | guest 凭据 + PowerShell Direct | 无 |
| 实现 | **guest/reset-session.ps1**（需 -Confirm） | **vm-pool/Reset-SessionVm.ps1** |

### 3.5 agent 生命周期

1. control 分配 VM（200/202）→ 写 **vmName**。
2. control 调 **POST /api/vms/{vm}/launch**，node-agent 用 PowerShell Direct 启动 **C:\cg\agent\cg-agent.exe**。
3. launch 幂等：guest 内检测命令行 **--session**；force=true 先杀旧进程。
4. launch 失败 → 会话 failed、释放 VM、节点并发减一、HTTP 502。
5. 停止/超时/kill → 结算 → 异步 release {reset:true}。

---

## 4. 串流原理

### 4.1 采集：DXGI Desktop Duplication

- 取桌面合成后的 BGRA 纹理；**独占全屏采不到**，游戏需无边框窗口。
- 处理 **ACCESS_LOST**（锁屏/UAC/分辨率切换）与 **WAIT_TIMEOUT**。
- 有两条 NV12 路径：
  - CPU 路径：staging → Map → sws 转 NV12（当前默认，稳定）。
  - GPU 路径：ID3D11VideoProcessor 做 BGRA→NV12（**CG_ZERO_COPY=ON**，实验特性）。
- 光标合成仍是 TODO：游戏内光标通常自绘，桌面场景需补 PointerShape。

### 4.2 编码：NVENC

- FFmpeg **h264_nvenc**：CBR、无 B 帧、GOP=2×fps、preset p1、tune ull、zerolatency、delay 0。
- 输入 AV_PIX_FMT_NV12；输出 Annex-B；**pict_type=I** 强制 IDR。
- 分辨率变化 → 重建编码器（NVENC 不支持运行中改分辨率）。
- 码率档位：

| 档位 | 分辨率 | 帧率 | 目标码率 |
|---|---|---|---|
| 720p60 | 1280×720 | 60 | 8 Mbps |
| 1080p60 | 1920×1080 | 60 | 15 Mbps |
| 2k60 | 2560×1440 | 60 | 20 Mbps |
| 2k144 | 2560×1440 | 144 | 30 Mbps |
| 4k60 | 3840×2160 | 60 | 40 Mbps |
| 4k144 | 3840×2160 | 144 | 80 Mbps |

“全显卡”目标：D3D11 纹理 → CUDA 互操作 → NVENC，不经过 CPU。当前实现仍有一次回读，
**CG_ZERO_COPY** 是过渡形态；真正零拷贝需要 NVENC SDK + **cuGraphicsD3D11RegisterResource**（见路线图）。

### 4.3 传输：WebRTC（vRTC 思路）

- libwebrtc M120：**PeerConnection** + 自定义 **VideoEncoder**（内部 NVENC）+ 自定义 **VideoDecoderFactory**（FFmpeg）。
- 视频/音频走 **SRTP/RTP**；信令走 WebSocket；输入走 **DataChannel**。
- 自带能力：ICE、DTLS、NACK、PLI、jitter buffer、GCC 拥塞控制。
- agent 是 offerer；player answer；ICE candidate 双向 trickle。
- 断线：peer-left 关闭 PC 等新 offer；ICE failed 指数退避重建（1/2/4s，最多 3 次）。
- 裸 UDP 仅作回退（**--transport udp**）：16 字节大端头、1184 字节分片、200ms 重组超时。

### 4.4 音频

- WASAPI 默认渲染设备 **loopback** 采集，48kHz 立体声。
- WebRTC 路径：PCM 直接喂 AudioTrack，Opus 由 WebRTC 内建（64kbps）。
- UDP 回退：本地 Opus 编码 20ms 帧。
- 设备变化/失效自动重建，每 3s 重试；**--no-audio** 可关。

### 4.5 输入

- 22 字节 **InputEvent**：type/flags/code/x/y/wheel/seq，小端。
- 键盘用**扫描码**（MapVirtualKey + KEYEVENTF_SCANCODE），兼容 DirectInput 游戏。
- 鼠标绝对坐标归一化 0..65535（MOUSEEVENTF_ABSOLUTE|VIRTUALDESK）。
- 失焦/peer-left 释放所有按键，防粘键。
- 反作弊可能拦截 SendInput；输入层预留虚拟 HID 替换点。

### 4.6 自适应

- 当前：**SetTargetBitrate/SetTargetFps** 接口 + 档位表 + 带滞回的决策器。
- 目标：接 **transport-cc** 带宽估计 → **RtpSender::SetParameters** → 码率/帧率/分辨率联动。
- 降级顺序：码率 → 帧率 → 分辨率；每次切档强制 IDR。

---

## 5. 控制面原理

### 5.1 账号与令牌

- JWT HS256（uid/username/role/exp，7 天），每请求回查数据库，禁用/降级即时生效。
- 串流令牌：**base64url(payload).base64url(HMAC-SHA256(secret, seg))**，payload 为 **{sid, role, exp}**。
- control 与 signaling 共用 **pkg/streamtoken**，不存在两份实现。
- agent/player 令牌由 control 本地签发（默认 2h），player 可用 **/ticket** 续签。

### 5.2 调度

- 节点条件：**status=online** 且 **active_sessions < capacity**。
- 优先请求 region → 用户上次 region → 不限；再按负载比/并发/ID 排序。
- 占用用条件 UPDATE，失败重试 3 次，无候选返回 409。
- 启用 **NodeAgent** 后，分配成功才进入 running；launch 失败会回滚。

### 5.3 计费状态机

~~~mermaid
stateDiagram-v2
  [*] --> creating
  creating --> running: VM 就绪 + launch 成功
  creating --> failed: 分配/launch 失败（退款/释放）
  running --> closing: 用户 stop / 管理员 kill
  running --> arrears: 心跳扣费余额不足
  arrears --> closed: 立即强制结算
  closing --> closed: 按 ceil(秒/60) 结算
  running --> closed: 90s 无心跳自动结算
~~~

- 创建校验余额 ≥ 30 分钟费用；已预授权总额 + 本次 ≤ 余额。
- 心跳按整分钟增量扣费；单用户并发默认 2。
- 停止按 **ceil(usedSeconds/60)** 结算；终态幂等，节点并发只减一次。
- 心跳只写 **reported_active_sessions**，不覆盖 control 的 **active_sessions**。

### 5.4 镜像与部署任务

- Image：system/game 两层，game 必须挂 system 父盘；状态 **building/ready/deprecated**。
- DeployTask：**reinstall/update/reset**，节点 **online**、镜像 **ready** 才能创建。
- 节点代理用 **X-Node-Token** 领取任务、回报结果；同节点同时只允许 1 个未完成任务。
- 当前执行层（node-agent 轮询并重装）仍是下一阶段，接口已就绪。

### 5.5 存储

- SQLite + WAL + **MaxOpenConns(1)**：计费读改写串行，避免并发重复扣费。
- 生产建议换 PostgreSQL/MySQL，并给扣费/结算补条件 UPDATE 幂等。

---

## 6. 客户端

| 端 | 实现 | 说明 |
|---|---|---|
| Windows 登录端 | C++17 / Win32 + D2D + WinHTTP | 登录、大厅、六档画质、拉起 cg-player.exe |
| Windows 播放端 | C++17 / D3D11 + FFmpeg + Raw Input | 收流、解码、渲染、输入、F1 统计 |
| macOS 登录端 | SwiftUI | 登录、大厅、WKWebView 内嵌 Web 播放器 |
| Web 播放器 | HTML/JS WebRTC | 只做 answerer，DataChannel 输入，F1 统计 |

---

## 7. 部署与运行

### 7.1 开发环境

~~~bash
# 控制面（自动建库 + 种子：admin/admin123、demo/demo123、8 游戏、3 节点）
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml

# 信令
cd app/signaling && go run . -f etc/signaling.yaml

# 管理后台 :5173
cd cloudgame/admin-web && npm install && npm run dev

# 跨服务 e2e
go run ./cloudgame/tools/e2e

# 无 Windows 时演示 NodeAgent 全链路（另开终端）
go run ./cloudgame/tools/fake-node-agent -addr :18091 -token dev-node-token
# 控制面节点填 agentUrl=http://127.0.0.1:18091，并打开 NodeAgent.Enabled
~~~

### 7.2 容器化

~~~bash
cd cloudgame/deploy && docker compose up -d --build
# 后台 http://127.0.0.1:8181，控制面 http://127.0.0.1:8090
~~~

### 7.3 Windows 节点

1. **host-windows/preflight.ps1** 检查 GPU/驱动/NVENC/IOMMU/Hyper-V。
2. **host-windows/configure-host.ps1** 调优电源、更新、GameBar、网络。
3. **host-windows/gpu-p/New-GameVm.ps1** 建 GPU-P VM（或 DDA）。
4. guest 内 **guest/prepare-golden.ps1** + **guest/install-agent.ps1**，sysprep 后作为 L0。
5. 启动 **node-agent**（:8091，设置 APIToken 与控制面地址）。
6. 控制面节点填 **agentUrl/agentKey**，打开 **NodeAgent.Enabled**。

### 7.4 安全配置

| 变量 | 作用 |
|---|---|
| CG_ENV=production | 拒绝仓库默认密钥 |
| CG_JWT_SECRET | 控制面 JWT |
| CG_STREAM_SECRET | 串流令牌（control 与 signaling 必须一致） |
| CG_NODE_TOKEN | 控制面 ↔ node-agent |
| CG_CONTROL_KEY | signaling /api/token |

生产清单见 [安全上线](cloudgame/docs/security.md)。

---

## 8. 验证状态

| 项 | 结果 |
|---|---|
| Go 构建/测试/vet | 通过（含原有 GPU 云测试） |
| 跨服务 e2e | 11 项全通过 |
| NodeAgent 全链路 | fake-node-agent 实测：分配 → launch → running → 停止 → 回池 |
| 管理后台构建 | 通过 |
| macOS 客户端构建 | swift build 通过 |
| Windows C++ | 桩语法检查通过；**未实编** |
| Windows GPU-P/Hyper-V | 脚本通过语法检查；**未实机** |
| 端到端时延/4K144 | 需 Windows 真机校准 |
| 组件复检 | 8 个组件逐功能复检，报告见 [docs/audit](cloudgame/docs/audit/README.md) |
| CI | Go/后台/macOS/Windows MSVC 四 job，见 [docs/ci.md](cloudgame/docs/ci.md) |

---

## 9. 已知限制与路线图

- **WebRTC 音频**：已改为标准 AudioSource/AudioTrack + libwebrtc 内置 ADM；节点需安装 VB-Cable，
  把游戏输出路由到 CABLE Input、CABLE Output 设为默认录音/通信设备。Windows 实机未验证。
- **零拷贝**：D3D11→CUDA→NVENC 未接；当前编码前有回读。
- **agent 令牌**：launch 通过 argv 传入，guest 内可见；建议改文件/一次性握手。
- **光标/手柄**：桌面光标已合成（CPU 路径）；ViGEmBus 手柄未做。
- **Windows 实编**：libwebrtc M120 接口、NVENC、DXGI 需真机确认。
- **多副本**：SQLite 单机单写，生产换 PG/MySQL。
- **串流令牌**：仍走 WS URL query，可能进反代日志；建议改首帧 hello/子协议头。
- **镜像构建 API**：目前靠 PowerShell 脚本，控制面只登记镜像与部署任务。
- **4K144**：档位与码率已配，未做真实链路压测。

路线图：Windows 实编（含音频 VB-Cable 验证）→ 零拷贝 → 手柄/令牌 argv → 4K144/弱网 → 边缘调度。

---

## 10. 文档

| 文档 | 内容 |
|---|---|
| [文档索引](cloudgame/docs/README.md) | 阅读顺序与全量列表 |
| [架构与会话流程](cloudgame/docs/architecture.md) | 组件、端口、会话建立 |
| [联调手册](cloudgame/docs/bringup.md) | 从建会话到出画面、排查 |
| [控制面 API](cloudgame/docs/control-api.md) | 账号/游戏/会话/计费/管理 |
| [串流协议](cloudgame/docs/protocol.md) | 信令/媒体/输入/统计 |
| [vRTC 设计](cloudgame/docs/vrtc-design.md) | WebRTC + 全显卡 + 自适应 |
| [节点运行时](cloudgame/docs/node-runtime.md) | 预热池/差分盘/软硬重置 |
| [PC Farm](cloudgame/docs/pc-farm.md) | 镜像分层与重装 |
| [安全上线](cloudgame/docs/security.md) | 密钥/网络/检查清单 |
| [组件复检](cloudgame/docs/audit/README.md) | 8 份逐功能复检报告与剩余风险 |
| [生产化上线](cloudgame/docs/production.md) | 域名/TLS/wss/TURN/防火墙 |
| [CI](cloudgame/docs/ci.md) | 四个 job 与 Windows 构建边界 |
| [Go 审查](cloudgame/docs/go-review.md) · [C++ 审查](cloudgame/docs/cpp-review.md) | 两份审查报告 |

---

## 11. GPU 容器云（原项目）

同一仓库还包含 go-zero + Nacos + Docker SDK 的 GPU 容器云：按小时租 GPU 容器、套餐库存、
钱包计费、容器/镜像运维、监控中心。快速开始：

~~~bash
go run ./mock-dockerd -addr :2375
(cd app/gateway && go run . -f etc/gateway.yaml)   # :8888
GATEWAY=http://127.0.0.1:8888 bash scripts/bootstrap-api.sh
cd web && npm run dev
~~~

完整说明见 **docs/API.md**、**docs/architecture.svg** 与各服务 README。

## License

见 [LICENSE](LICENSE)。