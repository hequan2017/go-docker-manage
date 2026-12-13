# 对标云天畅想：Windows 底层方案映射

本文把云天畅想公开的技术路线拆成可落地的模块，并标出我们当前 Windows 原生实现的位置、
差距和补齐顺序。公开资料只到方案层，具体参数是我们的工程推断，不是对其内部的复刻。

## 1. 云天公开的技术要点

来源：[加速计算平台服务](https://www.cloudsky.com/zh-CN/product/paas)、
[从《云·逆水寒》看云天畅想云游戏技术路线](https://www.cloudsky.com/zh-CN/news/1016)、
[云电竞·网吧](https://www.icloudsky.com/zh-CN/solution/cloud_esports_cybercafe)。

| 能力 | 公开描述 | 对我们的含义 |
|---|---|---|
| 全栈分层 | 资源池 → 边缘调度 → 内容云化 → 编解码/串流 → 全终端 SDK | 控制面与数据面分离，SDK 是产品 |
| vRTC | 基于 WebRTC 的自研协议库，包体小、启动快、低延迟 | 传输最终要落到 WebRTC 系，不要长期停在裸 UDP |
| 全显卡处理 | 采集/编码全程在显存，减少显存↔内存拷贝 | 我们当前 BGRA→NV12 的 CPU 拷贝必须替换 |
| 编码 | 最高 4K144，多分辨率，按丢包/延迟/带宽动态调码率帧率分辨率 | 编码器要支持运行时重配，不只四档码率 |
| 网络 | 带宽预测、提前降码率、平衡延迟与卡顿 | 需要 GCC/BBR 类带宽估计 + 自适应策略 |
| GPU 虚拟化 | 支持 GPU 直通，算力弹性伸缩 | Windows 侧对应 GPU-P 分区或整卡直通 VM |
| 体验指标 | 2.5K60、端到端 40ms 内；网吧 4K/300Hz、时延 <10ms（边缘） | 我们的验收线：局域网 1080p60 <50ms，边缘 <40ms |
| 客户端 | Windows/Android/iOS/H5/TV/VR/Mac，微端 40MB | 播放端要先做成可复用的 SDK，不是一次性 Demo |

## 2. 映射到 Windows 底层

| 云天能力 | 我们的 Windows 实现 | 状态 |
|---|---|---|
| 资源池 / GPU 直通 | Windows 裸机 + Hyper-V GPU-P 分区；每 VM 一个玩家 | 脚本骨架（host-windows/gpu-p） |
| 实例运行时 | 游戏用户会话内跑 `cg-agent.exe`，一个会话一个 agent | 本轮实现 |
| 采集 | DXGI Desktop Duplication（WDDM 桌面合成） | 本轮实现（CPU NV12 转换） |
| 编码 | NVENC（FFmpeg h264_nvenc） | 本轮实现（CPU 喂帧） |
| 全显卡链路 | D3D11 纹理 → CUDA 互操作 → NVENC，或 FFmpeg D3D11 hw_frames_ctx | **下一轮重点** |
| 音频 | WASAPI 回环 + Opus | 本轮实现 |
| 输入 | SendInput（后续换虚拟 HID 驱动） | 本轮实现 |
| 传输 | 裸 UDP（bring-up）→ libwebrtc + 自研拥塞控制 | 本轮 UDP，下一轮 WebRTC |
| 信令 | Go WebSocket 房间，SDP/ICE 预留 | 本轮实现 |
| 终端 | Windows 播放端（D3D11 + FFmpeg + Raw Input） | 本轮实现 |
| 会话管理 | 服务创建用户会话/VM、拉起 agent、预热池 | 第 4/5 步 |

## 3. 全显卡链路怎么做（Windows）

目标：一帧画面从桌面纹理到编码器，不经过 CPU 内存。

**路线 A（推荐，NVENC SDK + CUDA 互操作）**

1. `IDXGIOutputDuplication::AcquireNextFrame` 拿到 `ID3D11Texture2D`（BGRA）。
2. 用 D3D11 视频处理器（`ID3D11VideoProcessor`）做 BGRA→NV12 的颜色转换与缩放，输出到 NV12 纹理。
3. `cuGraphicsD3D11RegisterResource` 注册 NV12 纹理，`cuGraphicsMapResources` 后拿到 device ptr。
4. `cuMemcpy2D` 拷到 NVENC 的输入缓冲（仍在显存内），`nvEncEncodePicture`。
5. 输出码流回读到 host 内存（几 KB~几十 KB），UDP/WebRTC 发送。

要点：D3D11 设备与 CUDA 设备必须是同一块 GPU；BGRA→NV12 用 VideoProcessor 而不是 CPU；
编码器输入缓冲复用，避免每帧分配。

**路线 B（改动小，FFmpeg D3D11 硬件帧）**

- 用 `av_hwframe_ctx_alloc(AV_HWDEVICE_TYPE_D3D11VA)` 建硬件帧池，`AVHWFramesContext.format = AV_PIX_FMT_D3D11`。
- 把 NV12 纹理指针塞进 `AVFrame->data[0]`，`data[1]` 放数组索引，交给 `h264_nvenc`。
- 依赖 FFmpeg 构建带 D3D11 hwaccel；不同版本行为有差异，需要锁版本。

建议：先用 B 验证，再换 A 拿性能与可控性；两条都把 `H264Encoder` 的输入抽象成
`FrameSource { ID3D11Texture2D* nv12; }`，不要绑死 CPU buffer。

## 4. vRTC 式传输的补齐顺序

1. 现在：裸 UDP 分片，验证采集/编码/解码/渲染链路（本轮）。
2. 下一步：libwebrtc 自定义 `VideoEncoder`（内部仍调 NVENC），拿到 GCC、NACK、FEC、抖动缓冲。
3. 再下一步：自研带宽预测与码率/分辨率/帧率联动（参考 vRTC 的“提前规避卡顿”）：
   - 发送侧：基于到达间隔与丢包估计带宽，预留 15% 余量；
   - 分级降级：码率 → 帧率 → 分辨率；
   - 关键帧请求节流，避免拥塞时雪崩。

## 5. 与云天“云网吧”形态的对应

- 门店无主机：边缘节点一台/多台 Windows 机器，GPU-P 切给多个玩家。
- 统一内容：游戏盘模板 + 增量更新，会话盘可写、结束即丢。
- 统一运维：节点 agent 上报容量/温度/编码会话数到控制面。
- 计费：按分钟/包时，会话心跳结算（第 6 步）。

## 6. 本轮的取舍

- 先保证“能跑通、能测量”：CPU NV12 拷贝 + 裸 UDP 是刻意简化，不是最终形态。
- 不在第一轮引入 libwebrtc/NVENC SDK，是因为它们会显著抬高 Windows 构建门槛；
  等采集/编码/渲染链路稳定后，再替换传输与零拷贝，回归测试范围更小。
- 所有替换点已在代码里留接口：`H264Encoder`、`ITransport`（下一轮抽出）、`FrameSource`。
