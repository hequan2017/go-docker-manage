// libwebrtc 传输（正式链路，-DCG_TRANSPORT=webrtc）：
// - PeerConnectionFactory + 自定义视频源（推送 VideoFrame）
// - NvencVideoEncoderFactory（内部是 NvencCore）
// - 音频：WASAPI PCM 直接推给自定义 AudioTrack，Opus 由 WebRTC 内置编码
// - DataChannel：input（可靠，按键）/ input-fast（不可靠，鼠标移动）
// - 信令复用现有 WS：offer/answer/ice 原样收发
#pragma once

#include <memory>
#include <string>
#include <vector>

#include "transport/transport.h"

namespace cg {

class WebRtcTransport : public ITransport {
 public:
  WebRtcTransport();
  ~WebRtcTransport() override;

  bool Start(const StreamDescriptor& descriptor, TransportCallbacks callbacks, std::string* err) override;
  void Stop() override;

  bool PushFrame(const CapturedFrame& frame, std::string* err) override;
  void PushAudio(const int16_t* pcm, int frames) override;

  void ForceKeyframe() override;
  bool SetTargetBitrate(int bitrate_kbps) override;
  bool SetTargetFps(int fps) override;

  void OnRemoteAnswer(const std::string& sdp, std::string* err) override;
  void OnRemoteIce(const IceCandidateInfo& candidate, std::string* err) override;
  void OnPeerJoined() override;
  void OnPeerLeft() override;
  bool SetIceServers(const std::vector<IceServerConfig>& servers) override;

  TransportStats stats() const override;
  TransportKind kind() const override { return TransportKind::kWebRtc; }

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

}  // namespace cg
