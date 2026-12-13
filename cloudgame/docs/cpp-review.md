# Windows C++ 双端（agent / player）跨端一致性审查

> 范围：`cloudgame/protocol/wire.h`、`docs/protocol.md`、`docs/vrtc-design.md`、`cloudgame/agent/**`、`cloudgame/player/**`、`app/signaling/**`（信令侧只读，用于对齐契约）。
> 方式：只读代码审查 + 与 signaling/control 的实际下发字段逐项比对，未修改任何业务源码。
> 快照：2026-12-13 12:20 工作区。审查期间 `agent/src/**`、`player/src/**` 行号仍在小幅漂移（并行修改中），引用位置以**函数名 + 行号**给出，行号误差约 ±20 行。

## 0. 结论摘要

**当前不具备“开箱即可联调”的条件，但 WebRTC 首连路径基本接线完成。**

已经对齐、可以直接依赖的部分：

| 契约点 | 结论 |
|---|---|
| `hello` / `ready` 字段 | 两端都用 `sessionId`+`role`+`client`；signaling `readyPayload` 带 `peerCount`+`iceServers`，agent `HandleReady` 解析 `peerCount`/`iceServers`，player 解析 `iceServers`（支持对象数组 / 字符串数组 / 空数组），与 `config.IceServer{urls,username,credential}` 完全一致。 |
| `peer-joined` / `peer-left` | hub 只向**已在房**的一方广播；agent 在 `HandlePeerJoined` 里起协商，player 只更新状态并等 offer，方向正确。 |
| `ping`/`pong` | 两端都回带 `t`，agent 3s 一次、player 2s 一次；`t` 用 `WallMs()`，没有混用单调时钟。 |
| 输入线格式 | `InputEvent` `#pragma pack(1)` 双向 `sizeof == 22`（`wire.h:76`）；player 用 `flags` 语义（kInputDown/Up/Relative）、`code` 为 VK、`x/y` 0..65535，agent 的 `InputType` 分派与 `kFocus` 释放逻辑一致。 |
| `stream-info.audio` | agent `audio=false` 时发 `"audio": null`，player 用 `is_object()` 判断，不会把 null 当对象解引用。扩展字段（profile/gop/transport/zeroCopy/encoder/agentVersion）player 忽略。 |
| `stats` JSON | player 发 `fps/bitrateKbps/rttMs/jitterMs/packetsLost/decodeMs/renderMs/queueMs/recvFps`，agent `Metrics::OnPeerStatsJson` 按同名键读取；agent 发 `captureMs/encodeMs`，player 按同名读取。 |
| UDP 媒体包 | `MediaHeader` 16 字节、发送端全部 `hton*`（`udp_sender.cpp:146-157`）、接收端先 `ntohs(magic)` 校验再逐字段 `ntoh*`；分片载荷 1184 字节、总长 ≤1200，与 `wire.h` 常量一致。 |
| 关闭码 | signaling 侧 4001/4002/4003/4004 映射正确（`handler/ws.go:33-38`）；player 对 4001/4004 停止重连、4003 退避重连，行为符合 README。 |
| DataChannel | 由 agent 在 `CreateOffer` **之前**创建 `input`（可靠）/`input-fast`（`maxRetransmits=0`，无序），player 在 `OnDataChannel` 按 label 分流，未知 label 保留不关，符合设计。 |

阻塞联调的问题集中在 **UDP 回退链路的握手顺序**、**零拷贝路径的 D3D11 并发**、**断线无法重建**、**输入注入的跨线程竞争**，以及 Windows 上 libwebrtc 头文件/CRT 版本必须先实机确认（见第 4 节）。修掉 P0 后，WebRTC 首连（agent 后连、过程中不断线、单显示器、`--no-zero-copy`）有望跑通。

## 1. P0 阻塞项（必须改）

### P0-1 UDP 回退链路：agent 先进房时握手永久挂起（连不上）

