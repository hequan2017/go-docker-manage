# cg-player（Windows 播放端）复检报告

> 范围：`cloudgame/player/**`（只读参考 `cloudgame/protocol/wire.h`、`app/signaling/**`、`cloudgame/agent/**`、`cloudgame/control/**` 的契约，未修改它们）。
> 快照：2026-12-13 15:45 工作区；开发机 macOS（无 Windows SDK / libwebrtc / FFmpeg 运行库），因此结论分“静态验证 / 协议级联调 / 必须在 Windows 实机验证”三档。
> 约束：不改 HTTP/WS 契约（只加字段/命令行参数）、中文注释、不新增单测。

## 0. 结论摘要

WebRTC 首连的主路径（WS → ready → stream-info → offer → answer → ICE → DataChannel → 解码 → 渲染 → stats）在静态与协议层**已对齐**；本轮修掉一批确定性缺陷（§2.1–2.8、§2.10），并补上了**完全缺失的控制面心跳**。

| 结论 | 内容 |
|---|---|
| 已修复（确定性 bug） | 4003 重连后新 offer 复用已协商旧 PC（黑屏）；ICE failed 清理请求与“新 offer 已重建”竞态误停新连接；D3D11VA 取帧失败永远不触发软解回退；answer 的 H264 fmtp 能力缺失；stats 的 rttMs 与叠层不一致；热键自动重复导致叠层/捕获/全屏连续翻转；鼠标归一化除零；FFmpeg 7 删除 `AVFrame.key_frame` 导致编不过；关闭帧非法码 1005/1006/1015。 |
| 已补齐（缺失功能） | 控制面会话心跳 `POST /api/sessions/{id}/heartbeat`（每 10s），此前 Windows 端**没有任何实现**：会话 90 秒后必被控制面自动结算，计费与在线时长全错。 |
| 已确认正确 | pending ICE 队列与补交、DataChannel `input`/`input-fast` 分流、`stream-info.audio=null`、UDP 预绑定 + client-ready 2s 重试、401/4003/4004 处理、WS 读上限 1MiB、agent/player stats 字段一致。 |
| 仍需实机验证 | libwebrtc M120 头文件/链接、answer SDP 的 H264 PT/fmtp、D3D11VA 回读、D3D11 呈现/tearing、Raw Input 注入、WASAPI。 |

## 1. 功能清单与复检结论

