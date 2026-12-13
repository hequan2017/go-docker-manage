#include "net/ws_client.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <algorithm>
#include <array>
#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <random>
#include <vector>

#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace net {
namespace {

constexpr const char* kAcceptGuid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";
// 单帧/分片消息上限：与 signaling（handler/ws.go 的 1<<20）和 player（1 MiB）对齐。
// 目前最大的消息是 SDP，远小于 1 MiB。
constexpr size_t kMaxFramePayload = 1u << 20;  // 1 MiB
constexpr int kConnectTimeoutMs = 5000;
constexpr int kRecvTimeoutMs = 200;   // SO_RCVTIMEO，用于快速响应停止
constexpr int kSendTimeoutMs = 2000;
constexpr int kPingIntervalMs = 15000;
constexpr int kDeadTimeoutMs = 30000;

inline uint32_t RotateLeft(uint32_t v, int s) { return (v << s) | (v >> (32 - s)); }

void Sha1Block(uint32_t h[5], const uint8_t* p) {
  uint32_t w[80];
  for (int i = 0; i < 16; ++i) {
    w[i] = (static_cast<uint32_t>(p[i * 4]) << 24) | (static_cast<uint32_t>(p[i * 4 + 1]) << 16) |
           (static_cast<uint32_t>(p[i * 4 + 2]) << 8) | static_cast<uint32_t>(p[i * 4 + 3]);
  }
  for (int i = 16; i < 80; ++i) {
    w[i] = RotateLeft(w[i - 3] ^ w[i - 8] ^ w[i - 14] ^ w[i - 16], 1);
  }
  uint32_t a = h[0], b = h[1], c = h[2], d = h[3], e = h[4];
  for (int i = 0; i < 80; ++i) {
    uint32_t f = 0;
    uint32_t k = 0;
    if (i < 20) {
      f = (b & c) | ((~b) & d);
      k = 0x5A827999u;
    } else if (i < 40) {
      f = b ^ c ^ d;
      k = 0x6ED9EBA1u;
    } else if (i < 60) {
      f = (b & c) | (b & d) | (c & d);
      k = 0x8F1BBCDCu;
    } else {
      f = b ^ c ^ d;
      k = 0xCA62C1D6u;
    }
    const uint32_t t = RotateLeft(a, 5) + f + e + k + w[i];
    e = d;
    d = c;
    c = RotateLeft(b, 30);
    b = a;
    a = t;
  }
  h[0] += a;
  h[1] += b;
  h[2] += c;
  h[3] += d;
  h[4] += e;
}

std::array<uint8_t, 20> Sha1(const std::string& data) {
  uint32_t h[5] = {0x67452301u, 0xEFCDAB89u, 0x98BADCFEu, 0x10325476u, 0xC3D2E1F0u};
  size_t offset = 0;
  const size_t len = data.size();
  while (offset + 64 <= len) {
    Sha1Block(h, reinterpret_cast<const uint8_t*>(data.data()) + offset);
    offset += 64;
  }

  uint8_t tail[128];
  std::memset(tail, 0, sizeof(tail));
  const size_t rest = len - offset;
  if (rest > 0) std::memcpy(tail, data.data() + offset, rest);
  tail[rest] = 0x80;
  const size_t total = (rest + 1 + 8 <= 64) ? 64 : 128;
  const uint64_t bits = static_cast<uint64_t>(len) * 8;
  for (int i = 0; i < 8; ++i) {
    tail[total - 1 - static_cast<size_t>(i)] = static_cast<uint8_t>(bits >> (8 * i));
  }
  Sha1Block(h, tail);
  if (total == 128) Sha1Block(h, tail + 64);

  std::array<uint8_t, 20> out{};
  for (int i = 0; i < 5; ++i) {
    out[static_cast<size_t>(i) * 4 + 0] = static_cast<uint8_t>(h[i] >> 24);
    out[static_cast<size_t>(i) * 4 + 1] = static_cast<uint8_t>(h[i] >> 16);
    out[static_cast<size_t>(i) * 4 + 2] = static_cast<uint8_t>(h[i] >> 8);
    out[static_cast<size_t>(i) * 4 + 3] = static_cast<uint8_t>(h[i]);
  }
  return out;
}

std::string Base64(const uint8_t* data, size_t len) {
  static const char kTable[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  std::string out;
  out.reserve((len + 2) / 3 * 4);
  size_t i = 0;
  while (i + 3 <= len) {
    const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) | (static_cast<uint32_t>(data[i + 1]) << 8) |
                       static_cast<uint32_t>(data[i + 2]);
    out.push_back(kTable[(v >> 18) & 0x3F]);
    out.push_back(kTable[(v >> 12) & 0x3F]);
    out.push_back(kTable[(v >> 6) & 0x3F]);
    out.push_back(kTable[v & 0x3F]);
    i += 3;
  }
  const size_t rest = len - i;
  if (rest == 1) {
    const uint32_t v = static_cast<uint32_t>(data[i]) << 16;
    out.push_back(kTable[(v >> 18) & 0x3F]);
    out.push_back(kTable[(v >> 12) & 0x3F]);
    out.append("==");
  } else if (rest == 2) {
    const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) | (static_cast<uint32_t>(data[i + 1]) << 8);
    out.push_back(kTable[(v >> 18) & 0x3F]);
    out.push_back(kTable[(v >> 12) & 0x3F]);
    out.push_back(kTable[(v >> 6) & 0x3F]);
    out.push_back('=');
  }
  return out;
}

