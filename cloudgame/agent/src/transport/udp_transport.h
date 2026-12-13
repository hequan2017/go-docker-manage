// 裸 UDP 传输（bring-up 回退）：NVENC 编码 → Annex-B → docs/protocol.md 分片发送。
// 音频：WASAPI PCM → 20ms 分帧 → Opus 64kbps → UDP。
#pragma once

#include <atomic>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <vector>

#include "transport/transport.h"

namespace cg {

class UdpTransport : public ITransport {
 public:
  UdpTransport();
  ~UdpTransport() override;

  bool Start(const StreamDescriptor& descriptor, TransportCallbacks callbacks, std::string* err) override;
  void Stop() override;

  bool PushFrame(const CapturedFrame& frame, std::string* err) override;
  void PushAudio(const int16_t* pcm, int frames) override;

  void ForceKeyframe() override;
  bool SetTargetBitrate(int bitrate_kbps) override;
  bool SetTargetFps(int fps) override;
  bool SetPeerAddress(const std::string& host, uint16_t port, std::string* err) override;

  TransportStats stats() const override;
  uint16_t local_udp_port() const override;
  TransportKind kind() const override { return TransportKind::kUdp; }

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

}  // namespace cg
