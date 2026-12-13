# 实例 agent 复检报告（cloudgame/agent）

> 快照：2026-12-13 15:5x（工作区，含并行任务改动）。范围：`cloudgame/agent/**`（C++17 / Windows）。
> 约束：只改本目录；HTTP/WS 契约只做追加（`stream-info` 增加 `host`，stats 字段不变）；
> 未做 Windows 实编，所有语法检查基于 macOS 上的 **M120 桩**（见 §4）。
> 验证结论分三类：**代码路径确认** / **主机侧逻辑测试** / **需 Windows 实机**。
>
> **后续修复（2026-12-13）**：WebRTC 音频已改用标准 `CreateAudioSource/CreateAudioTrack` + 内置 ADM，
> 不再使用 ExternalAudioTrack sink；节点侧用 VB-Cable 把系统声路由到默认录音设备。Windows 实机仍需验证。

## 0. 结论摘要

| # | 焦点功能 | 结论 |
|---|---|---|
| 1 | offer SDP 是否含 H264（payload/rtcp-fb/profile-level-id）且优先于 VP8 | 代码路径成立：编码器工厂只广告 H264（两个 profile），WebRTC 因此只产出 H264 PT；fmtp 带 `profile-level-id` + `packetization-mode=1`。**新增 offer 自检日志**，运行时可直接看到 PT 顺序/fmtp/rtcp-fb/`m=application`。 |
| 2 | answer/ice 接线 | 通。`offer/answer/ice` 经 App↔ITransport 原样收发；`sdpMid/sdpMLineIndex` 与 player 一致；answer 在 signaling 线程应用，候选在同一个 FIFO 里随后应用。 |
| 3 | DataChannel 创建时机 | 正确：`input`/`input-fast` 在创建 PeerConnection 时（**CreateOffer 之前**）建好，offer 带 `m=application`；本轮新增 SDP 自检把 `sctp-port` 打进日志。 |
| 4 | UDP 回退顺序 | 通（代码路径）：CMake 找不到 libwebrtc → 自动 OFF + 告警；`CG_TRANSPORT=webrtc` 但未启用 → 回退 udp；运行期 `--transport udp` → ready 后绑端口 → `stream-info{host,udpPort}` → 等 `client-ready` → `SetPeerAddress` → 启动媒体。新增 `stream-info.host`（player 已读取该字段）。 |
| 5 | peer-left / ICE 重建 | 已修一处真 bug：同角色旧连接被顶替时 hub **不会**补 `peer-left`，agent 收到新的 `peer-joined` 却因 `offer_created` 幂等而忽略，新播放端要等旧 PC ICE 超时（约 30s 黑屏）。现在 `peer-joined` 且上一轮会话仍 active 时先 `OnPeerLeft()` 再重建并发新 offer。ICE `failed` 的 1s/2s/4s 退避重建保留（最多 3 次）。 |
| 6 | 输入 22 字节与绝对坐标 | 通。`wire.h` `static_assert(sizeof(InputEvent)==22)`；一批可含多个事件；绝对坐标 `MOUSEEVENTF_ABSOLUTE|VIRTUALDESK`（0..65535）。修复：坐标越界钳位；优先使用 player 放在 `x` 里的 Raw Input 扫描码，并用“按下时实际注入的扫描码”回放抬起（非 US 布局不再粘键）。 |
| 7 | 音频 PCM 喂 WebRTC | **未通（已知限制，未修）**。`ExternalAudioTrack::AddSink` 的 sink 计数恒为 0：本地 WebRTC 发送端的音频来自 ADM/recording，不会调用 `AudioTrackInterface::AddSink`。现有代码在 1s 后 WARN“尚未注册音频 sink”。彻底修复需要自定义 `AudioDeviceModule`（把 PCM 从 `AudioTransport::RecordedDataIsAvailable` 注入），属于大改，本次不做。 |
| 8 | stats 契约 | 修复两处真问题：①`OnVideoFrameSent` 从未被调用，`totalFrames/keyframes` 恒 0，退出日志“发送 0 帧”；②`audioKbps` 用 PCM 字节数算，恒 ≈1536kbps（实际 Opus 64kbps）。现在由 `TransportStats.frames_sent/bytes_sent/keyframes/audio_kbps` 每秒回填；UDP 音频单独计数，WebRTC 音频取不到编码字节数时报 0（宁缺勿错）。 |
| 9 | 1MiB 限制 | 通。`net/ws_client.cpp` 单帧与分片累计都限制 1 MiB，与 signaling `maxMessageSize = 1<<20` 对齐；协议里最大的消息是 SDP，远小于上限。 |
| 10 | 关闭码 | 通（与 signaling 对齐）。4001（同角色互踢）/4004（协议/hello 错误）标记 fatal 并停止重连；4002/4003 由上层退出（本项目的 agent 语义是“断线即退出，由会话管理器重启”）；HTTP 401/403 握手失败也按 fatal 处理。 |