- **位置**：`cloudgame/agent/src/app.cpp:280`（`SendStreamInfo()` 只在 `HandleReady` 调一次）、`agent/src/app.cpp:411-421`（`HandlePeerJoined` 的 UDP 分支什么都不做）；`cloudgame/player/src/app.cpp:370`（只有收到 `stream-info` 才置 `stream_info_pending_`）、`player/src/app.cpp:466-468` + `:556`（`StartUdpMedia` 才发 `client-ready`）；`app/signaling/internal/hub/hub.go:249-268`（无对端时 `Relay` 返回 `ErrNoPeer`，消息被丢弃）。
- **现象**：agent 先连、player 后连（最常见的运维顺序）。agent 在 `ready` 时把 `stream-info` 发给空房间 → hub 丢弃；player 入房后只收到 `peer-joined`（role=agent），**永远收不到 `stream-info`**，因此不会发 `client-ready`；agent 在 UDP 模式下只等 `client-ready`，不会推流。双方各自停在“等待播放端…”/“等待 agent 的 offer / stream-info”，没有任何超时兜底。日志会稳定复现该组合。
- **根因**：`stream-info` 被当成“入房即广播”，但信令只做房间内转发、不缓存消息；agent 没有在 `peer-joined` 时补发，player 也没有重试 `client-ready`。
- **修法**（最小改动）：
  1. `App::HandlePeerJoined` 里补 `SendStreamInfo();`（两个分支都补，UDP 和 WebRTC 都受益：player 的叠层分辨率/码率本来就依赖它）；
  2. `App::HandlePeerJoined` 的 `kUdp` 分支同时 `StartMedia()`（当前只有 `kWebRtc` 分支启动媒体）；
  3. player 侧 `Tick()` 里对 `stream_info_pending_` 加 3s 重试（记录 `last_stream_info_us_`），或在收到 `peer-joined(agent)` 且 `!stream_started_` 时主动再等一轮；
  4. 建议 signaling 在 `ready.peerCount >= 2` 时给**新入房**的一方补一条 `peer-joined(peer.role)`，让两端都能用“对端已存在”触发重发，而不是依赖各自的 `peerCount` 分支。

### P0-2 WebRTC：offer 只发一次 + ICE 失败直接退出 → 一次抖动就黑屏且不可恢复

- **位置**：`cloudgame/agent/src/transport/webrtc_transport.cpp:369-372`（`offer_created` 置 true 后永不复位）、`:652-656`（`OnPeerJoined` 只 `PostTask(CreateOfferOnSignalingThread)`，被 `offer_created` 挡住）、`:413-419`（`kIceConnectionFailed`/`kIceConnectionClosed` → `callbacks.on_closed`）；`agent/src/app.cpp:176-179`（`on_closed` → `RequestQuit` → 整个 agent 进程退出）。
- **现象**：①player 的 WS 断一次（4003 服务重启、网络闪断、切换窗口导致 30s 无数据）后自动重连并重新 `hello`，agent 收到新的 `peer-joined`，但 `offer_created` 仍为 true → 不再发 offer，player 等不到 offer，黑屏；②ICE 只要出现一次 `failed`，agent 直接退出，容器里表现为实例“莫名结束”。
- **根因**：`WebRtcTransport` 没有“会话代际”概念：`offer_created` 是进程级 latch，PC/轨道/DataChannel 也不重建；而 ICE 失败被当成不可恢复错误而不是重试信号。
- **修法**：
  1. `peer-left` 时（`app.cpp:193-196` 分支）对该传输 `Teardown()` 并复位 `offer_created`；`OnPeerJoined` 里若 `offer_created` 为 true 且 PC 已 `closed/failed`，先 Teardown 再重建；
  2. `PublishIceState` 的 `failed` 改为“重建 PeerConnection，最多 3 次，间隔 1s”，只有连续失败才 `on_closed`；`closed` 不要当作致命错误（Teardown 自己也会触发）；
  3. player 侧对应：`OnWsConnected`（`player/src/app.cpp:163-177`）已经会置 `session_restart_pending_` 重建接收端，保持该逻辑即可，但要确保新 offer 到达时旧 `WebRtcReceiver` 已被 `Stop()`（目前 `HandleOfferMessage` 只在 `!webrtc_active_` 时 `StartWebRtcLocked`，若旧 PC 还在 active 状态会复用死 PC → 同样黑屏）。

### P0-3 零拷贝路径（`CG_ZERO_COPY=ON`）：D3D11 立即上下文跨线程 + 环形纹理被覆盖（花屏/黑屏/设备挂起）

