# vRTC 传输设计（WebRTC + 全显卡 + 自适应）

目标：按云天公开路线落地我们自己的 vRTC 层——WebRTC 做传输骨架，NVENC 全显卡编码，
带宽预测驱动码率/帧率/分辨率联动，端到端 40ms 内（边缘）、局域网 1080p60 <50ms。

## 1. 分层

```
采集 DXGI ──► D3D11 NV12 纹理 ──► D3D11VideoFrameBuffer（libwebrtc 自定义帧）
                                        │
                                        ▼
                              NvencVideoEncoder（webrtc::VideoEncoder）
                                        │ H.264 NAL / RTP
                                        ▼
                        libwebrtc PeerConnection（GCC / NACK / FEC / SRTP）
                                        │
                               UDP / ICE（host → srflx → relay）
                                        │
                         player：PeerConnection → VideoSink → D3D11 渲染
```

音频：WASAPI 回环 → 48kHz 立体声 PCM → WebRTC AudioTrack（内置 Opus）→ 接收端音频设备。
输入：DataChannel（`input` 可靠传按键、`input-fast` 不可靠传鼠标移动）。
统计：`getStats()` + 本地打点，统一成协议里的 stats JSON。

## 2. 视频链路（全显卡）

1. `IDXGIOutputDuplication` 取 BGRA 纹理。
2. `ID3D11VideoProcessor` 做 BGRA→NV12 + 缩放，输出 NV12 纹理（GPU 内完成）。
3. 自定义 `D3D11VideoFrameBuffer : rtc::RefCountInterface, webrtc::VideoFrameBuffer`：
   - 持有 `ID3D11Texture2D*`、宽高、时间戳；
   - `type()` 返回 `kNative`（或自定义枚举），`ToI420()` 只在调试/兼容路径做回读；
   - `GetNativeHandle()` 暴露纹理指针。
4. `NvencVideoEncoder : webrtc::VideoEncoder`：
   - `InitEncode` 创建 NVENC（优先 NVENC SDK + CUDA-D3D11 互操作；退路 FFmpeg h264_nvenc D3D11 硬件帧）；
   - `Encode(frame, params)`：从 frame 取 `D3D11VideoFrameBuffer`，注册/映射纹理到 CUDA，
     拷贝到 NVENC 输入缓冲（显存内），提交编码；
   - 输出 `EncodedImage` 交给 WebRTC 回调；`SetRates` 直接改 NVENC 码率/帧率；
   - `RegisterEncodeCompleteCallback` 后按 `CodecSpecificInfo` 填 H.264 参数。
5. 关键帧：收到 PLI/FIR 或 `ForceKeyframe` 时置 `NV_ENC_PIC_FLAG_FORCEIDR`；
   分辨率变化时重建编码器（NVENC 不支持动态分辨率）。

### 2a / 2b 分两阶段

- **2a（先跑通）**：视频帧用 NV12 CPU buffer 走 libwebrtc 内置编码器工厂，换成我们的 NVENC 编码器；
  有 1 次 GPU→CPU 拷贝，但 WebRTC 的 GCC/NACK/FEC 先到位。
- **2b（达标）**：启用 `D3D11VideoFrameBuffer` + CUDA 互操作，去掉拷贝；同时用 VideoProcessor 做缩放。

代码里用 `CG_ZERO_COPY` 编译开关切换，帧源接口不变。

## 3. 自适应（带宽预测 → 编码参数）

输入信号：
- WebRTC 的 `transport-cc` 带宽估计、丢包率、RTT、抖动；
- 接收端 `stats`（解码耗时、渲染帧率、卡顿次数）。

决策（每 200ms 一次，带滞回）：

| 条件 | 动作 |
|---|---|
| 带宽 < 目标码率 × 0.9 持续 1s | 码率降到估计值 × 0.85 |
| 仍不足或 RTT > 80ms | 帧率 60 → 30 |
| 丢包 > 5% 持续 2s | 分辨率降一档（1080p → 900p → 720p） |
| 带宽恢复 > 目标 × 1.3 持续 3s | 逐级回升（先帧率后分辨率） |
| 切换档位 | 强制 IDR，避免花屏拖尾 |

档位表（可配）：4K144 / 2K144 / 2K60 / 1080p60 / 720p60。
NVENC 的 `SetRates` 只改码率与帧率；改分辨率必须重建编码器并重新协商。

## 4. 信令与 ICE

- 复用 `app/signaling`：`offer` / `answer` / `ice` 原样转发，服务端不解析 SDP。
- `ready` 消息带 `iceServers`（STUN/TURN 列表），由配置下发；局域网先只用 host candidate。
- 令牌沿用 `sessionId + role + exp` 的 HMAC；WebRTC 的 DTLS 指纹在 SDP 里。
- 断线重连：PeerConnection 重建，`request-keyframe` 由播放端在恢复后主动发。

## 5. 时延预算（1080p60，边缘）

| 环节 | 预算 |
|---|---|
| 采集 + VideoProcessor | 3–5ms |
| NVENC | 5–8ms |
| 网络单程 | 5–10ms |
| 抖动缓冲 | 5–10ms |
| 解码（硬件） | 4–6ms |
| 渲染 | 2–3ms |
| 合计 | 24–42ms |

测量：每帧带 capture/encode 时间戳，接收端回传 stats；再用 240fps 拍屏做端到端校准。

## 6. 构建与开关

- libwebrtc：固定 milestone（建议 M120 或 M125），GN 参数 `is_debug=false rtc_use_h264=true`，
  产出 `webrtc.lib` + 头文件；CMake 用 `CG_WEBRTC_ROOT` 指向。
- `CG_ENABLE_WEBRTC=ON`（默认）：走 PeerConnection；找不到库时自动降级并提示。
- `CG_TRANSPORT=udp`：保留现有裸 UDP，仅用于 bring-up 与对比测试。
- `CG_ZERO_COPY=ON`：D3D11 帧直送；OFF 时内部回读 NV12。

## 7. 与当前代码的衔接

- `cloudgame/agent/src/net/udp_sender.*` 保留为 fallback；新增 `transport/webrtc_transport.*`。
- `H264Encoder` 拆成 `NvencCore`（编码能力）+ 两个适配器（裸流 / webrtc::VideoEncoder）。
- player 新增 `transport/webrtc_receiver.*`，`VideoSink` 把解码帧交给现有 D3D11 渲染器。
- 协议文档里的 UDP 段标注为“bring-up only”，正式链路以 SDP/ICE 为准。

## 8. 风险

- libwebrtc 自定义编码器与 D3D11 帧缓冲依赖内部 API，升级 milestone 会破坏兼容，必须锁版本。
- NVENC SDK 与 CUDA 互操作要求同一 GPU、驱动版本匹配；GPU-P 下需验证分区内是否可注册资源。
- 4K144 对 PCIe 带宽、NVENC 会话数、网络（>40Mbps）同时施压，先做 1080p60 再上探。