## 1. 功能清单与验证方式

### 1.1 信令与生命周期
- `hello` → `ready`：`HandleReady` 解析 `peerCount` 与 `iceServers`（数组/字符串 url 都支持），与 signaling `readyPayload` 字段一致。
- `peer-joined` 早于 `ready`：`peer_joined_pending_` 记录，ready 后补做（`StartTransport` 之前不会丢）。
- `ready` 时对端已在房（`peerCount>=2`）：主动进入会话；WebRTC 发 offer，UDP 等 `client-ready`。
- 握手超时：Run 循环每 500ms 检查，offer 10s 无 answer / stream-info 10s 无 client-ready 会 WARN（不静默互等）。
- `bye`/`error`/WS 断开：`RequestQuit` → 停媒体 → 停传输 → 进程退出。
- **修复**：`WsClient::Start` 参数错误（如 `wss://`、URL 非法）原来只打日志，App 会永远停在“等待播放端”；现在立即回调 `on_closed` 退出。

### 1.2 传输与协商
- WebRTC：工厂只 `GetSupportedFormats() = {H264 64002a, H264 42e01f}` → offer 只会有 H264（不会有 VP8），满足“H264 优先于 VP8”（实际是唯一）。
- 每次 offer 生成后执行 `LogOfferSdp`：输出
  `offer SDP 自检（N 字节）：视频 PT 顺序=[96(H264),97(H264)]，H264 fmtp=[profile-level-id=64002a;...]，rtcp-fb nack=1/pli=1，m=application=1 sctp-port=5000`；
  缺 H264 / 缺 fmtp / 缺 nack+pli / 缺 `m=application` 分别 ERROR/WARN。
- 协商完成后重新下发 `--fps`（`RtpEncodingParameters::max_framerate`）；建 PC 时 `SetBitrate(start=max=目标, min=目标/4)`。修复“WebRTC 不受 `--bitrate/--fps` 控制”的 P1。
- `peer-left`：停媒体（先 join 采集/发送/音频/统计线程）→ 关 PC、复位 `offer_created`，工厂/线程保留；下次 `peer-joined` 重建。
- 对端被顶替（无 peer-left）：见 §0-5 修复。
- ICE `failed`：指数退避重建（1/2/4s，最多 3 次），每次重建发新 offer（player 收到新 offer 会重建接收端并应 answer）；超过 3 次 `on_closed`。
- ICE `closed` 不视为致命（本端 Teardown/重建也会触发），复位 offer 标记。

### 1.3 UDP 回退（bring-up）
- 顺序：`StartTransport` 绑定 `--udp-port`（0=系统分配）→ `stream-info{host, udpPort}` → player `client-ready{host,port}` → `SetPeerAddress` → 启动采集/发送。
- 分片：16B 大端头 + 载荷 ≤1184B，总长 ≤1200B；首片带 flags，末片带 `kFlagEndOfFrame`。
- `--transport udp` 下 `--zero-copy` 被忽略并提示（UDP 只吃 CPU NV12）。
- 音频：WASAPI → 48k/2ch/S16 → 20ms 分帧 → Opus 64kbps → UDP；`stream-info.audio` 如实下发（`--no-audio` 时为 null）。

### 1.4 采集 / 编码
- DXGI Desktop Duplication；锁屏/分辨率切换 `DXGI_ERROR_ACCESS_LOST` 后重建（最多 10 次，间隔 300ms）；HDR/10bit 桌面明确报错。
- GPU 路径（`--zero-copy` + webrtc）：BGRA→NV12 VideoProcessor，环形缓冲 8 帧；回读与 Blt 共用 `D3d11ImmediateContextMutex`。**仍无 fence/引用计数**，编码积压时环形纹理可能被覆盖，默认关闭，联调建议 `--no-zero-copy`。
- CPU 路径：staging + swscale（BGRA full → NV12 BT.709 limited）。
- NVENC：h264_nvenc，CBR、无 B 帧、GOP=2×fps、preset p1、tune ull、delay=0、`AV_CODEC_FLAG_GLOBAL_HEADER` 关闭（SPS/PPS 随 IDR 走 Annex-B）。
- 修复：`InitEncode` 里 `std::min(int, uint32_t)` 模板推导失败（MSVC C2782 / clang 报错），加显式 cast。