void FillRandom(uint8_t* buf, size_t len) {
  static thread_local std::mt19937 engine{std::random_device{}()};
  std::uniform_int_distribution<int> dist(0, 255);
  for (size_t i = 0; i < len; ++i) buf[i] = static_cast<uint8_t>(dist(engine));
}

std::string ToLower(std::string s) {
  for (auto& c : s) {
    if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
  }
  return s;
}

std::string Trim(std::string s) {
  while (!s.empty() && (s.front() == ' ' || s.front() == '\t' || s.front() == '\r' || s.front() == '\n')) s.erase(s.begin());
  while (!s.empty() && (s.back() == ' ' || s.back() == '\t' || s.back() == '\r' || s.back() == '\n')) s.pop_back();
  return s;
}

}  // namespace

WsClient::WsClient(std::string url, WsCallbacks callbacks) : url_(std::move(url)), cb_(std::move(callbacks)) {}

WsClient::~WsClient() { Stop(); }

void WsClient::EnsureWinsock() {
  static std::once_flag once;
  std::call_once(once, []() {
    WSADATA data;
    const int rc = WSAStartup(MAKEWORD(2, 2), &data);
    if (rc != 0) {
      CG_LOG_ERROR("WSAStartup 失败: %s", win::LastErrorString(static_cast<unsigned long>(rc)).c_str());
    }
  });
}

bool WsClient::ParseUrl(const std::string& url, Url* out, std::string* err) {
  std::string rest;
  if (url.compare(0, 5, "ws://") == 0) {
    rest = url.substr(5);
  } else if (url.compare(0, 6, "wss://") == 0) {
    *err = "暂不支持 wss://（需要 TLS），请使用 ws://";
    return false;
  } else if (url.compare(0, 7, "http://") == 0) {
    rest = url.substr(7);
  } else {
    *err = "信令地址必须以 ws:// 开头，例如 ws://127.0.0.1:8443/ws";
    return false;
  }

  const size_t slash = rest.find('/');
  std::string authority = (slash == std::string::npos) ? rest : rest.substr(0, slash);
  out->path = (slash == std::string::npos) ? "/" : rest.substr(slash);
  if (authority.empty()) {
    *err = "信令地址缺少主机名";
    return false;
  }

  std::string host = authority;
  uint16_t port = 80;
  const size_t colon = authority.rfind(':');
  if (colon != std::string::npos) {
    host = authority.substr(0, colon);
    const std::string port_str = authority.substr(colon + 1);
    if (port_str.empty()) {
      *err = "信令地址端口为空";
      return false;
    }
    const long p = std::strtol(port_str.c_str(), nullptr, 10);
    if (p <= 0 || p > 65535) {
      *err = "信令地址端口非法: " + port_str;
      return false;
    }
    port = static_cast<uint16_t>(p);
  }
  if (host.empty()) {
    *err = "信令地址缺少主机名";
    return false;
  }
  out->host = host;
  out->port = port;
  return true;
}