- **位置**：`cloudgame/agent/src/capture/dxgi_capture.cpp:503-515`（4 张 `nv12_ring`，采集线程每帧 `VideoProcessorBlt` 覆盖，只 `AddRef()` 不保证内容不被改写）；`agent/src/transport/d3d11_video_frame_buffer.cpp:127-138`（`GetImmediateContext`）与 `:171`（`CopyResource` + `Map`，运行在**编码/发送线程**）。
- **现象**：开启 `--zero-copy`（CMake `CG_ZERO_COPY=ON`，vendor 文档里的“全显卡”目标）后，画面间歇性撕裂/绿屏/花屏，偶发 D3D 设备丢失；帧率越高越明显。
- **根因**：①同一个 `ID3D11Device` 的 **immediate context 不是线程安全的**，采集线程（`VideoProcessorBlt`）与编码线程（`CopyResource`/`Map`）并发使用；②`nv12_ring` 只有 4 张，而帧队列深度 3 + WebRTC 编码排队，ring 回绕时上一帧的纹理还在被编码器读 → 内容被改写。
- **修法**：
  1. 给回读单独建 `ID3D11DeviceContext`（`D3D11_CREATE_DEVICE_*` 时不要共用 immediate context；或用 deferred context 并显式 `ExecuteCommandList`），保证同一 context 只在一个线程使用；
  2. ring 改成引用计数 + `ID3D11Query`(EVENT) 围栏：提交 `VideoProcessorBlt` 后插 fence，回读完成才允许该槽位被复用；或直接把 ring 扩到 ≥8 并在 `D3D11VideoFrameBuffer` 析构里归还槽位（不要按 index 轮转）；
  3. 若短期不修，把 `CG_ZERO_COPY` 默认值保持 OFF 并在 README/bringup 里标注“未联调通过”，避免误开。

### P0-4 输入注入存在跨线程数据竞争（可能崩溃 / 按键卡死）

- **位置**：`cloudgame/agent/src/input/input_injector.cpp:57-83`（`Inject` 改 `pressed_keys_`/`pressed_buttons_`/`last_seq_`/计数）、`:203-249`（`ReleaseAll` 改同一批成员）；调用方两处在不同线程：`agent/src/app.cpp:196-197`（WS 线程收到 `peer-left` → `ReleaseAll`）、`agent/src/app.cpp:330-332`（WebRTC DataChannel `on_input` → `Inject`，运行在 WebRTC network 线程）、`:120`（`RequestQuit` 里 `ReleaseAll`，可能在任意线程）。
- **现象**：WebRTC 模式下按键/鼠标同时到达或对端恰好离开时，`std::set`/`std::unordered` 状态被并发读写 → 偶发崩溃（`_Container_base` 断言/野指针）或“某个键一直按着”。WS 回退模式下 `OnWsBinary` 与 `peer-left` 都在 WS 线程，反而安全，所以问题只在 WebRTC 模式暴露，容易被误判为“WebRTC 不稳定”。
- **根因**：`InputInjector` 假定单线程，但 DataChannel 回调与信令回调天然是两个线程。
- **修法**：`InputInjector` 内加 `std::mutex`，`Inject`/`ReleaseAll`/`~InputInjector` 全部串行化（代价可忽略，注入本身是微秒级）；顺带把 `injected_events_/failed_events_/last_seq_` 也纳入锁或改 `std::atomic`。更彻底的做法是单开一个注入队列线程，所有输入只入队。

## 2. P1（影响体验/稳定性，建议同批修）