| # | 功能 | 结论 | 验证方式 / 证据 |
|---|---|---|---|
| 1 | 窗口、消息循环、F11 无边框全屏、设备丢失退出 | 通过（静态） | 代码走查；`WM_SIZE` 触发交换链重建、`WM_ERASEBKGND` 防闪烁 |
| 2 | WS 握手（RFC6455、mask、ping/pong、分片、1MiB 上限） | 通过 | 自研 SHA1/Base64 走查 + 协议探针握手成功；401 在 HTTP 阶段返回（见 §3.4） |
| 3 | hello/ready（iceServers 字符串或对象数组） | 通过 | 探针收到 `ready{peerCount,iceServers:[{urls,username,credential}]}`，与 `App::HandleSignalMessage` 解析一致 |
| 4 | 令牌失效 401/403 → 停止自动重连 | 修复后通过 | `WsClient::Handshake` 解析 HTTP 状态码 → `OnWsDisconnected(401)` → `StopReconnecting`；探针实测 HTTP 401 |
| 5 | 4001 重复登录 → 停止重连 | 通过 | 探针两路同角色连接，第一路收到 `code=4001 duplicate-role` |
| 6 | 4003 服务端退出 → 0.5s→5s 退避重连 | 通过 | 探针在 signaling 优雅退出时收到 `code=4003 server-shutdown`；代码 `WaitBackoff` |
| 7 | 4004 协议错误 → 停止重连并提示 | 通过 | 探针 `hello.sessionId` 与令牌 sid 不一致：收到 `error{session_mismatch}` + `4004` |
| 8 | stream-info（transport/audio=null/扩展字段） | 通过 | 探针按 agent 真实字段发送，玩家解析不依赖未知字段；`audio` 非 object 时视为无音频 |
| 9 | offer→answer（answerer，H264 PT/rtcp-fb） | **已修风险** | 解码器工厂声明 4 个 H264 profile + `packetization-mode=1`（webrtc_receiver.cpp:327）；answer 由 libwebrtc 生成，探针验证 offer/answer 中继链路；SDP 内容需实机抓包 |
| 10 | pending ICE（offer 之前到达） | 通过 | `remote_description_ready_` + `pending_ice_`（上限 256），SetRemoteDescription 成功后 `FlushPendingIce`；探针的 ice 在中继链路上顺序正确 |
| 11 | ICE failed / peer-left → 清理 + 等新 offer | 修复后通过 | 代际过滤 + 清理请求代际比对（app.cpp:584/657）；预算 3 次、ICE 连通后复位 |
| 12 | DataChannel label 分流（input 可靠 / input-fast 不可靠；未知 label 保留） | 通过（静态） | `OnDataChannel` 按 label 选通道、`SendInput(reliable)`；`input_channel_ready_` 状态日志 |
| 13 | 输入热键 F1/F9/F11/Ctrl+Shift+Q、Esc 透传 | 修复后通过 | 忽略 `lparam bit30` 自动重复（app.cpp:1571）；Esc 不拦截 |
| 14 | 失焦释放按键/鼠标 + kFocus | 通过 + 补强 | `OnFocusLost` 先 Flush 移动、关捕获、逐个抬键；关闭窗口/Alt+F4 也会释放并发 `bye`（app.cpp:1687） |
| 15 | 鼠标绝对坐标/相对位移、滚轮、扩展键 | 修复后通过 | 除零修复（raw_input.cpp:171）；扫描码放 `x` 扩展位 |
| 16 | 解码 D3D11VA → 软解回退、NV12 输出 | 修复后通过 | 连续 3 次失败（含 receive/回读失败）切软解并重解当前包（h264_decoder.cpp:224） |
| 17 | FFmpeg 7 兼容 | 修复后通过 | `AV_FRAME_FLAG_KEY` 版本分支（h264_decoder.cpp:260）；FFmpeg 6/7 双桩均过 |
| 18 | 渲染 flip-model / tearing / letterbox | 通过（静态） | `ALLOW_TEARING` 能力探测 + 创建标志一致；viewport 等比居中；`BufferCount=2` |
| 19 | 音视频统计 stats | 修复后通过 | 字段与 agent `Metrics::OnPeerStatsJson` 逐项对齐；`rttMs` 改用候选对 RTT（app.cpp:1278） |
| 20 | 控制面心跳 / 计费 | **新增** | `net/heartbeat.*`，10s 一次，`shouldStop` 退出、401/403 停止（§2.9） |
| 21 | UDP 回退（预绑定、client-ready 重试、重组、关键帧） | 通过（静态） | ready 先绑端口防“agent 先进房”；2s 重试/10s 超时；200ms 整帧丢弃；1s 节流请求 IDR |
| 22 | 叠层 / 标题 / 日志轮转 | 通过（静态） | F1 开关、500ms 标题刷新、8MB 轮转 |
| 23 | 构建（WebRTC 可选、UDP 回退、静态 CRT） | 通过（CMake 走查） | 新增 `winhttp` 链接；WebRTC 缺失时 warning 降级不失败 |

## 2. 修复点（文件:行）

### 2.1 4003 重连后新 offer 复用旧 PC → 黑屏（app.cpp:177）

`OnWsConnected` 过去会把 `webrtc_negotiated_` 复位为 false。若重连时旧 PeerConnection 仍 `active`，新 offer 会走“复用现有 PC”的分支，把对端新建 PC 的 SDP（新 ICE ufrag/DTLS 指纹）应用到已协商过的旧 PC，`SetRemoteDescription` 失败后**既不重建也不报错**，表现为永久黑屏。改为只在 `StartWebRtcLocked()` 真正创建新接收端时复位该标记；重连只复位重建预算。

