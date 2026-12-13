// 运行指标：采集/编码耗时、fps、码率、丢帧、队列深度，每 1 秒组一次 stats JSON。
// 字段遵循 cloudgame/docs/protocol.md §6（type=stats, side=agent）。
#pragma once

#include <cstddef>
#include <cstdint>
#include <mutex>
#include <string>

namespace cg {

class Metrics {
 public:
  explicit Metrics(int target_fps);

  void OnCapture(int64_t capture_us);          // 采集+色彩转换耗时
  void OnQueueWait(int64_t wait_us);           // 帧在队列里等待的时长
  void OnFrameDropped();                       // 队列满丢帧
  void OnQueueDepth(size_t depth);
  void OnVideoFrameSent(size_t bytes, bool keyframe);
  void OnAudioPacket(size_t bytes);
  void OnTransportStats(double fps, double encode_ms, int bitrate_kbps);  // 传输层每秒上报
  void OnRttMs(double rtt_ms);
  void OnPeerStatsJson(const std::string& raw);  // 记录 player 上报的 stats
  void SetTargetFps(int fps) { target_fps_ = fps; }

  // 生成一条 stats JSON 并重置本秒窗口
  std::string BuildStatsJson(int64_t now_ms);

  // 对端（player）关键指标摘要，用于日志
  std::string PeerSummary() const;

  uint64_t total_frames() const;
  uint64_t total_dropped() const;
  uint64_t total_bytes() const;
  uint64_t total_keyframes() const;

 private:
  mutable std::mutex mutex_;
  int target_fps_ = 60;

  int64_t window_start_ms_ = 0;
  uint64_t frames_in_window_ = 0;
  uint64_t bytes_in_window_ = 0;
  uint64_t audio_bytes_in_window_ = 0;
  uint64_t dropped_in_window_ = 0;
  double capture_us_sum_ = 0;
  uint64_t capture_samples_ = 0;
  double queue_us_sum_ = 0;
  uint64_t queue_samples_ = 0;

  double transport_fps_ = 0;
  double transport_encode_ms_ = 0;
  int transport_bitrate_kbps_ = 0;
  double rtt_ms_ = 0;
  size_t queue_depth_ = 0;

  uint64_t total_frames_ = 0;
  uint64_t total_dropped_ = 0;
  uint64_t total_bytes_ = 0;
  uint64_t total_keyframes_ = 0;
  uint64_t total_audio_packets_ = 0;

  double peer_fps_ = 0;
  double peer_bitrate_kbps_ = 0;
  double peer_rtt_ms_ = 0;
  double peer_jitter_ms_ = 0;
  double peer_decode_ms_ = 0;
  double peer_render_ms_ = 0;
  double peer_packets_lost_ = 0;
  double peer_recv_fps_ = 0;
};

}  // namespace cg