1. **WebRTC 码率/帧率完全不受 `--bitrate/--fps` 控制**：`agent/src/transport/webrtc_transport.cpp:291-302` 建 PC 时只设 ICE/语义，没有 `pc->SetBitrate(...)`；`webrtc_encoder.cpp:113-132` 用 libwebrtc 下发的 `codec_settings->startBitrate/maxFramerate`。结果是 1080p60 实际按 WebRTC 默认配置（起始码率低、`max_framerate` 通常 30）跑，config 里的 15000kbps/60fps 只在 UDP 路径生效。修法：`AddTrack` 后调 `peer_connection_->SetBitrate({start, min, max})`（用 `descriptor.bitrate_kbps`），并对 video track 设 `VideoSinkWants.max_framerate = descriptor.fps`。
2. **SPS/PPS 未填进 `CodecSpecificInfo`**：`agent/src/transport/webrtc_encoder.cpp:161-163` 只设了 `packetization_mode`。目前依赖 `h264_nvenc` 在 IDR 里带内重复 SPS/PPS（`nvenc_core.cpp:106-108` 显式关掉 GLOBAL_HEADER）。一旦驱动/FFmpeg 版本行为变化，首帧或丢包恢复后花屏/黑屏只能靠 PLI 撞运气。修法：从首个关键帧 Annex-B 里解析出 SPS/PPS 存成 `rtc::CopyOnWriteBuffer` 填 `info.codecSpecific.H264.sps/pps`。
3. **信令调用与 Teardown 竞争，极端情况下死锁**：`webrtc_transport.cpp:607-650` 的 `OnRemoteAnswer/OnRemoteIce` 只判 `signaling_thread && pc` 就去 `Invoke`；`Teardown`（`:507-549`）先 `Invoke` 再 `signaling_thread->Stop()`。若 `ice/answer` 恰好在 `Stop()` 之后到达，`Invoke` 会把任务投给已停止的线程并永久等待，随后 `App::Run` 的 `ws_.Stop()` join 住被卡的 WS 线程 → 退出时挂死。修法：加 `std::mutex signaling_mutex_`，`Teardown` 先 `closed.store(true)` 再与所有 `Invoke` 互斥；`Invoke` 前后都检查 `closed`/`thread->IsRunning()`。
4. **agent 不处理 4001/4003/4004**：`agent/src/net/ws_client.cpp:668-676` 只把关闭码拼进日志，`:294-299` 对任何断开都重连（0.5s 起、上限 10s）。同角色重复连接（4001）会让两个 agent 互相踢、无限重连；令牌失效（401 直接 HTTP 拒绝）则是无限重连 + 满屏日志。修法：照抄 player 的 `StopReconnecting()` 语义，4001/4004 停止重连并 `RequestQuit`，401 同样按致命处理。
5. **player 收不到 `answer` 等价物，但 `ice` 可能早于 remote description 落地**：`player/src/transport/webrtc_receiver.cpp:827-847` 每个候选直接 `AddIceCandidate`，失败只 WARN 丢弃。store 里没有 pending 队列。修法：`AddIceCandidate` 返回 false 时把候选压进 `pending_ice_`，在 `SetRemoteDescription` OnSuccess（`HandleOffer` 的 `CreateAnswer` 之前）统一冲刷。
6. **`--token` 缺失或 401 时 player 无限重连**：`player/src/net/ws_client.cpp:231-238` 把握手失败与网络失败同等对待（退避 0.5→5s）。运维看到的是“一直在重连”。修法：`Handshake` 区分 HTTP 401/403，回调 `on_disconnected(code=401…)`，复用 4004 的停止重连路径。
7. **两面读上限不一致**：signaling `1 << 20`（`handler/ws.go:27`）、player `1 MiB`（`net/ws_client.cpp:21`）、agent `8 MiB`（`net/ws_client.cpp:27`）。目前 SDP 远小于 1MiB 不会触发，但契约应统一为 1MiB（并同步 `docs/protocol.md`）。另外 player 的 `read_buffer_.size() > kMaxMessageSize + 64`（`:439`）会把“正好 1MiB 的消息”判成超限，建议改成 `> kMaxMessageSize + kChunkSize` 或在 `ProcessFrames` 消费后再判。

## 3. P2（可延后，但建议记录）