### 2.2 ICE failed 清理请求与“新 offer 已重建”竞态（app.cpp:315、584、657；app.h:174）

`on_ice_failed` / `peer-left` 只置 `webrtc_reset_pending_`，真正 `Stop()` 在主线程 Tick。如果 agent 重建很快、新 offer 先到并已重建接收端，紧接着 Tick 会把**新** PC 停掉。新增 `webrtc_reset_generation_`：请求时记录接收端代际，Tick 执行前比对，代际已变则丢弃并记日志。

### 2.3 D3D11VA 取帧失败永远不会回退软解（h264_decoder.cpp:186-247）

旧逻辑只在 `avcodec_send_packet` 失败且连续 3 次时切软解；而硬件解码更常见的失败点是 `avcodec_receive_frame` / D3D11 回读。且旧代码在 send 成功后立刻 `consecutive_errors_ = 0`，把连续失败打断。现在：

- 抽出 `FallbackToSoftware()`，send 失败、EAGAIN 排空失败、receive 失败、回读/转换失败四条路径统一走回退（h264_decoder.cpp:224）；
- 只有“送入 + 取出”整包成功才清计数；切软解前清空本次已产出的帧，避免重解重复；
- `OpenCodec(false)` 后 `hardware_ == false`，递归最多一层。

### 2.4 answer 的 H264 能力声明不完整（webrtc_receiver.cpp:327）

`H264DecoderFactory::GetSupportedFormats()` 原来只返回不带参数的 `SdpVideoFormat("H264")`。answer 的 H264 fmtp 由这里的能力决定，缺失 `profile-level-id`/`packetization-mode=1` 时可能过滤掉 agent（NVENC，`packetization-mode=1`）的 PT，或让对端误按单 NAL 组包。现在声明 baseline/constrained-baseline/main/high 四个 profile + `level-asymmetry-allowed=1` + `packetization-mode=1`（FFmpeg 解码器支持全部这些 profile，不会缩小可解码范围）。

### 2.5 stats 的 rttMs 与叠层不一致（app.cpp:1234、1278）

`stats.rttMs` 原来固定用 WS ping 的 RTT，而叠层用候选对 `currentRoundTripTime`；agent 侧把 `rttMs` 当媒体 RTT 记录，导致两边看到的质量指标不同。现在 WebRTC 且快照有效时优先上报候选对 RTT，拿不到再回落 WS RTT。

### 2.6 本地热键自动重复（app.cpp:1571）

按住 F1/F9/F11 时 `WM_KEYDOWN` 会持续重复，旧代码每次翻转：叠层闪烁、鼠标捕获反复 `ShowCursor`（显示计数错乱）、全屏来回切换抖动。现在用 `lparam bit30` 识别重复并忽略（Ctrl+Shift+Q 同样处理）。

### 2.7 鼠标归一化除零（raw_input.cpp:171）

客户区宽/高为 1 时 `width - 1 == 0` 直接做除数会崩。分母取 `max(width-1, 1)`，退化为 0 坐标但不再崩溃。

### 2.8 FFmpeg 7 编译阻断（h264_decoder.cpp:260）

README 要求 FFmpeg 7（libavutil 59），`AVFrame.key_frame` 在 6.1 起废弃、7.x 可能已移除。改为 `LIBAVUTIL_VERSION_INT >= AV_VERSION_INT(58,29,100)` 时用 `AV_FRAME_FLAG_KEY`，否则保留旧字段；FFmpeg 6.0 / 7.0 两套桩都通过 `-fsyntax-only`。

### 2.9 控制面心跳缺失（新增 net/heartbeat.{h,cpp}；app.cpp:491/529/1289/1687；config.*；CMakeLists.txt:48/161；README.md:106）

证据：控制面在 `lastHeartbeatAt` 超过 90 秒后自动结算（实测见 §3.4.6，`lastError=心跳超时自动结算`）。client-win README 明确“心跳由 cg-player 负责”，但播放端此前没有 HTTP 客户端。新增：

