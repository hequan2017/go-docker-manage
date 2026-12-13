# cg-agent（Windows 实例 agent）

云游戏单实例串流的云端一半：跑在**游戏用户会话**里，采集当前桌面 → NVENC 编码 →
（libwebrtc / 裸 UDP）发给播放端。音频两套路径：WebRTC 由 libwebrtc 内置 ADM 采集
“默认录音设备”，UDP 回退用 WASAPI 回环；输入走 SendInput。

```
DXGI Desktop Duplication ──► NV12（显存纹理或 CPU 缓冲）──► NVENC(h264_nvenc)
                                                             │
                   WebRTC: VideoTrack + AudioTrack + DataChannel ◄──┤
                   UDP   : 16B 头 + 分片（≤1200B）                  ◄──┘
WebRTC 音频：默认录音设备（VB-Cable CABLE Output）──► 内置 ADM ──► Opus（libwebrtc）
UDP 音频   ：WASAPI 回环 ──► 48kHz/2ch PCM ──► 本地 opus
player 输入 ──► WS 二进制帧 / DataChannel ──► SendInput
```

- 线格式与信令契约：`cloudgame/protocol/wire.h`、`cloudgame/docs/protocol.md`
- vRTC 目标架构（全显卡 + WebRTC + 自适应）：`cloudgame/docs/vrtc-design.md`
- 宿主机准备（显示/驱动/NVENC 并发）：`cloudgame/docs/host-setup.md`

## 目录

| 路径 | 职责 |
|---|---|
| `src/main.cpp` | 参数校验、日志初始化、DPI 感知、启动 App |
| `src/app.{h,cpp}` | 生命周期与线程编排、信令处理、媒体启停 |
| `src/config.{h,cpp}` | 命令行解析与默认值（编译期开关的默认传输） |
| `src/util/log.*` | 同时写 `%LOCALAPPDATA%\cg-agent\agent.log` 与 stderr |
| `src/util/mini_json.*` | 手写 JSON 解析 + 有序序列化（不引第三方库） |
| `src/util/com_ptr.h` | COM 智能指针（RAII，不依赖 WRL） |
| `src/net/ws_client.*` | RFC6455 客户端：握手/掩码/分片/ping-pong/重连 |
| `src/net/udp_sender.*` | 裸 UDP 分片发送（bring-up 回退） |
| `src/transport/transport.h` | 传输抽象（UDP / WebRTC 统一接口） |
| `src/transport/udp_transport.*` | UDP 路径：NVENC + Opus + 分片 |
| `src/transport/webrtc_transport.*` | WebRTC：PeerConnection、轨道、DataChannel、offer/answer/ice |
| `src/transport/webrtc_encoder.*` | `webrtc::VideoEncoder` + 编码器工厂（内部 NvencCore） |
| `src/transport/offer_sdp_check.*` | offer SDP 自检（H264 payload/fmtp/rtcp-fb、m=application；纯字符串、可在主机上测） |
| `src/transport/d3d11_video_frame_buffer.*` | `webrtc::VideoFrameBuffer` 子类（D3D11 纹理 / CPU NV12） |
| `src/capture/dxgi_capture.*` | 桌面复制、ACCESS_LOST 重建、光标形状/位置缓存、CPU/GPU 两条 NV12 路径 |
| `src/capture/cursor_compose.*` | 光标合成纯函数（COLOR/MONOCHROME/MASKED_COLOR + 越界裁剪，无 Win32 依赖、可在主机上测） |
| `src/capture/frame_queue.*` | 有界帧队列（3）+ 缓冲复用 |
| `src/encode/nvenc_core.*` | h264_nvenc 封装：CBR/无 B 帧/GOP/preset p1/tune ull |
| `src/audio/wasapi_loopback.*` | 默认渲染设备回环，swresample 统一到 48kHz/2ch/S16（仅 UDP 回退） |
| `src/audio/opus_encoder.*` | 20ms 帧、64kbps Opus（UDP 回退用） |
| `src/input/input_injector.*` | SendInput：扫描码键盘、绝对坐标鼠标、滚轮、防粘键 |
| `src/metrics/metrics.*` | 1 秒窗口统计，组 `{"type":"stats","side":"agent",...}` |
| `src/adapt/quality_tiers.*` | 档位表（4K144/2K144/2K60/1080p60/720p60）+ 自适应决策器 |

## 构建

依赖：**Visual Studio 2022**、**CMake ≥ 3.24**、**FFmpeg**（含 `h264_nvenc`、
`avcodec/avutil/swscale/swresample`）、**Opus**、Windows SDK 10/11。
开发机是 macOS，Windows 侧代码未在本机编译验证（见文末风险清单）。