void WsClient::Start() {
  if (running_.exchange(true)) return;

  std::string err;
  if (!ParseUrl(url_, &parsed_, &err)) {
    SetLastError(err);
    CG_LOG_ERROR("信令地址解析失败: %s", err.c_str());
    running_.store(false);
    // 参数错误不会再有网络线程重试：立即回调 on_closed，让上层退出而不是静默挂住
    // （例如 --signaling wss://... 目前不支持，旧实现会一直停在“等待播放端”）。
    if (cb_.on_closed) cb_.on_closed(err);
    return;
  }

  CG_LOG_INFO("开始连接信令: %s:%u%s", parsed_.host.c_str(), static_cast<unsigned>(parsed_.port), parsed_.path.c_str());
  thread_ = std::thread(&WsClient::ThreadMain, this);
}

void WsClient::Stop() {
  if (!running_.exchange(false)) {
    if (thread_.joinable()) thread_.join();
    return;
  }
  // 尽量发关闭帧（失败也无所谓，连接即将关闭）
  if (connected_.load()) {
    SendFrame(0x8, nullptr, 0);
  }
  if (thread_.joinable()) thread_.join();
  const uintptr_t s = sock_.exchange(kInvalidSock);
  if (s != kInvalidSock) closesocket(static_cast<SOCKET>(s));
  connected_.store(false);
}

void WsClient::ThreadMain() {
  int attempt = 0;
  while (running_.load()) {
    std::string err;
    if (!ConnectOnce(&err)) {
      SetLastError(err);
      if (fatal_code_.load() != 0) {
        // 令牌失效/被拒绝（HTTP 401/403）：重连不会成功，停止并让上层退出。
        CG_LOG_ERROR("信令连接不可恢复（%d）：%s；停止自动重连", fatal_code_.load(), err.c_str());
        if (cb_.on_closed) cb_.on_closed(err);
        break;
      }
      // 指数退避：0.5s, 1s, 2s, 4s, 8s, 上限 10s，带 ±20% 抖动
      int delay = 500;
      for (int i = 0; i < std::min(attempt, 5); ++i) delay *= 2;
      delay = std::min(delay, 10000);
      const int jitter = static_cast<int>(delay * 0.2);
      delay += (jitter > 0) ? (static_cast<int>(std::rand()) % (2 * jitter + 1) - jitter) : 0;
      if (delay < 200) delay = 200;
      ++attempt;
      CG_LOG_WARN("连接信令失败（第 %d 次）：%s；%d ms 后重试", attempt, err.c_str(), delay);
      for (int slept = 0; slept < delay && running_.load(); slept += 50) {
        Sleep(50);
      }
      continue;
    }

    attempt = 0;
    {
      std::lock_guard<std::mutex> lock(state_mutex_);
      last_error_.clear();
    }
    connected_.store(true);
    state_cv_.notify_all();
    CG_LOG_INFO("信令已连接: %s:%u", parsed_.host.c_str(), static_cast<unsigned>(parsed_.port));
    if (cb_.on_open) cb_.on_open();

    RecvLoop();

    const bool was_connected = connected_.exchange(false);
    const uintptr_t s = sock_.exchange(kInvalidSock);
    if (s != kInvalidSock) {
      shutdown(static_cast<SOCKET>(s), SD_BOTH);
      closesocket(static_cast<SOCKET>(s));
    }
    state_cv_.notify_all();

    if (!running_.load()) break;
    if (fatal_code_.load() != 0) {
      // 4001（同角色重复连接互踢）/ 4004（协议错误）：继续重连只会无限刷日志，交由上层退出。
      CG_LOG_ERROR("信令关闭码 %d 不可恢复，停止自动重连并退出", fatal_code_.load());
      if (cb_.on_closed) cb_.on_closed(last_error());
      break;
    }
    if (was_connected) {
      CG_LOG_WARN("信令连接断开：%s", last_error().c_str());
      if (cb_.on_closed) cb_.on_closed(last_error());
      // 断线后立刻重连一次，避免退避拖慢恢复
      attempt = 0;
    }
  }
  CG_LOG_INFO("信令线程退出");
}

