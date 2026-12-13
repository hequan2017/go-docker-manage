# cg-player（云游戏播放端，Windows 原生 C++17）

第 2 步单实例串流的端侧实现，也是后续终端 SDK 的雏形：收流 → 解码 → D3D11 渲染 →
Raw Input 上报，附 Direct2D 统计叠层。

- 传输：默认 libwebrtc（PeerConnection 收流 + DataChannel 发输入）；裸 UDP 分片保留为
  `-DCG_TRANSPORT=udp` 的 bring-up 回退。
- 视频：H.264，优先 D3D11VA 硬解，失败自动回退 FFmpeg 软解，统一输出 NV12 交给渲染器。
- 输入：Raw Input（WM_INPUT）采集，按 `protocol/wire.h` 的 22 字节 `InputEvent` 发送。
- 音频：WebRTC 模式由 libwebrtc 内置 ADM 播放；UDP 回退模式用 Opus 解码 + WASAPI 共享模式。

## 目录

| 路径 | 说明 |
|---|---|
| `CMakeLists.txt` | 构建 cg-player.exe，传输/依赖开关 |
| `src/main.cpp` | 入口：日志、参数、Winsock、App 生命周期 |
| `src/app.{h,cpp}` | 窗口、消息循环、渲染循环、信令/媒体主流程 |
| `src/config.{h,cpp}` | 命令行参数 |
| `src/net/ws_client.{h,cpp}` | RFC6455 WS 客户端（握手/文本/二进制/ping-pong/重连） |
| `src/net/udp_receiver.{h,cpp}` | UDP 回退：分片重组、超时丢帧、请求关键帧、丢包/抖动统计 |
| `src/net/net_util.*` / `net_init.*` | URL 解析、出口 IP 探测、Winsock 生命周期 |
| `src/transport/webrtc_receiver.{h,cpp}` | PeerConnection、VideoSink、自定义 H.264 解码器、DataChannel、getStats |
| `src/decode/h264_decoder.{h,cpp}` | FFmpeg avcodec 解码（D3D11VA → NV12，软解回退） |
| `src/render/d3d11_renderer.{h,cpp}` | D3D11 设备 + DXGI flip-model 交换链 + NV12→RGB 着色器 |
| `src/ui/overlay.{h,cpp}` | Direct2D/DirectWrite 统计叠层 |
| `src/input/raw_input.{h,cpp}` | Raw Input → InputEvent，鼠标捕获/失焦释放 |
| `src/audio/audio_player.{h,cpp}` | Opus + WASAPI（仅 UDP 回退） |
| `src/util/*` | 时钟、日志、UTF-8/UTF-16、极简 JSON |

## 依赖

- Visual Studio 2022（MSVC x64）、CMake ≥ 3.24
- FFmpeg 7（libavcodec / libavutil / libswscale，需带 d3d11va）
- libopus（UDP 回退音频）
- libwebrtc（可选，M120/M125，静态库 + 头文件）
- Windows SDK（D3D11 / DXGI / Direct2D / DirectWrite / WASAPI / Winsock2 / Raw Input）

推荐 vcpkg：

```powershell
vcpkg install ffmpeg:x64-windows opus:x64-windows
```

libwebrtc 需要自己按 milestone 构建（`is_debug=false rtc_use_h264=true`，建议
`complete_static_lib=true` 产出单个 `webrtc.lib`），然后让 `CG_WEBRTC_ROOT` 指向包含
`include/api/...` 与 `lib/webrtc.lib` 的前缀目录。

## 构建

### 默认：libwebrtc 传输

```powershell
cmake -S cloudgame/player -B build-player -G "Visual Studio 17 2022" -A x64 -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake -DCG_WEBRTC_ROOT=<libwebrtc-prefix>
cmake --build build-player --config Release
```

产物：`build-player/Release/cg-player.exe`。CMake 会把 FFmpeg/Opus 的 DLL 拷到输出目录。

### 回退：裸 UDP