### 1.5 输入
- 22 字节 `InputEvent`（`#pragma pack(1)` + static_assert）；一帧多事件按 22 字节切分；尾部不足一个事件时忽略。
- 键盘：扫描码注入（`KEYEVENTF_SCANCODE`），扩展键补 `KEYEVENTF_EXTENDEDKEY`；优先用 player 放在 `x` 的 Raw Input 扫描码（非 US 布局/多媒体键更准），否则 `MapVirtualKeyW`。
- 鼠标：绝对坐标 + `VIRTUALDESK`（0..65535 → 整个虚拟桌面），越界钳位；相对移动走 `MOUSEEVENTF_MOVE`；滚轮 120 倍数；X1/X2。
- 防粘键：`peer-left`/焦点丢失/退出时释放所有按下的键与鼠标键（现在用按下时记录的扫描码回放）。
- 线程安全：`InputInjector` 内 `mutex_` 串行化 WS 线程与 WebRTC DataChannel 线程。

### 1.6 音频
- WASAPI 回环：默认渲染设备，支持 PCM/float、8/16/32bit；事件驱动；设备变化/失效自动重建；静音不发包（player 需容忍空档）。
- UDP：Opus 20ms/64kbps/CBR/FEC。
- WebRTC：见 §0-7，**PCM 未真正进入 RTP**，日志有一次性 WARN。

### 1.7 统计
- 每秒一条 `stats{type,side:"agent",fps,bitrateKbps,captureMs,encodeMs,queueMs,rttMs,queueDepth,droppedFrames,audioKbps,keyframes,totalFrames,targetFps,t}`。
- `fps/bitrateKbps` 取传输层统计（UDP 分片计数 / WebRTC 编码回调计数）；`captureMs/queueMs` 采集侧；`encodeMs` 编码侧；`rttMs` 由 ping/pong 测得。
- 累计值（`totalFrames/keyframes`）现在真实可用；退出日志“发送 N 帧/关键帧”随之正确。
- `droppedFrames` 仅统计采集队列满丢弃（WebRTC 内部丢帧不计）。

### 1.8 限制与关闭码
- WS：客户端掩码、分片、ping/pong、1MiB 上限、握手 `Sec-WebSocket-Accept` 校验、指数退避。
- 4001/4004 fatal；4002/4003 与普通断线都由上层退出（会话管理器重启）。
- HTTP 401/403 握手失败 fatal（令牌失效不再无限重连）。

## 2. 本次修复（文件:行）