bool WsClient::ConnectOnce(std::string* err) {
  EnsureWinsock();

  addrinfo hints;
  std::memset(&hints, 0, sizeof(hints));
  hints.ai_family = AF_INET;
  hints.ai_socktype = SOCK_STREAM;
  hints.ai_protocol = IPPROTO_TCP;

  char port[16];
  std::snprintf(port, sizeof(port), "%u", static_cast<unsigned>(parsed_.port));

  addrinfo* result = nullptr;
  const int rc = getaddrinfo(parsed_.host.c_str(), port, &hints, &result);
  if (rc != 0 || !result) {
    *err = "解析主机失败: " + parsed_.host + "（" + win::LastErrorString(static_cast<unsigned long>(rc)) + "）";
    return false;
  }

  SOCKET sock = INVALID_SOCKET;
  for (addrinfo* p = result; p != nullptr; p = p->ai_next) {
    sock = socket(p->ai_family, p->ai_socktype, p->ai_protocol);
    if (sock == INVALID_SOCKET) continue;

    u_long nonblock = 1;
    ioctlsocket(sock, FIONBIO, &nonblock);
    int connected = 0;
    if (connect(sock, p->ai_addr, static_cast<int>(p->ai_addrlen)) == 0) {
      connected = 1;
    } else if (WSAGetLastError() == WSAEWOULDBLOCK) {
      fd_set write_set;
      FD_ZERO(&write_set);
      FD_SET(sock, &write_set);
      timeval tv;
      tv.tv_sec = kConnectTimeoutMs / 1000;
      tv.tv_usec = (kConnectTimeoutMs % 1000) * 1000;
      const int sel = select(0, nullptr, &write_set, nullptr, &tv);
      if (sel > 0) {
        int so_error = 0;
        int so_len = sizeof(so_error);
        if (getsockopt(sock, SOL_SOCKET, SO_ERROR, reinterpret_cast<char*>(&so_error), &so_len) == 0 && so_error == 0) {
          connected = 1;
        }
      }
    }
    if (!connected) {
      closesocket(sock);
      sock = INVALID_SOCKET;
      continue;
    }

    nonblock = 0;
    ioctlsocket(sock, FIONBIO, &nonblock);
    BOOL nodelay = TRUE;
    setsockopt(sock, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&nodelay), sizeof(nodelay));
    DWORD recv_timeout = kRecvTimeoutMs;
    setsockopt(sock, SOL_SOCKET, SO_RCVTIMEO, reinterpret_cast<const char*>(&recv_timeout), sizeof(recv_timeout));
    DWORD send_timeout = kSendTimeoutMs;
    setsockopt(sock, SOL_SOCKET, SO_SNDTIMEO, reinterpret_cast<const char*>(&send_timeout), sizeof(send_timeout));
    break;
  }
  freeaddrinfo(result);

  if (sock == INVALID_SOCKET) {
    *err = "TCP 连接失败: " + parsed_.host + ":" + port;
    return false;
  }
  sock_.store(static_cast<uintptr_t>(sock));

  // 记录出口 IPv4：stream-info.host 用它告诉播放端 UDP 往哪里发（多网卡时比用信令地址猜更准）。
  {
    sockaddr_in local{};
    int local_len = sizeof(local);
    if (getsockname(sock, reinterpret_cast<sockaddr*>(&local), &local_len) == 0 && local.sin_family == AF_INET) {
      char ip[INET_ADDRSTRLEN] = {0};
      if (inet_ntop(AF_INET, &local.sin_addr, ip, sizeof(ip)) != nullptr) {
        std::lock_guard<std::mutex> lock(state_mutex_);
        local_ip_ = ip;
      }
    }
  }

  if (!Handshake(err)) {
    sock_.store(kInvalidSock);
    closesocket(sock);
    return false;
  }
  return true;
}