```powershell
cmake -S cloudgame/player -B build-player-udp -G "Visual Studio 17 2022" -A x64 -DCMAKE_TOOLCHAIN_FILE=<vcpkg>/scripts/buildsystems/vcpkg.cmake -DCG_TRANSPORT=udp
cmake --build build-player-udp --config Release
```

说明：

- `CG_ENABLE_WEBRTC=ON`（默认）但找不到 `webrtc.lib`/头文件时，CMake 打印 warning 并
  自动按 UDP 回退编译，不会构建失败。
- 手工指定依赖：`-DFFMPEG_ROOT=<前缀>`、`-DOPUS_ROOT=<前缀>`。
- 若所用 libwebrtc milestone 没有 `api/video/nv12_buffer.h`（kNV12 帧缓冲），加
  `-DCG_WEBRTC_USE_NV12=OFF` 走 I420 兼容路径。
- CRT 必须与 `webrtc.lib` 一致：若 libwebrtc 是 `/MT` 构建，加 `-DCG_MSVC_STATIC_RUNTIME=ON`。
- `ready.iceServers` 同时支持 `["stun:..."]` 和 `[{"urls":[...],"username","credential"}]`
  （TURN 凭据会映射到 `IceServer.username/password`）。

## 准备令牌并运行

```bash
# 签发 player 令牌（signaling 的 controlKey 见 etc/signaling.yaml）
curl -s -X POST http://<signaling-ip>:8443/api/token \
  -H 'X-Control-Key: dev-control-key' -H 'Content-Type: application/json' \
  -d '{"sessionId":"s1","role":"player","ttlSeconds":1800}'
```

```powershell
.\cg-player.exe --signaling ws://<signaling-ip>:8443/ws --session s1 --token <player-token> --fullscreen
```

参数：

| 参数 | 说明 |
|---|---|
| `--signaling <ws://...>` | 必填，signaling 地址（仅支持 ws://） |
| `--session <id>` | 必填，必须与令牌 payload 里的 `sid` 一致 |
| `--token <token>` | 播放端令牌，自动拼到 `?token=`（URL 已有则不再追加） |
| `--fullscreen` | 启动即无边框全屏 |
| `--width/--height` | 初始客户区尺寸，默认 1280×720 |
| `--no-audio` | 关闭音频（WebRTC 模式不播放远端音轨） |
| `--control <url>` | 控制面地址（http/https），启用会话心跳；需与后两项同时提供 |
| `--control-token <jwt>` | 控制面用户 JWT（心跳鉴权；**不是** `--token` 的串流令牌） |
| `--session-id <id>` | 控制面会话数字 id（`/api/sessions/{id}/heartbeat`） |
| `-h/--help` | 打印用法 |

## 控制面心跳（强烈建议开启）

控制面按心跳计费，并在 `lastHeartbeatAt` 超过 90 秒后自动结算、把会话置为 `closed`
（`lastError=心跳超时自动结算`）。因此播放端必须每 10 秒调用一次：

```
POST {control}/api/sessions/{id}/heartbeat
Authorization: Bearer <控制面用户 JWT>
{"rttMs":8.2,"fps":59.8,"bitrateKbps":15000,"packetLoss":0.0}
→ {"code":0,"data":{"remainingSeconds":1690,"shouldStop":false}}
```

启动器（client-win / client-mac）创建会话后应把三项透传给播放器：

```powershell
cg-player.exe --signaling ws://... --session <sessionNo> --token <串流令牌> \
  --control http://127.0.0.1:8090 --control-token <用户 JWT> --session-id <会话数字 id>
```

- 三项全部缺省时心跳关闭（老命令行行为不变），日志会打印一条告警说明会话会在 90 秒后自动结算；
- 只提供其中一两项属于配置错误，启动时直接报错（避免运行期才发现）；
- `shouldStop=true`（欠费/被结算）时播放器发 `bye` 并退出，控制面在心跳超时后完成结算；
- 心跳 401/403（JWT 过期）只提示不再重试，不影响已经在跑的串流；
- HTTP 4xx 业务错误（会话不存在/状态不允许）停止心跳，网络类错误按 10 秒间隔重试。