### 方式一：vcpkg（推荐）

```powershell
vcpkg install ffmpeg:x64-windows opus:x64-windows

cmake -S cloudgame/agent -B build-agent -A x64 ^
  -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake
cmake --build build-agent --config Release
# 产物: build-agent\Release\cg-agent.exe
```

### 方式二：手动指定依赖目录

```powershell
cmake -S cloudgame/agent -B build-agent -A x64 ^
  -DCG_FFMPEG_ROOT=C:\deps\ffmpeg ^
  -DCG_OPUS_ROOT=C:\deps\opus
```

`CG_FFMPEG_ROOT` 指向解压目录即可（下面应有 `include/libavcodec/avcodec.h`、`lib/avcodec.lib`、
`bin/avcodec-*.dll`）；构建后脚本会把 `bin/*.dll` 拷到 exe 旁边。

### CMake 开关

| 开关 | 默认 | 说明 |
|---|---|---|
| `CG_ENABLE_WEBRTC` | `ON` | 使用 libwebrtc；找不到库时**自动 OFF 并打印提示**，退回裸 UDP |
| `CG_WEBRTC_ROOT` | 空 | libwebrtc 根目录（含 `include/api/peer_connection_interface.h` 与 `webrtc.lib`） |
| `CG_TRANSPORT` | `webrtc` | 编译期默认传输；`-DCG_TRANSPORT=udp` 保留 bring-up 回退 |
| `CG_ZERO_COPY` | `OFF` | D3D11 NV12 纹理直送（需 WebRTC；当前编码器仍回读，见 TODO） |
| `CG_MSVC_STATIC_RUNTIME` | `OFF` | 用 `/MT`；**必须与 libwebrtc 的 CRT 一致**，否则链接报错 |

示例（只出 UDP 回退版本）：

```powershell
cmake -S cloudgame/agent -B build-udp -A x64 -DCG_ENABLE_WEBRTC=OFF -DCG_TRANSPORT=udp ^
  -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake
```

### libwebrtc 构建要点（M120 / M125）

```
gn gen out/Default --args="is_debug=false rtc_use_h264=true rtc_build_examples=false rtc_build_tools=false"
ninja -C out/Default webrtc
# 然后把 out/Default/obj 下的 webrtc.lib 与 api/ pc/ rtc_base/ 等头文件
# 组织成 <CG_WEBRTC_ROOT>/include/... + <CG_WEBRTC_ROOT>/lib/webrtc.lib
```

> WebRTC 的 C++ 接口按 milestone 变化，本项目按 **M120** 写，升级 milestone 需要同步
> `PeerConnectionObserver` 等签名（设计文档 §8 已列为风险）。

## 运行

先起 signaling（`app/signaling`），再签发令牌：

```bash
curl -s -X POST http://127.0.0.1:8443/api/token \
  -H "X-Control-Key: dev-control-key" -H "Content-Type: application/json" \
  -d '{"sessionId":"s1","role":"agent","ttlSeconds":1800}'
```

### WebRTC（默认）

```powershell
.\cg-agent.exe --signaling ws://127.0.0.1:8443/ws --session s1 --token <agent-token> ^
  --width 1920 --height 1080 --fps 60 --bitrate 15000
```

预期日志：`信令已连接` → `已发送 hello` → `收到 ready` → `传输已就绪: webrtc` →
`本地 offer 已生成` → `收到 answer` → `ICE: connected` → `媒体管线已启动`。

### 节点音频路由（WebRTC MVP）

WebRTC 模式下 agent **不再自己抓 WASAPI 回环**：`webrtc_transport` 用
`CreateAudioSource(cricket::AudioOptions())` + `CreateAudioTrack` 建轨，
libwebrtc 内置的 `AudioDeviceModule` 直接采集系统“默认录音设备”，Opus 编码在 WebRTC 内部完成。
Windows 版 ADM 用的是**默认通信设备**（Default Communication Device），所以节点要做一次路由：