bool WsClient::Handshake(std::string* err) {
  uint8_t key_bytes[16];
  FillRandom(key_bytes, sizeof(key_bytes));
  const std::string key = Base64(key_bytes, sizeof(key_bytes));

  std::string request;
  request += "GET " + parsed_.path + " HTTP/1.1\r\n";
  request += "Host: " + parsed_.host + ":" + std::to_string(static_cast<unsigned>(parsed_.port)) + "\r\n";
  request += "Upgrade: websocket\r\n";
  request += "Connection: Upgrade\r\n";
  request += "Sec-WebSocket-Key: " + key + "\r\n";
  request += "Sec-WebSocket-Version: 13\r\n";
  request += "User-Agent: cg-agent\r\n";
  request += "\r\n";

  if (!SendAll(reinterpret_cast<const uint8_t*>(request.data()), request.size())) {
    *err = "发送握手请求失败: " + win::LastErrorString();
    return false;
  }

  const SOCKET sock = static_cast<SOCKET>(sock_.load());
  std::string response;
  char buf[1024];
  const int64_t deadline = win::NowMs() + 5000;
  while (response.find("\r\n\r\n") == std::string::npos) {
    if (!running_.load()) {
      *err = "握手期间被取消";
      return false;
    }
    if (win::NowMs() > deadline) {
      *err = "读取握手响应超时";
      return false;
    }
    const int n = recv(sock, buf, sizeof(buf), 0);
    if (n > 0) {
      response.append(buf, static_cast<size_t>(n));
      if (response.size() > 65536) {
        *err = "握手响应过大（超过 64KB）";
        return false;
      }
      continue;
    }
    if (n == 0) {
      *err = "对端关闭了握手连接";
      return false;
    }
    const int wsa = WSAGetLastError();
    if (wsa == WSAETIMEDOUT || wsa == WSAEWOULDBLOCK) continue;
    if (wsa == WSAEINTR) continue;
    *err = "读取握手响应失败: " + win::LastErrorString(static_cast<unsigned long>(wsa));
    return false;
  }

  const size_t head_end = response.find("\r\n\r\n");
  // 服务端可能在握手响应后立刻带数据，多余字节留给收帧循环
  pending_ = response.substr(head_end + 4);
  const std::string head = response.substr(0, head_end);
  if (head.compare(0, 5, "HTTP/") != 0) {
    *err = "非 HTTP 响应，请确认信令地址指向 /ws";
    return false;
  }
  const size_t status_pos = head.find(' ');
  if (status_pos == std::string::npos || head.size() < status_pos + 4) {
    *err = "握手响应状态行非法: " + head.substr(0, 120);
    return false;
  }
  const int status = std::atoi(head.substr(status_pos + 1, 3).c_str());
  if (status != 101) {
    *err = "信令拒绝 WebSocket 升级（HTTP " + std::to_string(status) + "）: " + head.substr(0, 300);
    if (status == 401 || status == 403) {
      // 令牌缺失/失效/角色不匹配：重连不会成功，按不可恢复处理。
      MarkFatal(status, *err);
    }
    return false;
  }

  const std::string expected_accept = Base64(Sha1(key + kAcceptGuid).data(), 20);

  bool accept_checked = false;
  size_t line_start = head.find("\r\n");
  while (line_start != std::string::npos) {
    const size_t next = head.find("\r\n", line_start + 2);
    const std::string line = head.substr(line_start + 2, next == std::string::npos ? std::string::npos : next - line_start - 2);
    const size_t colon = line.find(':');
    if (colon != std::string::npos) {
      const std::string name = ToLower(Trim(line.substr(0, colon)));
      if (name == "sec-websocket-accept") {
        const std::string value = Trim(line.substr(colon + 1));
        if (value != expected_accept) {
          *err = "Sec-WebSocket-Accept 校验失败，可能不是 WebSocket 服务端";
          return false;
        }
        accept_checked = true;
      }
    }
    if (next == std::string::npos) break;
    line_start = next;
  }
  if (!accept_checked) {
    CG_LOG_WARN("握手响应缺少 Sec-WebSocket-Accept，按兼容模式继续");
  }
  return true;
}

bool WsClient::SendAll(const uint8_t* data, size_t len) {
  const SOCKET sock = static_cast<SOCKET>(sock_.load());
  if (sock == INVALID_SOCKET) return false;
  size_t sent = 0;
  while (sent < len) {
    const int n = send(sock, reinterpret_cast<const char*>(data + sent), static_cast<int>(std::min<size_t>(len - sent, 1u << 20)), 0);
    if (n <= 0) {
      const int wsa = WSAGetLastError();
      if (wsa == WSAETIMEDOUT) return false;
      return false;
    }
    sent += static_cast<size_t>(n);
  }
  return true;
}

