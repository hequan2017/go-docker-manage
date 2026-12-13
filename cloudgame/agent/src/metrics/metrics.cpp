#include "metrics/metrics.h"

#include <algorithm>
#include <cstdio>

#include "util/log.h"
#include "util/mini_json.h"
#include "util/win_util.h"

namespace cg {

Metrics::Metrics(int target_fps) : target_fps_(target_fps > 0 ? target_fps : 60) {
  window_start_ms_ = win::NowMs();
}

void Metrics::OnCapture(int64_t capture_us) {
  std::lock_guard<std::mutex> lock(mutex_);
  capture_us_sum_ += static_cast<double>(capture_us);
  ++capture_samples_;
}

void Metrics::OnQueueWait(int64_t wait_us) {
  std::lock_guard<std::mutex> lock(mutex_);
  queue_us_sum_ += static_cast<double>(wait_us);
  ++queue_samples_;
}

void Metrics::OnFrameDropped() {
  std::lock_guard<std::mutex> lock(mutex_);
  ++dropped_in_window_;
  ++total_dropped_;
}

void Metrics::OnQueueDepth(size_t depth) {
  std::lock_guard<std::mutex> lock(mutex_);
  queue_depth_ = depth;
}

void Metrics::OnVideoFrameSent(size_t bytes, bool keyframe) {
  std::lock_guard<std::mutex> lock(mutex_);
  ++frames_in_window_;
  ++total_frames_;
  bytes_in_window_ += bytes;
  total_bytes_ += bytes;
  if (keyframe) ++total_keyframes_;
}

void Metrics::OnAudioPacket(size_t bytes) {
  std::lock_guard<std::mutex> lock(mutex_);
  audio_bytes_in_window_ += bytes;
  ++total_audio_packets_;
}

void Metrics::OnTransportStats(double fps, double encode_ms, int bitrate_kbps) {
  std::lock_guard<std::mutex> lock(mutex_);
  transport_fps_ = fps;
  transport_encode_ms_ = encode_ms;
  if (bitrate_kbps > 0) transport_bitrate_kbps_ = bitrate_kbps;
}

void Metrics::OnRttMs(double rtt_ms) {
  std::lock_guard<std::mutex> lock(mutex_);
  rtt_ms_ = rtt_ms;
}

void Metrics::OnPeerStatsJson(const std::string& raw) {
  json::Value value;
  std::string err;
  if (!json::Value::Parse(raw, &value, &err)) {
    CG_LOG_DEBUG("解析 player stats 失败: %s", err.c_str());
    return;
  }
  std::lock_guard<std::mutex> lock(mutex_);
  peer_fps_ = value.GetDouble("fps", peer_fps_);
  peer_bitrate_kbps_ = value.GetDouble("bitrateKbps", peer_bitrate_kbps_);
  peer_rtt_ms_ = value.GetDouble("rttMs", peer_rtt_ms_);
  peer_jitter_ms_ = value.GetDouble("jitterMs", peer_jitter_ms_);
  peer_decode_ms_ = value.GetDouble("decodeMs", peer_decode_ms_);
  peer_render_ms_ = value.GetDouble("renderMs", peer_render_ms_);
  peer_packets_lost_ = value.GetDouble("packetsLost", peer_packets_lost_);
  peer_recv_fps_ = value.GetDouble("recvFps", peer_recv_fps_);
}

std::string Metrics::BuildStatsJson(int64_t now_ms) {
  std::lock_guard<std::mutex> lock(mutex_);

  const int64_t elapsed_ms = std::max<int64_t>(1, now_ms - window_start_ms_);
  const double seconds = static_cast<double>(elapsed_ms) / 1000.0;

  const double fps = transport_fps_ > 0 ? transport_fps_ : static_cast<double>(frames_in_window_) / seconds;
  double bitrate_kbps = static_cast<double>(bytes_in_window_) * 8.0 / 1000.0 / seconds;
  if (transport_bitrate_kbps_ > 0) bitrate_kbps = static_cast<double>(transport_bitrate_kbps_);
  const double capture_ms = capture_samples_ > 0 ? capture_us_sum_ / static_cast<double>(capture_samples_) / 1000.0 : 0.0;
  const double encode_ms = transport_encode_ms_;
  const double queue_ms = queue_samples_ > 0 ? queue_us_sum_ / static_cast<double>(queue_samples_) / 1000.0 : 0.0;
  const double audio_kbps = static_cast<double>(audio_bytes_in_window_) * 8.0 / 1000.0 / seconds;

  json::Writer writer;
  writer.BeginObject()
      .Key("type").Str("stats")
      .Key("side").Str("agent")
      .Key("fps").Num(fps)
      .Key("bitrateKbps").Num(bitrate_kbps)
      .Key("captureMs").Num(capture_ms)
      .Key("encodeMs").Num(encode_ms)
      .Key("queueMs").Num(queue_ms)
      .Key("rttMs").Num(rtt_ms_)
      .Key("queueDepth").Int(static_cast<int64_t>(queue_depth_))
      .Key("droppedFrames").Int(static_cast<int64_t>(dropped_in_window_))
      .Key("audioKbps").Num(audio_kbps)
      .Key("keyframes").Int(static_cast<int64_t>(total_keyframes_))
      .Key("totalFrames").Int(static_cast<int64_t>(total_frames_))
      .Key("targetFps").Int(target_fps_)
      .Key("t").Int(win::WallMs())
      .EndObject();
  if (!writer.ok()) {
    CG_LOG_WARN("stats JSON 构建失败（字段顺序有误）");
  }

  // 重置 1 秒窗口
  window_start_ms_ = now_ms;
  frames_in_window_ = 0;
  bytes_in_window_ = 0;
  audio_bytes_in_window_ = 0;
  dropped_in_window_ = 0;
  capture_us_sum_ = 0;
  capture_samples_ = 0;
  queue_us_sum_ = 0;
  queue_samples_ = 0;

  return writer.str();
}

uint64_t Metrics::total_frames() const {
  std::lock_guard<std::mutex> lock(mutex_);
  return total_frames_;
}

uint64_t Metrics::total_dropped() const {
  std::lock_guard<std::mutex> lock(mutex_);
  return total_dropped_;
}

uint64_t Metrics::total_bytes() const {
  std::lock_guard<std::mutex> lock(mutex_);
  return total_bytes_;
}

uint64_t Metrics::total_keyframes() const {
  std::lock_guard<std::mutex> lock(mutex_);
  return total_keyframes_;
}

std::string Metrics::PeerSummary() const {
  std::lock_guard<std::mutex> lock(mutex_);
  char buf[256];
  std::snprintf(buf, sizeof(buf), "player: fps=%.1f kbps=%.0f rtt=%.1fms jitter=%.1fms decode=%.2fms lost=%.0f",
                peer_fps_, peer_bitrate_kbps_, peer_rtt_ms_, peer_jitter_ms_, peer_decode_ms_, peer_packets_lost_);
  return std::string(buf);
}

}  // namespace cg