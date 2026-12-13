#include "net/udp_receiver.h"

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <algorithm>
#include <cstring>
#include <string>

#include "util/clock.h"
#include "util/log.h"

namespace cg {
namespace {

constexpr size_t kMaxPendingFrames = 16;      // 同时缓存的重组帧上限
constexpr int64_t kDropLogIntervalUs = 1000000;  // 丢帧日志最多 1 秒一条

bool IsOlderOrSame(uint32_t value, uint32_t reference) {
  // 帧号单调递增且可能回绕，用有符号差值判断先后。
  return static_cast<int32_t>(value - reference) <= 0;
}

}  // namespace

UdpReceiver::UdpReceiver() = default;

UdpReceiver::~UdpReceiver() { Stop(); }

bool UdpReceiver::Start(VideoCallback on_video, AudioCallback on_audio, KeyframeCallback on_keyframe,
                        std::string* error) {
  if (running_.load()) return false;

  on_video_ = std::move(on_video);
  on_audio_ = std::move(on_audio);
  on_keyframe_ = std::move(on_keyframe);

  SOCKET handle = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
  if (handle == INVALID_SOCKET) {
    if (error) *error = "创建 UDP socket 失败：" + std::to_string(WSAGetLastError());
    return false;
  }

  // 4MB 接收缓冲，避免 1080p60 突发时内核丢包（实际生效值受系统上限约束）。
  int receive_buffer = 4 * 1024 * 1024;
  setsockopt(handle, SOL_SOCKET, SO_RCVBUF, reinterpret_cast<const char*>(&receive_buffer),
             sizeof(receive_buffer));

  u_long non_blocking = 1;
  ioctlsocket(handle, FIONBIO, &non_blocking);

  sockaddr_in address{};
  address.sin_family = AF_INET;
  address.sin_addr.s_addr = htonl(INADDR_ANY);
  address.sin_port = 0;  // 由系统分配临时端口，通过 client-ready 告知 agent
  if (bind(handle, reinterpret_cast<sockaddr*>(&address), sizeof(address)) == SOCKET_ERROR) {
    const int code = WSAGetLastError();
    closesocket(handle);
    if (error) *error = "绑定 UDP 端口失败：" + std::to_string(code);
    return false;
  }

  int address_length = sizeof(address);
  if (getsockname(handle, reinterpret_cast<sockaddr*>(&address), &address_length) == 0) {
    local_port_ = ntohs(address.sin_port);
  }

  socket_.store(static_cast<uintptr_t>(handle));
  running_.store(true);
  thread_ = std::thread(&UdpReceiver::ReceiveLoop, this);
  CG_LOG_INFO("UDP 回退链路已绑定 0.0.0.0:%u（等待 agent 推流）", local_port_);
  return true;
}

void UdpReceiver::Stop() {
  running_.store(false);
  const uintptr_t handle = socket_.load();
  if (handle != kInvalidSocket) {
    shutdown(static_cast<SOCKET>(handle), SD_BOTH);
  }
  if (thread_.joinable()) thread_.join();
  const uintptr_t remaining = socket_.exchange(kInvalidSocket);
  if (remaining != kInvalidSocket) {
    closesocket(static_cast<SOCKET>(remaining));
  }
}

UdpReceiver::Stats UdpReceiver::Snapshot() const {
  std::lock_guard<std::mutex> lock(stats_mutex_);
  return stats_;
}

void UdpReceiver::ReceiveLoop() {
  std::vector<uint8_t> buffer(2048);
  while (running_.load()) {
    const SOCKET handle = static_cast<SOCKET>(socket_.load());
    if (handle == INVALID_SOCKET) break;

    fd_set readable;
    FD_ZERO(&readable);
    FD_SET(handle, &readable);
    timeval timeout{0, 20 * 1000};
    const int selected = select(0, &readable, nullptr, nullptr, &timeout);
    if (selected == SOCKET_ERROR) {
      const int code = WSAGetLastError();
      if (code == WSAENOTSOCK) break;
      continue;
    }
    if (selected > 0) {
      // socket 已设为非阻塞，这里把就绪的包一次性收干净，避免积压。
      while (running_.load()) {
        const int received = recv(handle, reinterpret_cast<char*>(buffer.data()),
                                  static_cast<int>(buffer.size()), 0);
        if (received == SOCKET_ERROR) break;
        if (received <= 0) break;
        HandleDatagram(buffer.data(), static_cast<size_t>(received), NowUs());
      }
    }
    DropExpired(NowUs());
  }

  const uintptr_t remaining = socket_.exchange(kInvalidSocket);
  if (remaining != kInvalidSocket) {
    closesocket(static_cast<SOCKET>(remaining));
  }
}

void UdpReceiver::HandleDatagram(const uint8_t* data, size_t length, int64_t now_us) {
  if (length < kMediaHeaderSize) return;
  if (length > 1500) return;  // 超过 MTU 的包按异常丢弃

  MediaHeader header{};
  memcpy(&header, data, kMediaHeaderSize);
  if (ntohs(header.magic) != kMagic) return;
  if (header.version != kVersion) return;

  header.magic = ntohs(header.magic);
  header.frame_id = ntohl(header.frame_id);
  header.fragment_index = ntohs(header.fragment_index);
  header.fragment_count = ntohs(header.fragment_count);
  header.flags = ntohs(header.flags);

  if (header.fragment_count == 0 || header.fragment_index >= header.fragment_count) return;

  const uint8_t* payload = data + kMediaHeaderSize;
  const size_t payload_length = length - kMediaHeaderSize;

  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    ++stats_.packets;
    stats_.bytes += length;
    stats_.last_packet_us = now_us;
  }

