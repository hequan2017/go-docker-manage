#include "net/udp_sender.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <cstring>
#include <mutex>
#include <vector>

#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace net {
namespace {

constexpr size_t kPayloadPerPacket = kMaxDatagram - kMediaHeaderSize;  // 1184

void EnsureWinsock() {
  static std::once_flag once;
  std::call_once(once, []() {
    WSADATA data;
    const int rc = WSAStartup(MAKEWORD(2, 2), &data);
    if (rc != 0) {
      CG_LOG_ERROR("WSAStartup 失败: %s", win::LastErrorString(static_cast<unsigned long>(rc)).c_str());
    }
  });
}

}  // namespace

struct UdpSender::Impl {
  SOCKET sock = INVALID_SOCKET;
  sockaddr_in peer{};
  bool has_peer = false;
  uint16_t local_port = 0;
  std::mutex mutex;
  uint64_t packets = 0;
  uint64_t bytes = 0;
};

UdpSender::UdpSender() : impl_(std::make_unique<Impl>()) {}

UdpSender::~UdpSender() { Close(); }

bool UdpSender::Open(uint16_t local_port, std::string* err) {
  EnsureWinsock();
  std::lock_guard<std::mutex> lock(impl_->mutex);
  if (impl_->sock != INVALID_SOCKET) return true;

  const SOCKET sock = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
  if (sock == INVALID_SOCKET) {
    *err = "创建 UDP socket 失败: " + win::LastErrorString();
    return false;
  }

  sockaddr_in addr{};
  addr.sin_family = AF_INET;
  addr.sin_addr.s_addr = htonl(INADDR_ANY);
  addr.sin_port = htons(local_port);
  if (bind(sock, reinterpret_cast<sockaddr*>(&addr), sizeof(addr)) == SOCKET_ERROR) {
    *err = "绑定 UDP 端口 " + std::to_string(static_cast<unsigned>(local_port)) + " 失败: " + win::LastErrorString();
    closesocket(sock);
    return false;
  }

  int actual_len = sizeof(addr);
  if (getsockname(sock, reinterpret_cast<sockaddr*>(&addr), &actual_len) == 0) {
    impl_->local_port = ntohs(addr.sin_port);
  } else {
    impl_->local_port = local_port;
  }

  // 发送缓冲放大一些，避免突发关键帧丢包；发送超时防止阻塞采集线程
  int sndbuf = 1 << 20;
  setsockopt(sock, SOL_SOCKET, SO_SNDBUF, reinterpret_cast<const char*>(&sndbuf), sizeof(sndbuf));
  DWORD send_timeout = 100;
  setsockopt(sock, SOL_SOCKET, SO_SNDTIMEO, reinterpret_cast<const char*>(&send_timeout), sizeof(send_timeout));

  impl_->sock = sock;
  return true;
}

void UdpSender::Close() {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  if (impl_->sock != INVALID_SOCKET) {
    closesocket(impl_->sock);
    impl_->sock = INVALID_SOCKET;
  }
  impl_->has_peer = false;
}

bool UdpSender::SetPeer(const std::string& host, uint16_t port, std::string* err) {
  EnsureWinsock();
  sockaddr_in addr{};
  addr.sin_family = AF_INET;
  addr.sin_port = htons(port);
  if (inet_pton(AF_INET, host.c_str(), &addr.sin_addr) != 1) {
    addrinfo hints{};
    hints.ai_family = AF_INET;
    hints.ai_socktype = SOCK_DGRAM;
    addrinfo* result = nullptr;
    const int rc = getaddrinfo(host.c_str(), nullptr, &hints, &result);
    if (rc != 0 || !result) {
      *err = "解析播放端地址失败: " + host;
      return false;
    }
    addr.sin_addr = reinterpret_cast<sockaddr_in*>(result->ai_addr)->sin_addr;
    freeaddrinfo(result);
  }

  std::lock_guard<std::mutex> lock(impl_->mutex);
  impl_->peer = addr;
  impl_->has_peer = true;
  return true;
}

bool UdpSender::has_peer() const {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  return impl_->has_peer;
}

uint16_t UdpSender::local_port() const {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  return impl_->local_port;
}

size_t UdpSender::SendMedia(MediaType type, uint32_t frame_id, const uint8_t* payload, size_t len,
                            uint16_t flags) {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  if (impl_->sock == INVALID_SOCKET || !impl_->has_peer) return 0;

  size_t fragments = (len == 0) ? 1 : (len + kPayloadPerPacket - 1) / kPayloadPerPacket;
  if (fragments > 0xFFFF) {
    CG_LOG_ERROR("单帧过大（%zu 字节，%zu 片），超过协议上限，丢弃", len, fragments);
    return 0;
  }

  uint8_t datagram[kMaxDatagram];
  size_t sent = 0;
  for (size_t i = 0; i < fragments; ++i) {
    MediaHeader header{};
    header.magic = htons(kMagic);
    header.version = kVersion;
    header.type = static_cast<uint8_t>(type);
    header.frame_id = htonl(frame_id);
    header.fragment_index = htons(static_cast<uint16_t>(i));
    header.fragment_count = htons(static_cast<uint16_t>(fragments));
    uint16_t fragment_flags = 0;
    if (i == 0) fragment_flags |= flags;
    if (i + 1 == fragments) fragment_flags |= kFlagEndOfFrame;
    header.flags = htons(fragment_flags);
    header.reserved = 0;

    std::memcpy(datagram, &header, kMediaHeaderSize);
    const size_t offset = i * kPayloadPerPacket;
    const size_t chunk = (len > offset) ? ((len - offset > kPayloadPerPacket) ? kPayloadPerPacket : len - offset) : 0;
    if (chunk > 0) std::memcpy(datagram + kMediaHeaderSize, payload + offset, chunk);

    const int n = sendto(impl_->sock, reinterpret_cast<const char*>(datagram), static_cast<int>(kMediaHeaderSize + chunk), 0,
                         reinterpret_cast<const sockaddr*>(&impl_->peer), sizeof(impl_->peer));
    if (n == SOCKET_ERROR) {
      const int wsa = WSAGetLastError();
      // 发送失败不致命（对端未启动/网络抖动），只记一次便于排查
      static int failures = 0;
      if (++failures % 100 == 1) {
        CG_LOG_WARN("UDP 发送失败（累计 %d 次）: %s", failures, win::LastErrorString(static_cast<unsigned long>(wsa)).c_str());
      }
      continue;
    }
    ++sent;
    ++impl_->packets;
    impl_->bytes += static_cast<uint64_t>(n);
  }
  return sent;
}

uint64_t UdpSender::packets_sent() const {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  return impl_->packets;
}

uint64_t UdpSender::bytes_sent() const {
  std::lock_guard<std::mutex> lock(impl_->mutex);
  return impl_->bytes;
}

}  // namespace net
}  // namespace cg
