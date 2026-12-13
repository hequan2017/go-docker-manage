// WebRTC 收流（默认传输，替代裸 UDP）。
//
// 职责：
//   - 创建 PeerConnectionFactory / PeerConnection（Unified Plan），通过信令交换 offer/answer/ice；
//   - 远端视频轨挂 VideoSink，H.264 解码走 FFmpeg + D3D11VA（自定义 VideoDecoderFactory），
//     输出 NV12 交给现有的 D3D11Renderer；
//   - 远端音频轨交给 libwebrtc 内置 ADM 播放；
//   - 输入事件走 DataChannel（input 可靠 / input-fast 不可靠）；
//   - 每秒 getStats 采集带宽、丢包、RTT、抖动；丢包时通过回调请求关键帧。
//
// 目标 libwebrtc：M120（M125 亦可，个别 API 差异见 README「已知限制」）。
// 本头文件不暴露 libwebrtc 类型，便于 App 在 -DCG_TRANSPORT=udp 下完全不依赖它。
#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <memory>
#include <string>
#include <vector>

#include "decode/h264_decoder.h"
#include "transport/transport_types.h"

namespace cg {

struct WebRtcStatsSnapshot {
  bool valid = false;
  std::string codec;  // 当前固定 "H264"，后续可从 SDP/codec stats 解析 profile
  int width = 0;
  int height = 0;
  double bitrate_kbps = 0.0;
  double rtt_ms = 0.0;
  double jitter_ms = 0.0;
  uint64_t packets_received = 0;
  uint64_t packets_lost = 0;
  double fraction_lost = 0.0;
  uint64_t bytes_received = 0;
  uint64_t frames_decoded = 0;
  uint64_t frames_dropped = 0;
};

struct WebRtcCallbacks {
  // 需要发回信令的 JSON（answer / ice）
  std::function<void(const std::string& json)> send_signal;
  // 解码完成的 NV12 帧（从 WebRTC 解码线程回调）
  std::function<void(DecodedFrame&& frame)> on_frame;
  // 需要请求关键帧（信令 request-keyframe；libwebrtc 自身也会按丢包自动发 PLI/NACK）
  std::function<void()> on_keyframe_needed;
  // 连接状态变化（中文，直接用于标题/叠层）
  std::function<void(const std::string& state)> on_state;
  // 自定义解码器实际选中的实现（硬解成功 / 回退软解），用于叠层与日志
  std::function<void(const std::string& name)> on_decoder;
  // ICE 连通状态（true=connected/completed）；App 用它决定是否可以请求关键帧
  std::function<void(bool connected)> on_ice_connected;
  // ICE failed（不可恢复）：App 应清理 PeerConnection 并等待 agent 的新 offer。
  // 该回调在 WebRTC signaling 线程触发，App 只应置标记，不要在回调里直接 Stop()。
  std::function<void()> on_ice_failed;
};

class WebRtcReceiver {
 public:
  WebRtcReceiver();
  ~WebRtcReceiver();

  WebRtcReceiver(const WebRtcReceiver&) = delete;
  WebRtcReceiver& operator=(const WebRtcReceiver&) = delete;

  bool Start(const std::string& session_id, const std::vector<IceServerConfig>& ice_servers,
             bool enable_audio, WebRtcCallbacks callbacks, std::string* error);
  void Stop();

  // 信令消息。sdp 为 offer/answer 的原始 SDP 文本。
  void HandleOffer(const std::string& sdp);
  void HandleAnswer(const std::string& sdp);
  void HandleRemoteIce(const std::string& candidate, const std::string& mid, int mline_index);

  // ready 消息里可能带 STUN/TURN；需在 Start 前设置才生效。
  void SetIceServers(const std::vector<IceServerConfig>& servers);

  // reliable=true 走 input，false 走 input-fast（不可靠）。
  bool SendInput(const void* data, size_t length, bool reliable);

  // 由 App 每秒调用一次触发 getStats（异步，结果通过 Snapshot 取）。
  void PollStats();
  WebRtcStatsSnapshot Snapshot() const;

 private:
  class Impl;
  std::unique_ptr<Impl> impl_;
};

}  // namespace cg
