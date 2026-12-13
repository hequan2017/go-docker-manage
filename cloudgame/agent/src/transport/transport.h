// 传输抽象：裸 UDP（bring-up 回退，-DCG_TRANSPORT=udp）与 libwebrtc（正式链路）。
// 采集/音频线程只通过本接口推帧与 PCM，编码器与发送细节由具体传输实现持有。
#pragma once

#include <cstddef>
#include <cstdint>
#include <functional>
#include <string>
#include <vector>

#include "capture/frame_queue.h"

namespace cg {

enum class TransportKind { kUdp, kWebRtc };

struct StreamDescriptor {
  std::string video_codec = "h264";
  std::string video_profile = "high";
  int width = 1920;
  int height = 1080;
  int fps = 60;
  int bitrate_kbps = 15000;
  bool audio = true;
  std::string audio_codec = "opus";
  int audio_sample_rate = 48000;
  int audio_channels = 2;
  int audio_bitrate_kbps = 64;
  uint16_t udp_port = 0;  // 仅 UDP 传输使用
};

// 信令 ready 消息里的 iceServers（字段名与浏览器 RTCIceServer 一致）
struct IceServerConfig {
  std::vector<std::string> urls;
  std::string username;
  std::string credential;
};

struct IceCandidateInfo {
  std::string candidate;
  std::string sdp_mid;
  int sdp_mline_index = 0;
};

struct TransportCallbacks {
  std::function<void(const std::string& sdp)> on_local_offer;      // WebRTC：本端 offer
  std::function<void(const IceCandidateInfo&)> on_local_ice;       // WebRTC：本端 candidate
  std::function<void(const uint8_t*, size_t)> on_input;            // WebRTC DataChannel 输入
  std::function<void(const std::string&)> on_closed;               // 传输不可恢复
};

struct TransportStats {
  double fps = 0;
  double encode_ms = 0;
  int bitrate_kbps = 0;
  int audio_kbps = 0;            // 已编码音频码率；未知（WebRTC 内部 Opus）时为 0
  uint64_t frames_sent = 0;      // 累计送出的视频帧数（用于 stats.totalFrames）
  uint64_t bytes_sent = 0;
  uint64_t keyframes = 0;
};

class ITransport {
 public:
  virtual ~ITransport() = default;

  virtual bool Start(const StreamDescriptor& descriptor, TransportCallbacks callbacks, std::string* err) = 0;
  virtual void Stop() = 0;

  // 视频帧：UDP 路径内部完成 NVENC 编码 + 分片；WebRTC 路径转成 webrtc::VideoFrame 推入轨道
  virtual bool PushFrame(const CapturedFrame& frame, std::string* err) = 0;
  // 音频：48kHz 立体声 int16 PCM，UDP 路径内部做 20ms 分帧 + Opus
  virtual void PushAudio(const int16_t* pcm, int frames) = 0;

  virtual void ForceKeyframe() = 0;
  virtual bool SetTargetBitrate(int bitrate_kbps) = 0;
  virtual bool SetTargetFps(int fps) = 0;

  // 下发 ICE 服务器（需在 Start 之前调用；UDP 路径忽略）
  virtual bool SetIceServers(const std::vector<IceServerConfig>& servers) { (void)servers; return true; }

  // 信令事件（WebRTC 使用；UDP 路径忽略）
  virtual void OnRemoteAnswer(const std::string& sdp, std::string* err) { (void)sdp; (void)err; }
  virtual void OnRemoteIce(const IceCandidateInfo& candidate, std::string* err) { (void)candidate; (void)err; }
  virtual void OnPeerJoined() {}
  // 信令 peer-left：关闭当前会话的 PeerConnection（并复位 offer 状态），
  // 保留工厂/线程，等待下一次 peer-joined 重新协商。UDP 路径忽略。
  virtual void OnPeerLeft() {}
  // UDP 路径：player 的 client-ready 地址
  virtual bool SetPeerAddress(const std::string& host, uint16_t port, std::string* err) {
    (void)host; (void)port; (void)err; return true;
  }

  virtual TransportStats stats() const = 0;
  virtual uint16_t local_udp_port() const { return 0; }
  virtual TransportKind kind() const = 0;
};

}  // namespace cg