bool WsClient::SendFrame(uint8_t opcode, const uint8_t* data, size_t len) {
  const uintptr_t sock_value = sock_.load();
  if (sock_value == kInvalidSock) return false;

  std::lock_guard<std::mutex> lock(send_mutex_);
  if (sock_.load() != sock_value) return false;

  uint8_t header[14];
  size_t header_len = 0;
  header[0] = static_cast<uint8_t>(0x80 | (opcode & 0x0F));  // FIN=1
  if (len < 126) {
    header[1] = static_cast<uint8_t>(0x80 | len);  // 客户端必须掩码
    header_len = 2;
  } else if (len <= 0xFFFF) {
    header[1] = 0x80 | 126;
    header[2] = static_cast<uint8_t>((len >> 8) & 0xFF);
    header[3] = static_cast<uint8_t>(len & 0xFF);
    header_len = 4;
  } else {
    header[1] = 0x80 | 127;
    const uint64_t v = static_cast<uint64_t>(len);
    for (int i = 0; i < 8; ++i) {
      header[2 + static_cast<size_t>(i)] = static_cast<uint8_t>(v >> (56 - 8 * i));
    }
    header_len = 10;
  }

  uint8_t mask[4];
  FillRandom(mask, sizeof(mask));
  std::memcpy(header + header_len, mask, sizeof(mask));
  header_len += sizeof(mask);

  if (!SendAll(header, header_len)) return false;
  if (len > 0) {
    std::vector<uint8_t> masked(len);
    for (size_t i = 0; i < len; ++i) masked[i] = static_cast<uint8_t>(data[i] ^ mask[i & 3]);
    if (!SendAll(masked.data(), masked.size())) return false;
  }
  return true;
}

bool WsClient::SendText(const std::string& text) {
  if (!connected_.load()) return false;
  return SendFrame(0x1, reinterpret_cast<const uint8_t*>(text.data()), text.size());
}

bool WsClient::SendBinary(const uint8_t* data, size_t len) {
  if (!connected_.load()) return false;
  return SendFrame(0x2, data, len);
}

bool WsClient::RecvExact(uint8_t* buffer, size_t len, int64_t* last_recv_ms) {
  const SOCKET sock = static_cast<SOCKET>(sock_.load());
  if (sock == INVALID_SOCKET) return false;
  size_t read = 0;
  if (!pending_.empty()) {
    const size_t n = std::min(len, pending_.size());
    std::memcpy(buffer, pending_.data(), n);
    pending_.erase(0, n);
    read += n;
    if (last_recv_ms) *last_recv_ms = win::NowMs();
  }
  while (read < len) {
    if (!running_.load()) return false;
    const int n = recv(sock, reinterpret_cast<char*>(buffer + read), static_cast<int>(len - read), 0);
    if (n > 0) {
      read += static_cast<size_t>(n);
      if (last_recv_ms) *last_recv_ms = win::NowMs();
      continue;
    }
    if (n == 0) {
      SetLastError("对端关闭连接");
      return false;
    }
    const int wsa = WSAGetLastError();
    if (wsa == WSAETIMEDOUT || wsa == WSAEWOULDBLOCK || wsa == WSAEINTR) continue;
    SetLastError("接收失败: " + win::LastErrorString(static_cast<unsigned long>(wsa)));
    return false;
  }
  return true;
}