## 主流程

### WebRTC（默认）

1. 连 WS（`ws://host:8443/ws?token=...`），发 `hello{sessionId,role:"player",client}`。
2. 收到 `ready`（可带 `iceServers`；`peerCount >= 2` 表示 agent 已在房）后创建
   PeerConnectionFactory/PeerConnection（Unified Plan）。**本端是 answerer**：
   不主动 createOffer，也不主动 createDataChannel。
3. agent 发 `offer` → 本端 `SetRemoteDescription` → `CreateAnswer` → `SetLocalDescription` →
   回 `answer`；之后持续 trickle `ice`。
4. DataChannel 由 agent 创建（`input` 可靠 / `input-fast` 不可靠、不重传），本端在
   `ondatachannel` 里接收后发送 22 字节 `InputEvent`：鼠标移动走 `input-fast`，
   按键/鼠标按键/滚轮走 `input`。
5. 远端视频轨挂 `VideoSink`；自定义 `H264DecoderFactory` 用 FFmpeg + D3D11VA 解码，
   NV12 帧进渲染队列；远端音频轨交给 libwebrtc 内置 ADM 自动播放（`--no-audio` 时静音）。
6. 每秒 `getStats()` 采集带宽/丢包/RTT/抖动并上报 `stats`；丢包增长时发 `request-keyframe`
   （1s 节流；libwebrtc 自身也会按丢包自动发 PLI/NACK）。
7. `stream-info` 只用于叠层显示分辨率/帧率；可能带 `transport/zeroCopy/gop/encoder/agentVersion`
   等扩展字段，本端忽略未知字段；`audio` 为 `null` 时不启动音频。`client-ready` 只在 UDP 回退模式发送。

### UDP 回退

1. `ready` 后先绑定本机 UDP 临时端口（`-DCG_TRANSPORT=udp` 构建）。agent 可能先入房，
   它发的 `stream-info` 会被信令丢弃；先绑端口可避免“等不到 stream-info → 永不发
   client-ready”的握手挂起。
2. 收到 `stream-info` 后才发 `client-ready{host,port}`（用 `connect()` 探路得到本机出口
   IP，目标为 agent 的 host 或 signaling host）。媒体未到达前每 2s 重试，10s 仍无媒体则
   停止重试并在标题提示（agent 重发 `stream-info` 或信令重连会重新触发握手）。
3. 重复/延迟到达的 `stream-info` 幂等处理：媒体已建立时只更新叠层分辨率/码率，
   不重建接收端（端口不变）；媒体尚未到达时重新开始 client-ready 握手。
4. 收流重组：乱序缓存、200ms 超时整帧丢弃、1s 节流请求关键帧、统计分片丢失与抖动。
5. 视频进解码线程（H.264 → NV12），音频进 Opus/WASAPI。

### 断线与 WS 关闭码

- WS 客户端读上限 1 MiB（与 signaling 的 `1 << 20` 对齐；读缓冲按“帧头 + 单次 recv 块”
  计算，恰好 1 MiB 的合法消息不会误判超限）。RFC6455 的 ping 与 JSON `ping` 都回 pong，
  文本/二进制帧分派。
- 4001（重复登录）：停止自动重连，避免两个播放端互踢；标题提示“会话已在其他播放端登录”。
- 401/403（令牌缺失或失效）：握手阶段即停止自动重连，提示重新获取令牌。
- 4003（信令服务重启）：0.5s→5s 指数退避重连，恢复后重新 hello 并等待新的 offer。
- 4004（协议错误）：停止自动重连并提示查看 player.log。
- 其他异常关闭：按退避自动重连；重连成功后重建 PeerConnection。
- WebRTC `peer-left` 或 ICE `failed`：清理当前 PeerConnection 并等待 agent 的新 offer；
  每代（一次 ready 入房）最多自动重建 3 次，ICE 连通后预算恢复为 3，用尽后提示等待信令重连。