| 文件:行 | 问题 | 修法 |
|---|---|---|
| `cloudgame/agent/src/transport/webrtc_encoder.cpp:122` | `std::min(int, uint32_t)` 模板推导失败，MSVC C2782 / clang 直接报错（真实编译错误） | 显式 `static_cast<int>(maxBitrate)` |
| `cloudgame/agent/src/transport/webrtc_transport.cpp:62` | 自定义 `VideoTrackSource` 初始状态是 `kInitializing`，未置 kLive | 构造时 `SetState(webrtc::MediaSourceInterface::kLive)` |
| `cloudgame/agent/src/transport/webrtc_transport.cpp:423,487,525` | `CG_LOG_*("%s", RTCError::message())` 把 `std::string` 传进可变参（UB，运行期崩溃/乱码） | 全部改 `.c_str()` |
| `cloudgame/agent/src/transport/webrtc_transport.cpp:419,459,468-491,901` | `--bitrate/--fps` 对 WebRTC 不生效（默认起始几百 kbps、30fps） | 建 PC 后 `SetBitrate(min/max/start)`；`video_sender->SetParameters(max_framerate)`；answer 落地后再下发一次 |
| `cloudgame/agent/src/transport/webrtc_transport.cpp:518` + 新增 `transport/offer_sdp_check.{h,cpp}` | offer 里到底有没有 H264/fmtp/rtcp-fb/DataChannel 只能靠抓包猜 | 纯字符串自检，每次 offer 打一条 INFO/WARN（可在主机侧测试） |
| `cloudgame/agent/src/transport/webrtc_transport.cpp:511-518` | `desc` 在 `pc` 为空（建连/关闭竞态）时泄漏 | 显式 `delete desc` 并返回 |
| `cloudgame/agent/src/app.cpp:457-482` | 对端被顶替但无 `peer-left` 时忽略 `peer-joined`，黑屏 ~30s | 上一轮会话仍 active 时先 `OnPeerLeft()` 再 `OnPeerJoined()`，重建 PC 重新协商 |
| `cloudgame/agent/src/app.cpp:372` + `net/ws_client.{h,cpp}:394,745` | `stream-info` 缺 `host`，player 只能从信令地址猜 agent 的 UDP 出口 | `getsockname` 记录出口 IPv4，`stream-info` 追加 `host`（只加字段） |
| `cloudgame/agent/src/app.cpp:703,749` + `transport/transport.h` + `metrics.*:39-49,84` + `udp_transport.cpp:179,227` | `totalFrames/keyframes` 恒 0；`audioKbps` 把 PCM 字节当码率（恒 ≈1536） | `TransportStats` 增加 `frames_sent/audio_kbps`；UDP 音频单独计数；Metrics 用传输层累计值；WebRTC 音频未知报 0 |
| `cloudgame/agent/src/net/ws_client.cpp:229-236` | `--signaling` 参数非法（含 `wss://`）时进程静默挂住 | 解析失败立即回调 `on_closed` |
| `cloudgame/agent/src/input/input_injector.cpp:117-135,155` | 只按 VK 反推扫描码，非 US 布局/多媒体键失配；绝对坐标越界不设防 | 优先用 player 的扫描码；坐标 0..65535 钳位 |
| `cloudgame/agent/src/input/input_injector.cpp:218-236` + `.h:50` | 注入用 player 扫描码、释放用本机 MapVirtualKey，可能粘键 | `pressed_keys_` 改为 `VK → 实际扫描码`，释放时原样回放 |
| `cloudgame/agent/src/audio/wasapi_loopback.cpp:303` | `AV_CHANNEL_LAYOUT_STEREO` 宏含 C99 指定初始化器，MSVC `/std:c++17` 报 C7555 | 改 `av_channel_layout_default(&out_layout, 2)` |

> 刻意**没做**的两件事：① WebRTC 音频自定义 ADM（大改，见 §3-P0-1）；② 把 H264 baseline 格式从 offer 中删掉（会影响浏览器互操作，先记录为 P1）。

## 3. 仍存问题与风险

### P0（功能确实不完整）
1. **WebRTC 音频不通**：`ExternalAudioTrack` 的 sink 永远为 0（`AudioRtpSender` 不注册 sink），PCM 只到内存。`stream-info.audio` 仍声明 opus，播放端会显示“有声”但实际静音。修复路径：实现自定义 `AudioDeviceModule`（或确认目标 milestone 的 `AudioSourceInterface` sink 机制并改用它）；工作量大，需实机联调，本次只保留一次性 WARN。
2. **M120 API 断言未经真实头文件验证**（编译期风险，按可能性排序）：
   - `H264PacketizationMode::NonInterleaved` 枚举名（stub 按此写的；若 M120 是 `kNonInterleaved` 则编不过）；
   - `PeerConnectionInterface::BitrateSettings` / `RtpEncodingParameters::max_framerate` / `SetBitrate` / `RtpSenderInterface::SetParameters` 的字段与返回类型；
   - `AudioSourceInterface` 是否还有额外纯虚方法（如 `options()`）；
   - `CreateVideoTrack(id, VideoTrackSourceInterface*)` 形参、`CreatePeerConnectionFactory` 10 参、`api/data_buffer.h` 路径；
   - `CodecSpecificInfo` 的 union 初始化、`VideoFrameBuffer::Type` 枚举值。
   这些都需要在 Windows + 真实 M120 头文件上编一次确认（见 §4.3）。