  switch (static_cast<MediaType>(header.type)) {
    case MediaType::kVideo:
      HandleVideo(header, payload, payload_length, now_us);
      break;
    case MediaType::kAudio:
      HandleAudio(header, payload, payload_length, now_us);
      break;
    case MediaType::kStats:
    case MediaType::kControl:
    case MediaType::kPing:
    case MediaType::kPong:
      // 统计/控制包当前不参与渲染；后续弱网阶段在这里接 NACK/FEC 反馈。
      break;
    default:
      break;
  }
}

void UdpReceiver::HandleVideo(const MediaHeader& header, const uint8_t* payload, size_t length,
                              int64_t now_us) {
  const uint32_t frame_id = header.frame_id;

  if (header.fragment_count == 1) {
    if (has_completed_video_ && IsOlderOrSame(frame_id, last_completed_video_)) return;
    VideoFrame frame;
    frame.frame_id = frame_id;
    frame.keyframe = (header.flags & kFlagKeyframe) != 0;
    frame.recv_us = now_us;
    frame.data.assign(payload, payload + length);
    has_completed_video_ = true;
    last_completed_video_ = frame_id;
    EmitVideo(std::move(frame));
    return;
  }

  if (has_completed_video_ && IsOlderOrSame(frame_id, last_completed_video_)) return;

  auto iterator = pending_video_.find(frame_id);
  if (iterator == pending_video_.end()) {
    if (pending_video_.size() >= kMaxPendingFrames) {
      // 缓存打满：丢掉序号最老的半成品帧
      uint32_t oldest_id = 0;
      bool found = false;
      for (const auto& entry : pending_video_) {
        if (!found || static_cast<int32_t>(entry.first - oldest_id) < 0) {
          oldest_id = entry.first;
          found = true;
        }
      }
      if (found) {
        auto oldest = pending_video_.find(oldest_id);
        if (oldest != pending_video_.end()) {
          {
            std::lock_guard<std::mutex> lock(stats_mutex_);
            stats_.fragments_lost += oldest->second.count - oldest->second.received;
            ++stats_.frames_dropped;
          }
          pending_video_.erase(oldest);
        }
      }
    }
    Assembly assembly;
    assembly.count = header.fragment_count;
    assembly.start_us = now_us;
    assembly.parts.resize(header.fragment_count);
    iterator = pending_video_.emplace(frame_id, std::move(assembly)).first;
  }

  Assembly& assembly = iterator->second;
  if (header.fragment_count != assembly.count) return;  // 同一 frame_id 的分片数不一致，丢弃
  assembly.flags |= header.flags;

  if (assembly.parts[header.fragment_index].empty()) {
    assembly.parts[header.fragment_index].assign(payload, payload + length);
    assembly.bytes += length;
    ++assembly.received;
  }

  if (header.fragment_index == 0 && (header.flags & kFlagKeyframe) != 0) {
    // 新的 IDR 已经开始，比它更老的半成品帧即使收齐也没有展示价值。
    DropStalePending(frame_id);
  }

  if (assembly.received == assembly.count) {
    CompleteVideo(frame_id, &assembly);
    pending_video_.erase(iterator);
  }
}

void UdpReceiver::HandleAudio(const MediaHeader& header, const uint8_t* payload, size_t length,
                              int64_t now_us) {
  const uint32_t packet_id = header.frame_id;

  if (header.fragment_count == 1) {
    if (has_completed_audio_ && IsOlderOrSame(packet_id, last_completed_audio_)) return;
    has_completed_audio_ = true;
    last_completed_audio_ = packet_id;
    {
      std::lock_guard<std::mutex> lock(stats_mutex_);
      ++stats_.audio_packets;
    }
    if (on_audio_) on_audio_(payload, length, now_us);
    return;
  }

  if (has_completed_audio_ && IsOlderOrSame(packet_id, last_completed_audio_)) return;

  auto iterator = pending_audio_.find(packet_id);
  if (iterator == pending_audio_.end()) {
    if (pending_audio_.size() >= kMaxPendingFrames) {
      pending_audio_.erase(pending_audio_.begin());
    }
    Assembly assembly;
    assembly.count = header.fragment_count;
    assembly.start_us = now_us;
    assembly.parts.resize(header.fragment_count);
    iterator = pending_audio_.emplace(packet_id, std::move(assembly)).first;
  }

  Assembly& assembly = iterator->second;
  if (header.fragment_count != assembly.count) return;
  if (assembly.parts[header.fragment_index].empty()) {
    assembly.parts[header.fragment_index].assign(payload, payload + length);
    assembly.bytes += length;
    ++assembly.received;
  }
  if (assembly.received == assembly.count) {
    CompleteAudio(packet_id, &assembly);
    pending_audio_.erase(iterator);
  }
}