- 早于 offer 到达的 `ice` 候选先入队，`SetRemoteDescription` 成功后统一 `AddIceCandidate`。
- WS 断开时停掉 1s `stats` / 2s `ping` 定时器并清零统计窗口，重连后恢复。

## 热键

| 热键 | 行为 |
|---|---|
| F1 | 显示/隐藏统计叠层 |
| F9 | 鼠标捕获开关（捕获时相对位移 + ClipCursor；释放后绝对坐标） |
| F11 | 无边框全屏切换 |
| Ctrl+Shift+Q | 退出（先发 `bye`） |
| Esc | **不拦截**，作为按键透传给远端 |

F1/F9/F11 是本地热键，不上报远端；其余按键/鼠标/滚轮全部上报。
窗口失焦时发送 `kFocus(up)` 并释放所有按下的键和鼠标键，避免远端粘键。

## 日志

- 路径：`%LOCALAPPDATA%\cg-player\player.log`（无法创建时退回当前目录 `player.log`）；
  超过 8MB 启动时轮转为 `player.log.1`。
- 启动即打印参数；初始化时打印 D3D11 适配器、是否支持 ALLOW_TEARING、H.264 解码器
  选择（`h264(d3d11va)` / `h264(软解)`）、WASAPI 设备与格式。
- 断线重连、ICE 状态、丢包请求关键帧、解码失败（最多 1 秒一条）都会记录。
- 控制面心跳失败按 30 秒节流记录（含错误码），恢复后打印一条“已恢复”。

## 验收方法（1080p60）

1. 启动 signaling → agent（1080p60/15Mbps）→ player。
2. 窗口标题应显示 `cg-player · s1 · <状态> · 1920x1080@60 · 解码 x.xms · RTT xxms`。
3. F1 打开叠层，逐项核对：
   - **渲染/收流 FPS**：稳定在 59–60；
   - **码率**：与 agent 设置（如 15 Mbps）偏差 ±10% 内；
   - **RTT**：局域网 < 20ms（WebRTC 取候选对 `currentRoundTripTime`，UDP 模式取 WS ping）；
   - **解码**：硬解 1080p60 通常 2–6ms；软解 6–15ms 属正常；
   - **抖动/丢包**：局域网丢包应为 0；持续丢包会看到 `request-keyframe` 日志；
   - **丢帧**：不应持续增长（增长说明解码/渲染跟不上或网络抖动）。
4. 等待 30 秒后看 `stats` 上报：WS 日志或 agent 侧应收到 `side:"player"` 的
   `fps/bitrateKbps/rttMs/jitterMs/packetsLost/decodeMs/renderMs/queueMs/recvFps`。
5. 交互验证：鼠标绝对定位、F9 捕获后视角转动、滚轮、组合键；Alt+Tab 后远端不应粘键。
6. 稳定性：连续 30 分钟不崩、不花屏；杀掉 agent，player 标题变为断线并自动重连。

## 关键设计决策

- **线程分离**：主线程只做窗口/渲染/统计；网络线程（WS/UDP/WebRTC 内部线程）只产帧；
  帧队列有界（原始 8、待渲染 3），到达时间超过 80ms 的帧直接丢弃，避免延迟越积越大。
- **渲染**：DXGI flip-model，BufferCount=2；支持 tearing 时 `Present(0, ALLOW_TEARING)`，
  否则 sync interval 0，配合每帧等待事件（`WaitForSingleObject(frame_event_, 8)`）避免空转。
  画面按比例 letterbox，不拉伸。
- **NV12 上传**：用 Y(R8) + UV(R8G8) 两张动态纹理，Map 语义明确；着色器做 BT.709
  limited range 转换。相比单张 `DXGI_FORMAT_NV12`，避免不同驱动对平面偏移/行距的差异。
- **解码**：D3D11VA 优先；连续 3 次解码失败自动重建软解。输出统一 NV12，渲染器接口不变。
- **统计**：所有耗时基于 QPC 单调时钟；解码/渲染耗时用指数窗口内最近一次值，
  FPS/码率用 1 秒滑窗差值。