1. `agent/src/config.cpp:198` 允许 `wss://`，但 `net/ws_client.cpp:178-180` 直接拒绝；`BuildSignalingUrl`（`app.cpp:45-51`）不检查 URL 里是否已有 `token=`，会拼出 `?token=a&token=b`（Go 取第一个 → 401）。与 player 的 `BuildWsUrlWithToken`（会检查 `token=`）不一致。
2. `player/src/input/raw_input.cpp:170-171`：`width/height == 1` 时整数除零（窗口被拖到极小）；坐标 0..65535 是“客户区归一化”，agent 端用 `MOUSEEVENTF_VIRTUALDESK`（`input_injector.cpp:137-149`）映射到**整个虚拟桌面**，多显示器/非等比窗口下指针与画面会错位。建议协议里明确“相对单输出”或让 agent 用输出区域而不是 VIRTUALDESK。
3. player 在 `stream-info` 早于 offer 时先起 UDP 链路（`player/src/app.cpp:489-514` → `StartUdpMedia`），offer 到达后 WebRTC 接管，但 `udp_` 不会停（`HandleOfferMessage` 没调 `StopMedia`）→ 多一个空转 UDP 线程 + `client-ready` 已发给 agent（agent 在 WebRTC 模式会忽略，但会多触发一次 `OnPeerJoined`）。修法：`HandleOfferMessage` 里先 `StopMedia()` 再 `StartWebRtcLocked()`，或 `StartUdpMedia` 前判断 `offer_seen_`。
4. `agent/src/metrics/metrics.cpp:39` 的 `OnVideoFrameSent` 没有任何调用方 → 退出日志里的“发送 N 帧”恒为 0，`totalFrames` 字段也恒为 0（UDP 计数在 transport、WebRTC 计数在 EncoderCounters）。要么接入传输层回调，要么删字段避免误读。同类死代码：`adaptive_`（`app.cpp:70` 只 Configure，`AdaptiveController` 从未被调用），所以 `SetTargetBitrate/SetTargetFps`（UDP/WebRTC 都实现了）没有任何调用方——码率自适应只有接口没有闭环。
5. `agent/src/capture/frame_queue.cpp:30-51` 的缓冲池是死代码：`dxgi_capture.cpp:371-372` 直接 `frame->nv12.resize()`，`App::SendLoop` 的 `Recycle` 回收不到采集侧（`app.cpp:547`），每帧 3MB 重新分配。接上池子可省掉 1080p60 下约 180MB/s 的分配/清零。
6. UDP 音频（回退链路）200ms 缓冲且每次把 WASAPI 可用空间填满（`player/src/audio/audio_player.cpp:308-329`），几乎每轮都触发 `underruns++` 并补零：音画延迟固定 +200ms 且统计失真。建议先攒 40~60ms 再启动填充，并按剩余可读样本数 `ReleaseBuffer`。
7. `agent/src/input/input_injector.cpp:114` 用 `MapVirtualKeyW(vk, MAPVK_VK_TO_VSC)` 由 VK 反推扫描码：非 US 布局、多媒体键、`VK_PACKET` 会映射失败直接丢弃；player 明明在 `x` 里带了 Raw Input 的 `MakeCode`（`raw_input.cpp:88`）却没用。建议协议约定 `code` 同时带 VK + 扫描码（`x` 低 16 位），agent 优先用扫描码。
8. `protocol.md` 说“`stream-info` 带 `host`”，player 也读 `host`（`app.cpp:350` 附近），但 agent 从不下发 → 恒为空，只能回落到信令地址探测本地出口 IP。要么补字段，要么从协议删掉。
9. `control` 下发的会话标识是 `SessionNo`（`CG2026…`，`sessions.go:221-244`），而 agent/player 参数叫 `--session`、协议里叫 `sessionId`。运维极易把 `id` 当 `sessionId` 传 → `session_mismatch`（4004）。建议文档统一写“传 `sessionNo`”，或让 control 在下发 `wsUrl` 时同时返回 `sessionNo` 字段。
10. `agent/src/transport/d3d11_video_frame_buffer.cpp:147-169` 的 staging 纹理缓存只按宽高复用、忽略 device（`device_texture` 成员未被使用）。多设备/换分辨率后 `CopyResource` 可能跨设备失败。

## 4. 无法静态确认、必须在 Windows 实机验证的清单

按“如果假设不成立就是 P0”排序：

