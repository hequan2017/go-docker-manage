// UDP 媒体收流（bring-up 回退链路，-DCG_TRANSPORT=udp 时启用）。
//
// 绑定本机临时端口，按 16 字节 MediaHeader（大端）重组视频帧：
//   - 分片乱序缓存，收齐即出帧；
//   - 200ms 未收齐整帧丢弃，并向对端请求关键帧（1s 节流）；
//   - 音频一包一片，直接透传给 Opus 解码；
//   - 统计丢包、分片丢失、到达间隔抖动。
#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <unordered_map>
#include <vector>

#include "net/net_init.h"
#include "wire.h"

namespace cg {

class UdpReceiver {
 public:
  struct VideoFrame {
    std::vector<uint8_t> data;
    uint32_t frame_id = 0;
    bool keyframe = false;
    int64_t recv_us = 0;
  };

  using VideoCallback = std::function<void(VideoFrame&&)>;
  using AudioCallback = std::function<void(const uint8_t* data, size_t len, int64_t recv_us)>;
  using KeyframeCallback = std::function<void()>;  // 由上层通过 WS 发 request-keyframe

  struct Stats {
    uint64_t packets = 0;
    uint64_t bytes = 0;
    uint64_t frames = 0;
    uint64_t frames_dropped = 0;
    uint64_t fragments_lost = 0;
    uint64_t audio_packets = 0;
    double jitter_ms = 0.0;
    int64_t last_packet_us = 0;
  };

  UdpReceiver();
  ~UdpReceiver();

  UdpReceiver(const UdpReceiver&) = delete;
  UdpReceiver& operator=(const UdpReceiver&) = delete;

  bool Start(VideoCallback on_video, AudioCallback on_audio, KeyframeCallback on_keyframe,
             std::string* error);
  void Stop();

  uint16_t local_port() const { return local_port_; }
  Stats Snapshot() const;

 private:
  struct Assembly {
    uint16_t count = 0;
    uint16_t received = 0;
    uint16_t flags = 0;
    size_t bytes = 0;
    int64_t start_us = 0;
    std::vector<std::vector<uint8_t>> parts;
  };

  void ReceiveLoop();
  void HandleDatagram(const uint8_t* data, size_t length, int64_t now_us);
  void HandleVideo(const MediaHeader& header, const uint8_t* payload, size_t length, int64_t now_us);
  void HandleAudio(const MediaHeader& header, const uint8_t* payload, size_t length, int64_t now_us);
  void EmitVideo(VideoFrame&& frame);
  void CompleteVideo(uint32_t frame_id, Assembly* assembly);
  void CompleteAudio(uint32_t packet_id, Assembly* assembly);
  void DropExpired(int64_t now_us);
  void DropStalePending(uint32_t frame_id);
  void RequestKeyframe(int64_t now_us);

  std::thread thread_;
  std::atomic<bool> running_{false};
  std::atomic<uintptr_t> socket_{kInvalidSocket};
  uint16_t local_port_ = 0;

  VideoCallback on_video_;
  AudioCallback on_audio_;
  KeyframeCallback on_keyframe_;

  // 仅网络线程访问
  std::unordered_map<uint32_t, Assembly> pending_video_;
  std::unordered_map<uint32_t, Assembly> pending_audio_;
  bool has_completed_video_ = false;
  uint32_t last_completed_video_ = 0;
  bool has_completed_audio_ = false;
  uint32_t last_completed_audio_ = 0;
  int64_t jitter_us_ = 0;
  int64_t last_frame_arrival_us_ = 0;
  int64_t last_frame_interval_us_ = 0;
  int64_t last_drop_log_us_ = 0;

  mutable std::mutex stats_mutex_;
  Stats stats_;
  std::atomic<int64_t> last_keyframe_request_us_{0};
};

}  // namespace cg
