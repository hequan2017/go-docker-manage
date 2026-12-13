#include "transport/udp_transport.h"

#include <algorithm>
#include <chrono>
#include <cstring>

#include "audio/opus_encoder.h"
#include "encode/nvenc_core.h"
#include "net/udp_sender.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {

struct UdpTransport::Impl {
  StreamDescriptor descriptor;
  TransportCallbacks callbacks;
  net::UdpSender sender;
  NvencCore encoder;
  OpusAudioEncoder opus;
  bool started = false;

  std::mutex video_mutex;
  std::atomic<uint32_t> video_frame_id{1};
  std::atomic<uint32_t> audio_frame_id{1};
  std::atomic<bool> force_keyframe{false};

  std::mutex rate_mutex;
  int pending_bitrate_kbps = 0;
  int pending_fps = 0;

  std::mutex audio_mutex;
  std::vector<int16_t> audio_pending;

  mutable std::mutex stats_mutex;
  int64_t window_start_ms = 0;
  uint64_t window_frames = 0;
  uint64_t window_bytes = 0;
  uint64_t window_audio_bytes = 0;
  uint64_t total_bytes = 0;
  uint64_t total_frames = 0;
  uint64_t total_keyframes = 0;
  double window_encode_us = 0;
  uint64_t window_encode_samples = 0;
  double last_fps = 0;
  double last_encode_ms = 0;
  int last_bitrate_kbps = 0;
};

UdpTransport::UdpTransport() : impl_(std::make_unique<Impl>()) {}

UdpTransport::~UdpTransport() { Stop(); }

bool UdpTransport::Start(const StreamDescriptor& descriptor, TransportCallbacks callbacks, std::string* err) {
  Impl& im = *impl_;
  im.descriptor = descriptor;
  im.callbacks = std::move(callbacks);
  im.pending_bitrate_kbps = descriptor.bitrate_kbps;
  im.pending_fps = descriptor.fps;
  im.window_start_ms = win::NowMs();

  if (!im.sender.Open(descriptor.udp_port, err)) return false;
  im.descriptor.udp_port = im.sender.local_port();
  CG_LOG_INFO("UDP 传输就绪: 本地端口 %u，码率 %dkbps@%dfps", static_cast<unsigned>(im.sender.local_port()),
              descriptor.bitrate_kbps, descriptor.fps);
  im.started = true;
  return true;
}

void UdpTransport::Stop() {
  Impl& im = *impl_;
  if (!im.started) return;
  im.started = false;
  {
    std::lock_guard<std::mutex> lock(im.video_mutex);
    if (im.encoder.opened()) {
      im.encoder.Flush(
          [&im](const EncodedPacket& packet) {
            im.sender.SendMedia(MediaType::kVideo, im.video_frame_id.fetch_add(1), packet.data, packet.size,
                                packet.keyframe ? kFlagKeyframe : 0);
          },
          nullptr);
      im.encoder.Close();
    }
  }
  im.sender.Close();
}

bool UdpTransport::PushFrame(const CapturedFrame& frame, std::string* err) {
  Impl& im = *impl_;
  std::lock_guard<std::mutex> lock(im.video_mutex);

  if (frame.nv12.empty()) {
    if (err) *err = "UDP 传输需要 CPU NV12 帧（零拷贝模式仅用于 WebRTC）";
    return false;
  }

  // 应用运行中调整的目标码率/帧率
  {
    std::lock_guard<std::mutex> rate_lock(im.rate_mutex);
    if (im.pending_bitrate_kbps > 0 || im.pending_fps > 0) {
      im.encoder.SetRates(im.pending_bitrate_kbps > 0 ? im.pending_bitrate_kbps : im.encoder.bitrate_kbps(),
                          im.pending_fps > 0 ? im.pending_fps : im.encoder.fps());
      im.pending_bitrate_kbps = 0;
      im.pending_fps = 0;
    }
  }

  if (!im.encoder.opened()) {
    NvencParams params;
    params.width = frame.width;
    params.height = frame.height;
    params.fps = im.descriptor.fps;
    params.bitrate_kbps = im.descriptor.bitrate_kbps;
    if (!im.encoder.Open(params, err)) return false;
  }

  if (im.force_keyframe.exchange(false)) im.encoder.ForceKeyframe();

  uint64_t frame_bytes = 0;
  uint64_t sent_packets = 0;
  const int64_t begin_us = win::NowUs();
  const bool ok = im.encoder.Encode(frame.nv12.data(), frame.nv12.size(),
                                    [&](const EncodedPacket& packet) {
                                      const uint32_t frame_id = im.video_frame_id.fetch_add(1);
                                      const size_t sent = im.sender.SendMedia(
                                          MediaType::kVideo, frame_id, packet.data, packet.size,
                                          packet.keyframe ? kFlagKeyframe : 0);
                                      sent_packets += sent;
                                      frame_bytes += packet.size;
                                      std::lock_guard<std::mutex> stats_lock(im.stats_mutex);
                                      im.window_bytes += packet.size;
                                      im.total_bytes += packet.size;
                                      if (packet.keyframe) ++im.total_keyframes;
                                    },
                                    err);
  const int64_t elapsed_us = win::NowUs() - begin_us;

  if (sent_packets == 0 && im.sender.has_peer() && ok) {
    CG_LOG_DEBUG("UDP 未能发出视频包（对端地址未就绪或网络错误）");
  }
  (void)frame_bytes;

  {
    std::lock_guard<std::mutex> stats_lock(im.stats_mutex);
    ++im.window_frames;
    ++im.total_frames;
    im.window_encode_us += static_cast<double>(elapsed_us);
    ++im.window_encode_samples;
  }
  return ok;
}