1. **libwebrtc milestone 头文件存在性**：`api/data_buffer.h`（`agent/src/transport/webrtc_transport.cpp:16`、`player/src/transport/webrtc_receiver.cpp:9` 都 include）、`api/video/nv12_buffer.h`（`CG_WEBRTC_USE_NV12=ON` 时 include，M120 未必有）。任一缺失即编不过。基线：确认 `CG_WEBRTC_ROOT` 下的 `api/` 目录是否真有这两个文件；没有就删 include 并改用 `api/data_channel_interface.h` / 关掉 `CG_WEBRTC_USE_NV12`。
2. **`CreatePeerConnectionFactory` 参数个数**：两端都传 **10 个**参数（末尾 `audio_processing=nullptr`）。M118+ 某些版本第 11 个参数 `AudioProcessingFactory*` 无默认值 → 编不过；同时确认 `nullptr` 的 APM 是否会让工厂返回空（两端都有判空，表现为“WebRTC 启动失败”而不是崩溃）。
3. **`RTCInboundRtpStreamStats` 字段名**：`player/src/transport/webrtc_receiver.cpp:873-920` 用了 `kind`、`frames_dropped`、`frame_width/height`、`current_round_trip_time`、`nominated`。不同 milestone 里 `kind` 曾是 `media_type`，字段一改名就编不过（stats 只影响叠层，不影响出图，但会挡住编译）。
4. **CRT 一致性**：`webrtc.lib` 与 `cg-agent/cg-player` 必须同为 `/MT` 或同为 `/MD`（CMake 选项 `CG_MSVC_STATIC_RUNTIME`）。不一致是 `LNK2038`/`LNK2001` 的常见来源。
5. **SDP 实际内容**（联调第一件事，比读代码可靠）：抓 `offer` 文本确认含 `m=video 9 UDP/TLS/RTP/SAVPF <pt>`、`a=rtpmap:<pt> H264/90000`、`a=fmtp:<pt> profile-level-id=64002a;packetization-mode=1`、`a=rtcp-fb:<pt> nack` / `ccm fir` / `goog-remb` / `transport-cc`；确认 `m=application` 带 `a=sctp-port` 且 `input/input-fast` 的 `a=dctransport` 在 offer 内（证明 DataChannel 在 offer 前创建）。用 `cloudgame/web-player`（浏览器）当对照真值，能立刻区分“agent 没发 H264”还是“player 解不了”。
6. **NVENC 是否带内重复 SPS/PPS**：`agent.log` 里没有“编码输出不是 Annex-B”只说明有起始码；用 `ffprobe` 抓一段裸流看 IDR 前是否有 SPS/PPS，或临时把 `sps/pps` 填进 `CodecSpecificInfo` 后再测花屏恢复。
7. **`SendInput` 在实际会话里可用**：agent 必须以**交互式用户会话**（session 1+）运行且不在安全桌面；游戏/客户端提权（UIPI）时注入会被静默丢弃（`SendInput` 返回 0）。另外确认 `EnableDpiAwareness`（per-monitor v2）与实际桌面缩放，避免绝对坐标偏移。
8. **DXGI 采集前置条件**：HDR/10bit 桌面会被 `IsBgraFormat` 拒绝（`dxgi_capture.cpp:495-501`），独占全屏采集不到，锁屏/UAC 会 `DXGI_ERROR_ACCESS_LOST`（已有 10 次重建重试）；无头 VM 需要假负载/虚拟显示器，否则 `CreateDuplication` 全失败。
9. **D3D11VA 解码回读**：`av_hwdevice_ctx_create(D3D11VA)` + `av_hwframe_transfer_data` 在目标 GPU/驱动上是否拿到 NV12（player 日志会打 `h264(d3d11va)` 或回退软解）；硬解帧回读在 `DecodeThreadMain`/WebRTC 解码线程各建一个 device，注意显存占用。
10. **WASAPI 回环事件驱动**：`AUDCLNT_STREAMFLAGS_LOOPBACK | EVENTCALLBACK | AUTOCONVERTPCM` 在 Win10/11 的具体音频设备上是否接受 48k/2ch/16bit（代码有回落 `GetMixFormat`，但没有回落裸 WAVEFORMATEXTENSIBLE）；静音期间不发包是预期行为，player 需容忍空档（已容忍）。
11. **关闭码真实值**：`4001` 只在 hub 判定“同角色重复连接”时下发；实际互踢/令牌失效场景（401 HTTP、`session_mismatch` 的 4004）要实测一遍，确认 agent 修正后的停止重连策略不会误判。
12. **时钟基准**：`win::NowUs()` 用 `steady_clock`（单调），WebRTC 侧 `set_timestamp_us` 期望微秒单调值——理论上正确，但建议抓一次 `getStats` 的 `frames_decoded` 增长确认没有因时间戳异常被判为重复帧丢弃。

## 5. 建议的修复顺序

1. P0-1（UDP 握手补发）——10 行以内，先让回退链路可用；
2. P0-4（输入锁）——1 个 mutex，消掉最危险的 UB；
3. P0-2（重连/ICE 重建）——需要引入“会话代际”，改动最大，但决定联调期间要不要反复重启 agent；
4. P0-3（零拷贝）——可先保持默认 OFF，联调通过后再单独做一版；
5. 第 4 节第 1~5 项在实机上先跑一遍（能编过 + SDP 里有 H264 + DataChannel 出现在 offer 里），再开始抓画面。