- 新增可选参数 `--control <http(s)://host[:port][/prefix]>`、`--control-token <用户 JWT>`、`--session-id <控制面会话数字 id>`；三项必须同时给出，缺项在启动时报错；全部缺省时行为与旧版完全一致（仅打一条告警）。
- 独立线程 + WinHTTP，每 10 秒 `POST {control}/api/sessions/{id}/heartbeat`，body 为 `{rttMs,fps,bitrateKbps,packetLoss}`（指标由主线程每秒 `SetMetrics` 写入快照，避免跨线程读非原子统计量）。
- `data.shouldStop=true` → 主线程 `Quit()`（发 `bye` 后退出）；HTTP 401/403 或业务 400/404 → 停止心跳并提示；网络错误按 10s 重试、日志 30s 节流。
- 关闭顺序：`Shutdown()` 先 `heartbeat_.Stop()` 再停媒体，避免回调使用已析构成员。

### 2.10 其它小修

- 关闭帧非法保留码：对端用 1005/1006/1015 关闭时，回帧改发 1000（ws_client.cpp:647），避免对端按 1002 协议错误断开。
- 关闭窗口/Alt+F4 退出时先释放远端按键并发 `bye`（app.cpp:1687），避免远端粘键。
- WS 断开时清零 `measured_fps_/recv_fps/bitrate`，避免重连后第一条 stats 用过期的测量值。
- `stream-info` 声明 `transport=webrtc` 但还没收到 offer 时也置 `stream_started_`（app.cpp:893），标题/叠层能显示分辨率；同时 `media_expected` 增加“媒体通道已建立”条件（app.cpp:785），避免协商阶段每 1.5s 空发 `request-keyframe`。
- `SetRemoteDescription`/`CreateAnswer` 失败不再只写日志，同时更新界面状态（webrtc_receiver.cpp:804/875）。
- `missing_frames=true` 时 flush 解码器并请求 IDR（webrtc_receiver.cpp:248），避免丢包后花屏持续到下一个 GOP。

## 3. 验证方式与结果

### 3.1 M120 桩 `-fsyntax-only`（WebRTC 主文件）

自制 M120 桩头文件（`api/*`、`rtc_base/*`，含 `PeerConnectionObserver`、`VideoDecoder/VideoDecoderFactory`、`RTCInboundRtpStreamStats`、`NV12BufferInterface : VideoFrameBuffer`、`CreatePeerConnectionFactory` 10 参等），只为语法检查，不入库：

```bash
clang++ -std=c++17 -fsyntax-only -Wall -Wextra -Wno-unused-parameter -Wshadow \
  -I /tmp/cg-webrtc-stub -I src -I ../protocol \
  -DCG_ENABLE_WEBRTC=1 -DCG_WEBRTC_USE_NV12=1 src/transport/webrtc_receiver.cpp
# 结果：exit 0；CG_WEBRTC_USE_NV12=0 与 CG_ENABLE_WEBRTC=0 亦为 exit 0
```

这一步同时确认了 `static_cast<NV12BufferInterface*>(VideoFrameBuffer*)` 合法（M120 中 NV12BufferInterface 直接继承 VideoFrameBuffer），以及 `OnDataChannel/OnAddTrack/OnTrack` 的 by-value 签名与 M120 一致。

### 3.2 FFmpeg 双版本

```bash
clang++ -std=c++17 -fsyntax-only -Wall -Wextra -I /tmp/cg-ffmpeg-stub     -I src src/decode/h264_decoder.cpp  # libavutil 59（FFmpeg 7）
clang++ -std=c++17 -fsyntax-only -Wall -Wextra -I /tmp/cg-ffmpeg-legacy  -I src src/decode/h264_decoder.cpp  # libavutil 58.28（保留 key_frame）
# 结果：两者 exit 0
```

### 3.3 心跳命令行参数自检（本机原生编译，不属于仓库测试）