### P1（联调会踩）
3. offer 里的 H264 第二个格式 `42e01f`（Constrained Baseline 3.1）与实际码流（NVENC 固定 High profile）不一致；若播放端选中该 PT，SDP 声明与码流 SPS 不符。建议二选一：让 `CreateVideoEncoder` 按 `SdpVideoFormat` 设 NVENC profile/level，或删掉 baseline 格式。
4. `profile-level-id=64002a` 固定 level 4.2：默认 1080p60 正确，但 2K/4K/144fps 档位下实际 level 更高（4K144 需 5.1+），SDP 声明偏低。播放端一般忽略，但不是严格正确。
5. `--fps` 通过 `RtpSender::SetParameters(max_framerate)` 下发；不同 milestone 可能只影响编码配置而不影响 allocator。需实机看 `stats.fps`/`encoder SetRates` 日志确认。
6. 恢复期噪声：ICE 重建/对端重入房时，旧 answer 可能先到并被应用到新 PC，`SetRemoteDescription` 失败（有 ERROR 日志），随后新 answer 生效。可接受，但不是零噪声。
7. `stream-info.host` 是 `getsockname` 得到的内网/宿主地址；跨 NAT 时仍不可达（UDP 段本就只做局域网 bring-up）。

### P2（已知/记录）
8. 零拷贝环形缓冲 8 帧仍无 fence，编码积压会被覆盖（默认关闭；`--no-zero-copy`）。
9. WebRTC 视频帧时间戳用 `PushFrame` 时刻而非采集时刻，队列等待会引入 RTP 时间戳抖动（<1 帧）。
10. `stats.audioKbps` 在 WebRTC 模式恒 0；`droppedFrames` 不含 WebRTC 内部丢弃。
11. agent 把“WS 断开”当致命（退出由会话管理器重启），所以 `WsClient` 的指数退避重连只在 fatal 判定前短暂生效；两套语义并存但符合现有运维模型。
12. `frame_queue` 的缓冲池（`AcquireBuffer/Recycle`）实际未接入采集侧，1080p60 每帧仍会分配 ~3MB（性能项，未改）。
13. `AdaptiveController` 只有接口，没有接入 transport-cc / `SetTargetBitrate/SetTargetFps` 调用方（自适应未闭环）。
14. `--log-level` 只认 debug/warn/error，其它值静默按 info；`wss://` 仍被 config 接受但在 WsClient 才拒绝（现在会明确报错退出）。
15. “UDP 回退”只发生在**编译期**（找不到 libwebrtc 自动 OFF）与显式 `--transport udp`；WebRTC `Start()` 失败（工厂/线程/PC 创建失败）会直接 `RequestQuit`，不会运行期自动降级到 UDP。这是现有语义，未改。

## 4. 验证

### 4.1 M120 桩 -fsyntax-only（macOS，无 Windows 实编）

桩目录（仓库外，便于复核/重建）：`/tmp/cg-agent-stub`（Win32/winsock/D3D11 + libwebrtc M120 形状），
D3D11 复用 `/tmp/cgstub/d3d11.h`。命令模板：

```bash
cd /Users/he/devops/go-docker-manage
clang++ -std=c++17 -fsyntax-only -Wall -Wextra \
  -I/tmp/cg-agent-stub -I/tmp/cgstub -Icloudgame/agent/src -Icloudgame/protocol \
  -DCG_ENABLE_WEBRTC=1 -DCG_ZERO_COPY=1 -DNOMINMAX -DWIN32_LEAN_AND_MEAN -DUNICODE -D_UNICODE \
  <file.cpp>
```

已通过（0 error / 0 warning）：`app.cpp`、`net/ws_client.cpp`、`metrics/metrics.cpp`、
`transport/udp_transport.cpp`、`transport/webrtc_transport.cpp`、`transport/webrtc_encoder.cpp`、
`transport/offer_sdp_check.cpp`、`transport/d3d11_video_frame_buffer.cpp`、`input/input_injector.cpp`、
`config.cpp`、`util/mini_json.cpp`、`adapt/quality_tiers.cpp`（`app.cpp` 另以 `CG_ENABLE_WEBRTC=0` 验证过）。

这一步抓到并修掉了 3 个真实编译级问题：`std::min` 类型冲突、`RTCError::message()` 可变参 UB、
`AV_CHANNEL_LAYOUT_STEREO` 的 C99 指定初始化器（MSVC C++17）。

未覆盖：`capture/dxgi_capture.cpp`、`audio/wasapi_loopback.cpp`、`encode/nvenc_core.cpp`、
`audio/opus_encoder.cpp`、`util/log.cpp`、`util/win_util.cpp`、`net/udp_sender.cpp`（需要完整
Windows SDK / FFmpeg / Opus 头，本机没有；这些文件本轮只做只读审查）。