void UdpReceiver::CompleteVideo(uint32_t frame_id, Assembly* assembly) {
  VideoFrame frame;
  frame.frame_id = frame_id;
  frame.keyframe = (assembly->flags & kFlagKeyframe) != 0;
  frame.recv_us = NowUs();
  frame.data.reserve(assembly->bytes);
  for (const auto& part : assembly->parts) {
    frame.data.insert(frame.data.end(), part.begin(), part.end());
  }
  has_completed_video_ = true;
  last_completed_video_ = frame_id;
  EmitVideo(std::move(frame));
}

void UdpReceiver::CompleteAudio(uint32_t packet_id, Assembly* assembly) {
  std::vector<uint8_t> payload;
  payload.reserve(assembly->bytes);
  for (const auto& part : assembly->parts) {
    payload.insert(payload.end(), part.begin(), part.end());
  }
  has_completed_audio_ = true;
  last_completed_audio_ = packet_id;
  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    ++stats_.audio_packets;
  }
  if (on_audio_) on_audio_(payload.data(), payload.size(), NowUs());
}

void UdpReceiver::EmitVideo(VideoFrame&& frame) {
  const int64_t now_us = frame.recv_us;
  if (last_frame_arrival_us_ != 0) {
    const int64_t interval = now_us - last_frame_arrival_us_;
    if (last_frame_interval_us_ > 0) {
      int64_t difference = interval - last_frame_interval_us_;
      if (difference < 0) difference = -difference;
      jitter_us_ += (difference - jitter_us_) / 16;  // RFC3550 式指数滑动平均
    }
    last_frame_interval_us_ = interval;
  }
  last_frame_arrival_us_ = now_us;

  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    ++stats_.frames;
    stats_.jitter_ms = static_cast<double>(jitter_us_) / 1000.0;
  }
  if (on_video_) on_video_(std::move(frame));
}

void UdpReceiver::DropExpired(int64_t now_us) {
  constexpr int64_t kTimeoutUs = static_cast<int64_t>(kFragmentTimeoutMs) * 1000;
  bool dropped_video = false;

  for (auto iterator = pending_video_.begin(); iterator != pending_video_.end();) {
    if (now_us - iterator->second.start_us > kTimeoutUs) {
      {
        std::lock_guard<std::mutex> lock(stats_mutex_);
        stats_.fragments_lost += iterator->second.count - iterator->second.received;
        ++stats_.frames_dropped;
      }
      CG_LOG_WARN("视频帧 %u 重组超时：缺 %u 片，整帧丢弃", iterator->first,
                  static_cast<unsigned>(iterator->second.count - iterator->second.received));
      iterator = pending_video_.erase(iterator);
      dropped_video = true;
    } else {
      ++iterator;
    }
  }

  for (auto iterator = pending_audio_.begin(); iterator != pending_audio_.end();) {
    if (now_us - iterator->second.start_us > kTimeoutUs) {
      iterator = pending_audio_.erase(iterator);
    } else {
      ++iterator;
    }
  }

  if (dropped_video) RequestKeyframe(now_us);
}

void UdpReceiver::DropStalePending(uint32_t frame_id) {
  for (auto iterator = pending_video_.begin(); iterator != pending_video_.end();) {
    if (static_cast<int32_t>(iterator->first - frame_id) < 0) {
      {
        std::lock_guard<std::mutex> lock(stats_mutex_);
        stats_.fragments_lost += iterator->second.count - iterator->second.received;
        ++stats_.frames_dropped;
      }
      iterator = pending_video_.erase(iterator);
    } else {
      ++iterator;
    }
  }
}

void UdpReceiver::RequestKeyframe(int64_t now_us) {
  if (!on_keyframe_) return;
  const int64_t last = last_keyframe_request_us_.load();
  if (now_us - last < 1000000) return;  // 1 秒节流
  last_keyframe_request_us_.store(now_us);
  CG_LOG_WARN("丢包导致花屏风险，向 agent 请求关键帧");
  on_keyframe_();
}

}  // namespace cg