bool WsClient::RecvLoop() {
  int64_t last_recv = win::NowMs();
  int64_t last_ping = win::NowMs();
  std::string fragment;
  uint8_t fragment_opcode = 0;

  for (;;) {
    if (!running_.load()) return false;

    const int64_t now = win::NowMs();
    if (now - last_ping >= kPingIntervalMs) {
      if (!SendFrame(0x9, nullptr, 0)) {
        SetLastError("发送 WebSocket 心跳失败");
        return false;
      }
      last_ping = now;
    }
    if (now - last_recv > kDeadTimeoutMs) {
      SetLastError("超过 30 秒未收到信令数据，判定链路失效");
      return false;
    }

    uint8_t header[2];
    if (!RecvExact(header, sizeof(header), &last_recv)) return false;
    const bool fin = (header[0] & 0x80) != 0;
    const uint8_t opcode = static_cast<uint8_t>(header[0] & 0x0F);
    const bool masked = (header[1] & 0x80) != 0;
    uint64_t payload_len = static_cast<uint64_t>(header[1] & 0x7F);

    if (payload_len == 126) {
      uint8_t ext[2];
      if (!RecvExact(ext, sizeof(ext), &last_recv)) return false;
      payload_len = (static_cast<uint64_t>(ext[0]) << 8) | static_cast<uint64_t>(ext[1]);
    } else if (payload_len == 127) {
      uint8_t ext[8];
      if (!RecvExact(ext, sizeof(ext), &last_recv)) return false;
      payload_len = 0;
      for (size_t i = 0; i < 8; ++i) payload_len = (payload_len << 8) | static_cast<uint64_t>(ext[i]);
    }
    if (payload_len > kMaxFramePayload) {
      SetLastError("收到超大 WebSocket 帧，主动断开");
      return false;
    }

    uint8_t mask[4] = {0, 0, 0, 0};
    if (masked && !RecvExact(mask, sizeof(mask), &last_recv)) return false;

    std::vector<uint8_t> payload(static_cast<size_t>(payload_len));
    if (payload_len > 0 && !RecvExact(payload.data(), payload.size(), &last_recv)) return false;
    if (masked) {
      for (size_t i = 0; i < payload.size(); ++i) payload[i] = static_cast<uint8_t>(payload[i] ^ mask[i & 3]);
    }

    switch (opcode) {
      case 0x0: {  // 续帧
        if (fragment_opcode == 0) {
          SetLastError("收到无起始帧的续帧");
          return false;
        }
        fragment.append(reinterpret_cast<const char*>(payload.data()), payload.size());
        if (fragment.size() > kMaxFramePayload) {
          SetLastError("分片消息过大，主动断开");
          return false;
        }
        if (fin) {
          if (fragment_opcode == 0x1 && cb_.on_text) {
            cb_.on_text(fragment);
          } else if (fragment_opcode == 0x2 && cb_.on_binary) {
            cb_.on_binary(reinterpret_cast<const uint8_t*>(fragment.data()), fragment.size());
          }
          fragment.clear();
          fragment_opcode = 0;
        }
        break;
      }
      case 0x1:
      case 0x2: {
        if (!fin) {
          fragment_opcode = opcode;
          fragment.assign(reinterpret_cast<const char*>(payload.data()), payload.size());
          break;
        }
        if (opcode == 0x1) {
          if (cb_.on_text) cb_.on_text(std::string(reinterpret_cast<const char*>(payload.data()), payload.size()));
        } else if (opcode == 0x2) {
          if (cb_.on_binary) cb_.on_binary(payload.data(), payload.size());
        }
        break;
      }
      case 0x8: {  // close
        SendFrame(0x8, payload.data(), payload.size());
        std::string reason = "服务端关闭连接";
        int code = 0;
        if (payload.size() >= 2) {
          code = (payload[0] << 8) | payload[1];
          reason += "（code=" + std::to_string(code) + "）";
        }
        SetLastError(reason);
        if (code == 4001 || code == 4004) {
          // 与 player 的 StopReconnecting 语义对齐：4001 同会话重复登录、4004 协议错误都不可恢复。
          MarkFatal(code, reason);
        }
        return false;
      }
      case 0x9: {  // ping -> pong
        SendFrame(0xA, payload.data(), payload.size());
        break;
      }
      case 0xA:  // pong
        break;
      default:
        CG_LOG_WARN("收到未知 WebSocket 操作码 0x%02X，忽略", static_cast<unsigned>(opcode));
        break;
    }
  }
}

void WsClient::SetLastError(const std::string& error) {
  std::lock_guard<std::mutex> lock(state_mutex_);
  last_error_ = error;
}

void WsClient::MarkFatal(int code, const std::string& reason) {
  fatal_code_.store(code);
  CG_LOG_ERROR("信令不可恢复（%d）：%s；停止自动重连", code, reason.c_str());
}

std::string WsClient::last_error() const {
  std::lock_guard<std::mutex> lock(state_mutex_);
  return last_error_;
}

std::string WsClient::local_ip() const {
  std::lock_guard<std::mutex> lock(state_mutex_);
  return local_ip_;
}

void WsClient::MarkClosed() {
  connected_.store(false);
  sock_.store(kInvalidSock);
}

bool WsClient::WaitConnected(int timeout_ms) {
  std::unique_lock<std::mutex> lock(state_mutex_);
  return state_cv_.wait_for(lock, std::chrono::milliseconds(timeout_ms), [this]() { return connected_.load(); });
}

}  // namespace net
}  // namespace cg