### 4.2 主机侧逻辑测试（JSON / stats 契约 / SDP 自检 / 档位）

`/tmp/cg-agent-test/test_main.cpp` 链接 `mini_json.cpp + metrics.cpp + quality_tiers.cpp + offer_sdp_check.cpp`
（Windows 专有的 `win_util`/`log` 用最小实现替换），断言：

- `sizeof(MediaHeader)==16`、`sizeof(InputEvent)==22`（编译期）；
- ready JSON（iceServers 数组/字符串）解析、非法 JSON 拒绝、字符串转义往返；
- stats JSON：`type/side/fps/bitrateKbps/audioKbps/captureMs/encodeMs/queueMs/rttMs/queueDepth/droppedFrames/keyframes/totalFrames/targetFps/t` 全部符合协议；窗口重置后 `droppedFrames=0`、累计值不重置；
- offer 自检：H264×2 + rtx + fmtp + `nack/nack pli` + `m=application/sctp-port:5000` → 全部识别；VP8 排在 H264 前 → 能识别顺序；只有 VP8 → 判定缺 H264；空 SDP 不崩溃；
- 档位表（5 档、NearestTier、越界）。

结果：`ALL PASS`（EXIT 0）。

```bash
clang++ -std=c++17 -O0 -Wall -Wextra -o /tmp/cg-agent-test/run \
  /tmp/cg-agent-test/test_main.cpp \
  cloudgame/agent/src/util/mini_json.cpp cloudgame/agent/src/metrics/metrics.cpp \
  cloudgame/agent/src/adapt/quality_tiers.cpp cloudgame/agent/src/transport/offer_sdp_check.cpp \
  -Icloudgame/agent/src -Icloudgame/protocol && /tmp/cg-agent-test/run
# ALL PASS
```

### 4.3 必须在 Windows 实机验证（如果假设不成立就是 P0）

1. 真实 M120 头文件编译（§3-P0-2 全部条目）+ CRT 与 `webrtc.lib` 一致（`CG_MSVC_STATIC_RUNTIME`）。
2. 抓 agent.log 的 `offer SDP 自检…`：确认 `视频 PT 顺序=[…H264…]`、`profile-level-id=64002a`、
   `rtcp-fb nack=1/pli=1`、`m=application=1 sctp-port=5000`；对照 web-player（浏览器）能收到画面。
3. WebRTC 音频：看 `WebRTC 尚未注册音频 sink` 是否出现；若出现即 §3-P0-1 未解。
4. `--fps/--bitrate` 是否真的生效：看 `WebRTC 码率区间`、`WebRTC 视频帧率上限` 日志 + `stats.fps/bitrateKbps`。
5. 断线场景：关 player → agent 收到 peer-left 停媒体；player 重连（含同角色互踢、无 peer-left）→
   看 `对端重新入房（未收到 peer-left）` 与新 offer；ICE 失败 → 1/2/4s 重建日志。
6. 输入：非 US 布局（德语/法语）按键、右侧 Alt/Ctrl、方向键、中键/滚轮、Alt+Tab/Win；
   焦点丢失后无粘键；绝对坐标在双屏/缩放下与画面一致（`VIRTUALDESK` 映射的是整个虚拟桌面）。
7. 采集：锁屏/解锁恢复；HDR 桌面明确报错；独占全屏采不到（预期）。
8. WASAPI：切换默认音频设备 → “默认音频设备发生变化，重建回环采集”；静音时无包。
9. 关闭码：4001/4004 实际值；401 令牌失效的退出路径；4003 服务重启后的行为。
10. 1MiB：构造接近 1MiB 的 SDP/文本帧，确认 agent 不因边界误判断开。

## 5. 建议后续顺序

1. Windows 上先编过 + 抓一次 offer SDP（§4.3-1/2）——决定是“编不过”还是“协商不对”。
2. 若音频是验收项：实现自定义 ADM（P0-1）；否则在 `stream-info`/文档里明确“WebRTC 模式音频即将支持”。
3. 处理 H264 baseline / level 声明（P1-3/4），二选一：按 format 建编码器，或只广告实际能产的格式。
4. 零拷贝 fence/引用计数（P2-8）与帧时间戳（P2-9）放到实机联调后再说。