```bash
clang++ -std=c++17 -I cloudgame/player/src /tmp/player-config-test/main.cpp \
  cloudgame/player/src/config.cpp -o /tmp/player-config-test/config_test && /tmp/player-config-test/config_test
# ok  no control flags / all three / control only / missing session-id / session-id 0 / bad scheme
# ALL_CONFIG_CASES_PASS
```

### 3.4 控制面 + signaling 联调（18090 / 18443，临时库；未占用 8090/8443）

启动：`control -f /tmp/audit-player/control.yaml`、`signaling -f /tmp/audit-player/signaling.yaml`；用自写 Go 探针（gorilla/websocket，模拟 cg-player/cg-agent 的 WS 行为，`/tmp/player-probe`，不入库）。

1. **控制面建会话**：`POST /api/sessions {gameId:1,quality:"1080p60"}` → `session.sessionNo=CG202612130001`、`stream.wsUrl=ws://127.0.0.1:18443/ws`、`stream.token`；解码令牌 payload 为 `{sid:"CG202612130001",role:"player"}` —— 证明启动器应传 **sessionNo**（传数字 id 会 4004）。
2. **无令牌**：WS 握手 HTTP 401 `{"code":"token_invalid"}` → 播放端 `Handshake` 拿到 401 后停止重连（§1#4）。
3. **仅 player 入房**：收到 `ready{peerCount:1,iceServers:[{urls:["stun:..."],username:"",credential:""}]}`。
4. **agent + player 同房（中继）**：player 依次收到 `peer-joined(agent)`、`stream-info{...transport:"webrtc",audio:{...}}`、`offer{H264 PT=102,fmtp packetization-mode=1}`；player 回 `answer`+`ice` 后 agent 端收到；player 断开后 agent 收到 `peer-left`。
5. **4004 / 4001 / 4003**：session 不匹配 → `error{session_mismatch}` + close 4004；同角色第二路连接 → 第一路 close `4001 duplicate-role`；signaling 优雅退出 → close `4003 server-shutdown`。
6. **心跳（本轮新增能力的契约验证）**：`POST /api/sessions/2/heartbeat` 带 demo JWT + `{"rttMs":8.2,"fps":59.8,"bitrateKbps":15000,"packetLoss":0}` → `{code:0,data:{remainingSeconds:1800,shouldStop:false}}`，会话 `lastRttMs=8.2/lastFps=59.8/lastBitrateKbps=15000` 落库；错误 JWT → HTTP 401；随后每 10 秒心跳持续 110 秒共 12 次全部 `code=0`，会话保持 `status=running`、`usedSeconds=110`、`billedCents=12`（对照组：不发心跳的会话在 95 秒时 `status=closed`、`lastError=心跳超时自动结算`）。

### 3.5 未能在本机验证（必须 Windows 实机）

- `app.cpp` / `render` / `input` / `audio` 依赖完整 Windows SDK，本机没有可用的 windows.h 桩，**未做整文件 -fsyntax-only**；这几处只做了逐行走查与局部逻辑（配置解析、心跳参数）原生自检。
- libwebrtc M120 头文件/`webrtc.lib` 真实签名与链接（桩只能保证“按 M120 写的调用形状自洽”）；
- answer SDP 的实际内容（H264 PT、fmtp、rtcp-fb、`a=sctp-port`）；建议用 `cloudgame/web-player` 做对照真值；
- D3D11VA 硬解/回读、D3D11 交换链 tearing/letterbox、Raw Input（含 `WM_INPUT` 生命周期）、WASAPI 共享模式；
- 心跳的 WinHTTP 传输（本机只做了语法检查与等价 curl 契约验证）。

## 4. 仍存问题与风险