1. 安装 [VB-CABLE](https://vb-audio.com/Cable/)（免费虚拟声卡，装完重启生效）。
2. 把游戏/桌面的播放输出设为 **CABLE Input**（VB-Audio Virtual Cable）：
   - 单个游戏可用 Windows 11「设置 → 系统 → 声音 → 音量合成器」按应用指定输出；
   - 整机则把 CABLE Input 设为默认播放设备。
3. 控制面板「声音 → 录制」把 **CABLE Output** 设为**默认设备**和**默认通信设备**
   （Windows 11：设置 → 系统 → 声音 → 输入；再进「更多声音设置」设“默认通信设备”）。
4. 起 agent（WebRTC 模式），播放端应有声音；agent 日志出现
   `WebRTC 音频：内置 ADM 采集“默认录音设备”`。

> 这是当前 **MVP 方案**：不改自定义 `AudioDeviceModule`、不引新依赖，靠系统设备路由把
> 游戏声音送进 WebRTC。后续优化是自定义 ADM（在 `AudioTransport::RecordedDataIsAvailable`
> 注入 PCM），届时可按应用采集，不再依赖节点改默认设备。
> 注意这是**节点级**配置：一台机器跑多个实例时它们共享同一路混音；要按实例隔离，
> 需要自定义 ADM 或每个实例一块虚拟声卡。
>
> UDP 回退不受影响：`--transport udp` 仍用 WASAPI 回环采集默认**渲染**设备 + 本地 Opus。

`--no-audio`：不创建音频轨，offer 里没有 `m=audio`，`stream-info.audio` 为 `null`。

### 光标合成

Desktop Duplication 的桌面纹理本身不含系统硬件光标（光标是合成器单独画的 overlay），
所以桌面、启动器、资源管理器这类不自己画光标的场景，串流里会“没有鼠标”。agent 默认在
CPU 路径把 `DXGI_OUTDUPL_FRAME_INFO.PointerPosition/PointerShape` 合成进 BGRA（转 NV12 之前）：

- 支持 `COLOR`（32bpp BGRA + alpha 混合）、`MONOCHROME`（1bpp AND/XOR 掩码）、
  `MASKED_COLOR`（alpha 当 AND 掩码、RGB 做 XOR）三种形状；
- 位置是相对输出左上角的“光标左上角”坐标（不是热点坐标），负坐标/贴边时按屏幕边界裁剪；
- `PointerPosition.Visible=false`（锁屏、触摸/平板模式等）时不画；
- `--no-cursor` 关闭（默认开启）。

限制：

- **GPU 零拷贝路径（`--zero-copy`）暂不合成**：光标要在 `VideoProcessorBlt` 之前混进 BGRA，
  需要额外的光标纹理/着色器，本轮没做；启动时打一次 WARN。要光标就用 `--no-zero-copy`。
- **独占全屏**：Desktop Duplication 根本采不到画面（黑屏），光标自然也没有；游戏改无边框窗口。
- **游戏自绘光标**（软件光标，游戏/引擎自己画进桌面）：本来就在采集画面里，不受影响；
  agent 只负责系统硬件光标，不会重复绘制。
- 只有鼠标移动、桌面画面没变化时 DXGI 也会返回一帧，agent 照常合成并编码，光标位置不会滞后。

### 裸 UDP（bring-up 回退）

```powershell
.\cg-agent.exe --transport udp --signaling ws://127.0.0.1:8443/ws --session s1 --token <agent-token> ^
  --width 1920 --height 1080 --fps 60 --bitrate 15000 --udp-port 46000
```

`stream-info.udpPort` 会告诉 player 往哪发；player 回 `client-ready{host,port}` 后开始发流。

### 常用参数

```
--no-audio      只出画面（不建音频轨，不进入采集，stream-info.audio=null）
--no-input      只出画面，不注入键鼠
--no-cursor     不合成鼠标光标（默认合成；GPU 零拷贝路径本来就不合成，见「光标合成」）
--fps-limit 30  采集/入队限到 30fps（GPU 吃紧时降档；编码参数仍是 --fps）
--zero-copy     D3D11 NV12 纹理直送（需 transport=webrtc；-DCG_ZERO_COPY=ON 只是把默认值设为开）
--log-level debug
```

## 线程模型

```
WS 收线程（WsClient）      信令 JSON / 输入二进制 → 启动停止媒体、SendInput
采集线程                     DXGI Acquire → NV12 → 有界队列(3)
发送线程                     出队 → ITransport::PushFrame（UDP 编码+分片 / WebRTC 推 VideoFrame）
音频线程（仅 UDP）           WASAPI 回环 → swr 48k/2ch/S16 → PushAudio（20ms 分帧在 transport 内）
                            WebRTC 模式不启该线程：音频由内置 ADM 采集默认录音设备
统计线程                     每 1s 发 stats，每 3s 发 ping，每 5s 记录 player 指标
```

- 帧队列深度 3；满则**丢最旧帧**、计数并 `ForceKeyframe()`，避免延迟越积越大。
- 采集线程 `CoInitializeEx(MTA)`；D3D11/DXGI 与 WASAPI 都不跨线程使用。
- 断线或收到 `bye` → `RequestQuit` → 停止媒体线程 → 关闭传输 → 退出进程（由会话管理器重启）。

## 协议要点（agent 侧）

1. `hello{sessionId,role:"agent",client}` → 等 `ready{sessionId,role,peerCount,iceServers}`。
2. 立即 `StartTransport`（WebRTC：解析 `iceServers` 建 PeerConnection；UDP：绑定端口），
   然后发 `stream-info{codec,width,height,fps,bitrateKbps,udpPort,audio,...}`。
3. WebRTC：agent 是 **offerer**，`offer`/`answer`/`ice` 原样经 WS 转发；
   UDP：等 `client-ready{host,port}` 后 `SetPeerAddress` 并开采集。
4. `request-keyframe` → 下一次编码强制 IDR（`pict_type=I` + `forced-idr=1`）。
5. 输入：WS 二进制帧（`InputEvent`，22 字节，一帧可含多个）或 DataChannel `input`/`input-fast`。
6. 统计：`stats{type,side:"agent",fps,bitrateKbps,captureMs,encodeMs,queueMs,rttMs,droppedFrames,...}`。

> `stream-info` 追加了 `transport`、`zeroCopy`、`gop`、`encoder`、`agentVersion`、`host` 字段（协议允许追加）；
> `host` 是本端到信令的出口 IPv4，UDP 回退模式下播放端据此发 `client-ready`。
> `audio` 在 `--no-audio` 时为 `null`。
> WebRTC 模式现在把 `--bitrate/--fps` 落到 `PeerConnection::SetBitrate` 与视频 sender 的
> `max_framerate` 上；offer 生成后会把 H264 PT 顺序、`profile-level-id`、`rtcp-fb nack/pli`、
> `m=application/sctp-port` 打进日志（`offer SDP 自检…`），联调先看这一行。

## 验证步骤

单机（同一台 Windows，建议双屏或假负载）：

1. `nvidia-smi` 正常，`ffmpeg -encoders | findstr nvenc` 有输出。
2. 起 signaling，签发 agent/player 两个令牌。
3. 起 agent：日志出现 `采集就绪`、`NVENC 就绪`、`WebRTC 传输就绪`。
4. 起 player：出现 `ICE: connected` → 画面出现，Windows 任务管理器里 GPU 的 `Video Encode` 有占用。
5. F1 叠层确认：FPS ≈ 目标帧率、码率接近 `--bitrate`、采集 < 6ms、编码 < 12ms。
6. 键鼠/滚轮/中键可用；Alt+Tab、Win 键可用（扫描码注入）。
7. 连续 30 分钟：无花屏、无内存增长（任务管理器看提交大小）。

回归检查（每次改动传输/编码后）：

- [ ] `--transport udp` 仍能跑通（bring-up 回退未被破坏）
- [ ] `--no-audio` / `--no-input` 正常
- [ ] 拔网线/关 player：agent 在 1 个 WS 超时周期内退出，日志有明确原因
- [ ] 锁屏 → 解锁：日志出现 `桌面复制失效…重建` 并恢复出图
- [ ] 桌面/启动器场景能看到鼠标（含半透明/单色光标、贴边裁剪）；`--no-cursor` 后鼠标消失
- [ ] UDP 模式切换默认音频设备：日志出现 `默认音频设备发生变化，重建回环采集`，声音恢复
- [ ] WebRTC 模式：按「节点音频路由」接 VB-Cable 后有声音；断开 CABLE Output 后静音但不崩

## 故障排查

| 日志/现象 | 原因与处理 |
|---|---|
| `找不到 h264_nvenc 编码器` | FFmpeg 不是带 NVENC 的构建，或 PATH 里 DLL 与头文件版本不一致 |
| `打开 h264_nvenc 失败` | 驱动过旧、无 NVIDIA GPU、无显示器会话、编码会话被占满（消费卡历史上限 2–3 路） |
| `AcquireNextFrame 失败` / 黑屏 | 独占全屏游戏采不到，改无边框窗口；无头机器要插假负载/虚拟显示器 |
| 桌面/启动器看不到鼠标 | 确认没加 `--no-cursor`；若用了 `--zero-copy`，GPU 路径不合成（启动日志有 WARN），改 `--no-zero-copy`；游戏自绘光标不受影响 |
| `桌面格式不支持: R16G16B16A16_FLOAT(HDR)` | 关闭 Windows HDR / 10bit 输出 |
| `桌面复制失效`反复出现 | 锁屏、UAC 安全桌面、分辨率切换；处理完后自动重建 |
| `D3D11 视频设备不可用` | 驱动不支持 VideoProcessor，自动回退 CPU 颜色转换（日志会提示） |
| `没有默认音频渲染设备` | 无头机器无声卡：加虚拟声卡或 `--no-audio` |
| `ICE: failed` | UDP 未放行/防火墙；局域网可先只配 host candidate（`iceServers: []`） |
| WebRTC 会话没声音 | 没做「节点音频路由」：确认游戏输出到 `CABLE Input`、`CABLE Output` 是默认通信录音设备；看日志 `WebRTC 音频：内置 ADM 采集…`。`--no-audio` 时本来无声 |
| UDP 模式没声音 | 默认渲染设备无音频（无头机器/系统静音）；看 `没有默认音频渲染设备` 与 Opus 初始化日志 |
| 键鼠无效 | 游戏以管理员运行而 agent 不是；反作弊拦截 SendInput（输入层需可替换） |

日志位置：`%LOCALAPPDATA%\cg-agent\agent.log`（超过 16MB 轮转为 `agent.log.1`），
同时输出到 stderr；`--log-level debug` 或环境变量 `CG_LOG_LEVEL=debug` 打开调试日志。

## 已知限制与 TODO

**传输 / 全显卡**

- `CG_ZERO_COPY=ON` 目前只做到“采集与帧缓冲全程显存”，编码前仍有一次 NV12 回读；
  真正的零拷贝要接 **NVENC SDK + CUDA-D3D11 互操作**（`cuGraphicsD3D11RegisterResource`），
  见 `docs/vrtc-design.md` §2b。回读路径约 1–2ms/1080p 帧，已记入 `captureMs`。
- NV12 纹理环形缓冲为 4 帧，未做显存池引用计数；若编码排队超过 4 帧，可能出现画面撕裂。
- WebRTC 音频是 **MVP 路由方案**：内置 ADM 采集系统默认通信录音设备，节点必须装 VB-Cable
  并把游戏输出接到 `CABLE Input`（见「节点音频路由」）。多实例共享一路混音；按实例隔离
  需要自定义 `AudioDeviceModule`（后续优化）。
- WebRTC 内置 ADM 默认开启 AEC/NS/AGC（按麦克风场景设计），虚拟声卡里的游戏音可能被降噪/
  自动增益影响；MVP 沿用默认 `AudioOptions`，若音质异常可后续在 `CreateAudioSource` 里关闭。
- WebRTC 模式 `stats.audioKbps` 恒为 0：取不到 Opus 编码后字节数，宁缺勿错
  （不再用 PCM 字节数冒充码率）。
- 自适应只留接口：`SetTargetBitrate/SetTargetFps` + 档位表 + `AdaptiveController`；
  带宽估计（transport-cc）与 `RtpSender::SetParameters` 联动还没接。
- FFmpeg 的 `h264_nvenc` 不支持运行中改码率，`SetRates` 实际是“标记重建 + 下一帧重开”；
  要零重建需直接接 NVENC SDK 的 `NV_ENC_RECONFIGURE_PARAMS`。
- 分辨率变化会重建编码器并强制 IDR（NVENC 不支持动态分辨率），SDP 未重新协商。

**采集 / 输入 / 音频**

- 光标：CPU 路径已合成（三种形状 + 边缘裁剪，见「光标合成」）；GPU 零拷贝路径不合成，
  启动会 WARN 一次，要光标就 `--no-zero-copy`。独占全屏采不到画面时光标同样没有。
- 独占全屏采集不到（Desktop Duplication 固有限制），必须无边框窗口。
- 手柄输入未实现（`InputType::kGamepad` 直接忽略），计划走 ViGEmBus 虚拟手柄。
- WASAPI 回环静音时不出包，player 侧会听到空档；后续按需补静音帧与时钟跟随。
- 音频设备友好名未打印（只用 endpoint id）；排障时按 id 去“声音设置”对照。

**工程**

- Windows 侧代码未在开发机（macOS）编译，首次构建预计需要小修（尤其 libwebrtc M120 接口）。
- 没有单元测试（按项目约定）；靠 `docs/bringup.md` 的联调清单回归。
- 记录/回放、崩溃转储、会话管理器拉起与优雅退出协议尚未接入。

## 与仓库其他部分的关系

- 信令：`app/signaling`（Go），`ready.iceServers` 来自 `etc/signaling.yaml` 的 `IceServers`。
- 播放端：`cloudgame/player`（另一个并行任务），通过 SDP 与本 agent 协商 H264。
- 宿主机准备：`cloudgame/host-windows/*.ps1`；验收线为局域网 1080p60 端到端 < 50ms。
- 协议变更时**先改** `cloudgame/protocol/wire.h` / `docs/protocol.md`，再同步本目录。