- **输入**：`input` 走可靠通道（按键/鼠标按键/滚轮），`input-fast` 不重传（鼠标移动），
  发送前合并同一帧内的移动事件，避免高频小包。DataChannel 由 agent 创建，本端只接收；
  未知 label 的通道保留引用并记日志（不关闭、不误用）。
- **关键帧请求**：UDP 丢片/解码失败、WebRTC 丢包/解码失败都会发 `request-keyframe`，
  统一 1s 节流；WebRTC 模式只在 ICE 进入 connected/completed 后才发，避免协商阶段空催 IDR。

## 已知限制 / 需要在 Windows 上验证的风险点

1. **libwebrtc API 版本耦合**：`transport/webrtc_receiver.cpp` 按 **M120** 写，
   使用了 `PeerConnectionObserver`、`VideoDecoderFactory::CreateVideoDecoder(const SdpVideoFormat&)`、
   `VideoDecoder::ImplementationName`、`CreatePeerConnectionOrError`、`RTCInboundRtpStreamStats` 等 API。
   换 milestone 时最可能需要调整：`PeerConnectionObserver` 的纯虚方法集合、
   `DecodedImageCallback` 的 `Decoded` 重载、`NV12Buffer` 头文件路径
   （无则 `-DCG_WEBRTC_USE_NV12=OFF`）。
2. **PLI**：libwebrtc 接收端在丢包/解码失败时自动发 PLI/NACK；本端额外通过信令
   `request-keyframe` 请求 agent 的 IDR（1s 节流）。若后续 milestone 暴露
   `VideoReceiveStreamInterface::GenerateKeyFrame`，可在 `on_keyframe_needed` 里直接调用。
3. **零拷贝未做**：当前硬解帧会回读到 NV12（GPU→CPU），再上传纹理（CPU→GPU）。
   1080p60 可用，但离“全显卡链路”还有一次往返；后续接 D3D11 纹理直通
   （`D3D11VideoFrameBuffer` + 渲染器直接采样）去掉这两次拷贝。
4. **WASAPI 共享模式**：依赖 `AUTOCONVERTPCM` 让系统重采样到混音格式；独占模式、
   多声道/空间音频未做。WebRTC 模式下音频走 ADM，本项目 Opus/WASAPI 仅用于 UDP 回退。
5. **设备丢失**：D3D11 设备被移除时记录日志并退出，不做自动重建设备/交换链。
6. **全屏**：无边框窗口全屏，不是独占全屏（DXGI Alt+Enter 已禁用）；多显示器按当前
   显示器尺寸铺满。
7. **DPI**：进程按系统 DPI 感知（`SetProcessDPIAware`），叠层按 96 DPI 绘制；
   混合 DPI 多屏下窗口尺寸/字体可能略小。
8. **未实现**：手柄输入（`kGamepad` 事件未产生）、`--udp-port` 固定端口、TLS（wss）、
   音频设备选择、自动重连 PeerConnection（ICE 失败需重连信令/重启 agent）。
9. **Raw Input 扫描码**：按键事件用 `code=VK`，`x` 字段扩展携带扫描码（协议未占用）；
   agent 侧可忽略或用 `MapVirtualKey` 自行换算。
10. **所有 Windows 侧代码未在 macOS 编译验证**：开发机为 macOS，MSVC/Windows SDK/
    libwebrtc 均不可用；首次 Windows 构建预计需要处理少量 API/头文件差异。

## TODO

- [ ] D3D11 纹理直送解码器/渲染器（去 GPU↔CPU 往返，`CG_ZERO_COPY`）。
- [ ] WebRTC 接收端按 `getStats` 的可用带宽显示建议码率（播放端不直接控 agent）。
- [ ] 手柄/触摸输入、可配置键位映射。
- [ ] 音频设备选择与音量控制。
- [ ] 把共享逻辑抽成 `cg-client-sdk`（窗口/渲染/输入/传输解耦）。