| 级别 | 问题 | 说明 / 建议 |
|---|---|---|
| P0（跨组件） | 心跳参数还没有启动器传入 | 播放端已支持 `--control/--control-token/--session-id`，但 client-win 拉起播放器时仍只传 signaling/session/token。**在 client-win 传入这三项之前，Windows 会话仍会在 90 秒后被控制面自动结算**。 |
| P1 | ICE failed 后只清理、被动等 agent 新 offer | agent 侧已实现 failed 重建并发 offer，但若对端未重建（或 offer 丢失），播放端会永久停在“等待新的 offer”。建议后续加“N 秒无新 offer 则主动断开 WS 触发重连”，或协议新增 `request-offer`（需跨端评审）。 |
| P1 | WebRTC 零拷贝未做 | 硬解帧回读到 NV12（GPU→CPU）再上传纹理（CPU→GPU），1080p60 可用但延迟/带宽有优化空间；`CG_ZERO_COPY` 仍是空开关。 |
| P1 | D3D11 设备丢失 / ResizeBuffers 失败无恢复 | `Resize` 先释放 RTV 再 `ResizeBuffers`，失败则 `render_target_` 为空、后续 `DrawVideo` 一直返回 false（黑屏但不退出）。建议失败时标记设备丢失并重建交换链/退出。 |
| P2 | 输入坐标语义与 agent 不一致 | 播放端归一化到**客户区**，agent 用 `MOUSEEVENTF_VIRTUALDESK` 映射整个虚拟桌面；多显示器/非等比窗口会错位。需在 `docs/protocol.md` 明确“相对单输出”，或 agent 改用输出区域。 |
| P2 | UDP 回退音频固定 +200ms 延迟 | WASAPI 共享模式 200ms 缓冲且每轮把可用空间填满，几乎每轮都 `underruns++`；建议先攒 40~60ms 再填充。 |
| P2 | `AudioPlayer::Snapshot()` 读 `ring_size_` 非原子 | 主线程与音频线程的数据竞争（只影响叠层显示，无崩溃风险）；可改 `std::atomic<size_t>`。 |
| P2 | UDP 回退帧号单调判断 | agent 进程重启但 WS 未断（理论窗口）时新 `frame_id` 从 0 开始会被当作旧帧丢弃；正常路径 WS 断开已重建接收端，风险低。 |
| P2 | `recvFps` 语义 | 用“解码完成帧数”近似，丢帧时与 RTP 收包帧率不同；如需精确可读 `RTCInboundRtpStreamStats.frames_received`。 |
| P2 | 未实现项 | 手柄/触摸输入、`--udp-port` 固定端口、wss/TLS、音频设备选择、独占全屏（README 已列）。 |

## 5. 建议的实机联调顺序（Windows）

1. 先只跑 `-DCG_TRANSPORT=udp` 构建，确认信令、UDP 握手、解码、渲染、输入、丢失键释放（不依赖 libwebrtc）。
2. WebRTC 构建：抓 offer/answer 文本，确认 `m=video` 的 H264 PT 与 `packetization-mode=1`、`a=sctp-port`、`input/input-fast` 出现在 offer；用 web-player 当对照。
3. 观察 `player.log`：`WebRTC 使用解码器：h264(d3d11va)`、ICE connected、首帧、`stats` 无异常；F1 叠层核对 FPS/码率/RTT/丢包。
4. 断线用例：kill signaling（4003 重连）、kill agent（peer-left → agent 重启发新 offer）、拔网线（ICE failed → 预算内重建）、令牌过期（401 停止重连）。
5. 心跳用例：带 `--control/--control-token/--session-id` 启动，控制面应每 10 秒 `lastHeartbeatAt` 更新、逐分钟扣费；`shouldStop` 时播放器发 bye 退出。

## 6. 附录：本次使用的临时工具（未入库）

| 路径 | 用途 |
|---|---|
| `/tmp/cg-webrtc-stub/` | M120 libwebrtc 桩头文件（32 个 include 路径 + 单头声明） |
| `/tmp/cg-ffmpeg-stub/`、`/tmp/cg-ffmpeg-legacy/` | FFmpeg 7 / 6.0 最小桩 |
| `/tmp/player-config-test/` | 心跳参数组合自检 |
| `/tmp/player-probe/` | Go WS 探针（player/agent/dup/badhello/unauth 模式） |
| `/tmp/audit-player/` | 临时 control/signaling 配置、数据库、日志、令牌 |