void UdpTransport::PushAudio(const int16_t* pcm, int frames) {
  Impl& im = *impl_;
  if (!im.descriptor.audio || !pcm || frames <= 0) return;

  std::lock_guard<std::mutex> lock(im.audio_mutex);
  if (!im.opus.IsOpen()) {
    std::string err;
    if (!im.opus.Open(48000, 2, im.descriptor.audio_bitrate_kbps, &err)) {
      CG_LOG_ERROR("Opus 初始化失败，本次会话无音频: %s", err.c_str());
      return;
    }
  }

  im.audio_pending.insert(im.audio_pending.end(), pcm, pcm + static_cast<size_t>(frames) * 2);
  const size_t frame_samples = static_cast<size_t>(im.opus.frame_size());
  size_t offset = 0;
  while (im.audio_pending.size() - offset >= frame_samples * 2) {
    std::vector<uint8_t> packet;
    std::string err;
    if (im.opus.Encode(im.audio_pending.data() + offset, static_cast<int>(frame_samples), &packet, &err)) {
      const size_t sent = im.sender.SendMedia(MediaType::kAudio, im.audio_frame_id.fetch_add(1), packet.data(),
                                              packet.size(), 0);
      if (sent > 0) {
        std::lock_guard<std::mutex> stats_lock(im.stats_mutex);
        // 音频单独计数：stats.bitrateKbps 只表示视频码率，audioKbps 表示已编码音频码率
        im.window_audio_bytes += packet.size();
      }
    } else if (!err.empty()) {
      CG_LOG_WARN("Opus 编码失败: %s", err.c_str());
    }
    offset += frame_samples * 2;
  }
  if (offset > 0) im.audio_pending.erase(im.audio_pending.begin(), im.audio_pending.begin() + static_cast<long>(offset));
}

void UdpTransport::ForceKeyframe() { impl_->force_keyframe.store(true); }

bool UdpTransport::SetTargetBitrate(int bitrate_kbps) {
  if (bitrate_kbps <= 0) return false;
  std::lock_guard<std::mutex> lock(impl_->rate_mutex);
  impl_->pending_bitrate_kbps = bitrate_kbps;
  return true;
}

bool UdpTransport::SetTargetFps(int fps) {
  if (fps <= 0) return false;
  std::lock_guard<std::mutex> lock(impl_->rate_mutex);
  impl_->pending_fps = fps;
  return true;
}

bool UdpTransport::SetPeerAddress(const std::string& host, uint16_t port, std::string* err) {
  if (host.empty() || port == 0) {
    if (err) *err = "client-ready 缺少 host/port";
    return false;
  }
  if (!impl_->sender.SetPeer(host, port, err)) return false;
  CG_LOG_INFO("播放端 UDP 地址: %s:%u", host.c_str(), static_cast<unsigned>(port));
  return true;
}

TransportStats UdpTransport::stats() const {
  Impl& im = *impl_;
  std::lock_guard<std::mutex> stats_lock(im.stats_mutex);
  const int64_t now_ms = win::NowMs();
  const int64_t elapsed_ms = std::max<int64_t>(1, now_ms - im.window_start_ms);
  TransportStats out;
  out.fps = static_cast<double>(im.window_frames) * 1000.0 / static_cast<double>(elapsed_ms);
  out.encode_ms = im.window_encode_samples > 0 ? im.window_encode_us / static_cast<double>(im.window_encode_samples) / 1000.0 : 0.0;
  out.bitrate_kbps =
      static_cast<int>(static_cast<double>(im.window_bytes) * 8.0 / 1000.0 / (static_cast<double>(elapsed_ms) / 1000.0));
  out.audio_kbps =
      static_cast<int>(static_cast<double>(im.window_audio_bytes) * 8.0 / 1000.0 / (static_cast<double>(elapsed_ms) / 1000.0));
  out.frames_sent = im.total_frames;
  out.bytes_sent = im.total_bytes;
  out.keyframes = im.total_keyframes;
  im.window_start_ms = now_ms;
  im.window_frames = 0;
  im.window_bytes = 0;
  im.window_audio_bytes = 0;
  im.window_encode_us = 0;
  im.window_encode_samples = 0;
  return out;
}

uint16_t UdpTransport::local_udp_port() const { return impl_->sender.local_port(); }

}  // namespace cg