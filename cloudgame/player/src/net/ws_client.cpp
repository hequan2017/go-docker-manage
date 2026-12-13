#include "net/ws_client.h"

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <algorithm>
#include <chrono>
#include <cstddef>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <random>
#include <string>
#include <vector>

#include "util/log.h"

namespace cg {
namespace {

// 单条消息上限 1 MiB：与 signaling（handler/ws.go 的 1 << 20）保持一致。
// agent 侧也应统一到 1 MiB，避免一端接受、另一端拒绝的契约漂移。
constexpr uint64_t kMaxMessageSize = 1ull << 20;
constexpr size_t kReadChunkSize = 8192;     // 单次 recv 的读取块
constexpr size_t kMaxFrameHeaderSize = 14;  // WS 帧头上限：2 字节 + 8 字节长度 + 4 字节 mask
constexpr size_t kMaxHandshakeResponse = 16 * 1024;
constexpr const char* kWebSocketGuid = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11";

inline uint32_t RotateLeft(uint32_t value, int bits) {
  return (value << bits) | (value >> (32 - bits));
}

void Sha1Transform(uint32_t state[5], const uint8_t block[64]) {
  uint32_t words[80] = {};
  for (int i = 0; i < 16; ++i) {
    words[i] = (static_cast<uint32_t>(block[i * 4]) << 24) |
               (static_cast<uint32_t>(block[i * 4 + 1]) << 16) |
               (static_cast<uint32_t>(block[i * 4 + 2]) << 8) |
               static_cast<uint32_t>(block[i * 4 + 3]);
  }
  for (int i = 16; i < 80; ++i) {
    words[i] = RotateLeft(words[i - 3] ^ words[i - 8] ^ words[i - 14] ^ words[i - 16], 1);
  }

  uint32_t a = state[0];
  uint32_t b = state[1];
  uint32_t c = state[2];
  uint32_t d = state[3];
  uint32_t e = state[4];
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
    const uint32_t temp = RotateLeft(a, 5) + f + e + k + words[i];
    e = d;
    d = c;
    c = RotateLeft(b, 30);
    b = a;
    a = temp;
  }
  state[0] += a;
  state[1] += b;
  state[2] += c;
  state[3] += d;
  state[4] += e;
}

class Sha1 {
 public:
  void Update(const uint8_t* data, size_t size) {
    total_bytes_ += size;
    size_t offset = 0;
    while (offset < size) {
      const size_t space = 64 - buffer_size_;
      const size_t take = std::min(space, size - offset);
      memcpy(buffer_ + buffer_size_, data + offset, take);
      buffer_size_ += take;
      offset += take;
      if (buffer_size_ == 64) {
        Sha1Transform(state_, buffer_);
        buffer_size_ = 0;
      }
    }
  }

  void Final(uint8_t digest[20]) {
    const uint64_t bit_length = total_bytes_ * 8;
    const uint8_t pad = 0x80;
    Update(&pad, 1);
    const uint8_t zero = 0;
    while (buffer_size_ != 56) Update(&zero, 1);
    for (int i = 0; i < 8; ++i) {
      buffer_[56 + i] = static_cast<uint8_t>((bit_length >> (56 - i * 8)) & 0xFF);
    }
    Sha1Transform(state_, buffer_);
    buffer_size_ = 0;
    for (int i = 0; i < 5; ++i) {
      digest[i * 4] = static_cast<uint8_t>((state_[i] >> 24) & 0xFF);
      digest[i * 4 + 1] = static_cast<uint8_t>((state_[i] >> 16) & 0xFF);
      digest[i * 4 + 2] = static_cast<uint8_t>((state_[i] >> 8) & 0xFF);
      digest[i * 4 + 3] = static_cast<uint8_t>(state_[i] & 0xFF);
    }
  }

 private:
  uint32_t state_[5] = {0x67452301u, 0xEFCDAB89u, 0x98BADCFEu, 0x10325476u, 0xC3D2E1F0u};
  uint64_t total_bytes_ = 0;
  uint8_t buffer_[64] = {};
  size_t buffer_size_ = 0;
};

std::string Base64Encode(const uint8_t* data, size_t size) {
  static const char kTable[] = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  std::string out;
  out.reserve(((size + 2) / 3) * 4);
  size_t i = 0;
  while (i + 2 < size) {
    const uint32_t value = (static_cast<uint32_t>(data[i]) << 16) |
                           (static_cast<uint32_t>(data[i + 1]) << 8) |
                           static_cast<uint32_t>(data[i + 2]);
    out.push_back(kTable[(value >> 18) & 0x3F]);
    out.push_back(kTable[(value >> 12) & 0x3F]);
    out.push_back(kTable[(value >> 6) & 0x3F]);
    out.push_back(kTable[value & 0x3F]);
    i += 3;
  }
  if (i + 1 == size) {
    const uint32_t value = static_cast<uint32_t>(data[i]) << 16;
    out.push_back(kTable[(value >> 18) & 0x3F]);
    out.push_back(kTable[(value >> 12) & 0x3F]);
    out += "==";
  } else if (i + 2 == size) {
    const uint32_t value = (static_cast<uint32_t>(data[i]) << 16) |
                           (static_cast<uint32_t>(data[i + 1]) << 8);
    out.push_back(kTable[(value >> 18) & 0x3F]);
    out.push_back(kTable[(value >> 12) & 0x3F]);
    out.push_back(kTable[(value >> 6) & 0x3F]);
    out.push_back('=');
  }
  return out;
}

std::string Sha1Base64(const std::string& text) {
  Sha1 sha1;
  sha1.Update(reinterpret_cast<const uint8_t*>(text.data()), text.size());
  uint8_t digest[20] = {};
  sha1.Final(digest);
  return Base64Encode(digest, sizeof(digest));
}

void FillRandom(uint8_t* data, size_t size) {
  static thread_local std::mt19937 generator(std::random_device{}());
  std::uniform_int_distribution<int> distribution(0, 255);
  for (size_t i = 0; i < size; ++i) {
    data[i] = static_cast<uint8_t>(distribution(generator));
  }
}

std::string ToLowerAscii(const std::string& text) {
  std::string out = text;
  for (char& c : out) {
    if (c >= 'A' && c <= 'Z') c = static_cast<char>(c - 'A' + 'a');
  }
  return out;
}

std::string TrimAscii(const std::string& text) {
  size_t begin = 0;
  size_t end = text.size();
  while (begin < end && (text[begin] == ' ' || text[begin] == '\t')) ++begin;
  while (end > begin && (text[end - 1] == ' ' || text[end - 1] == '\t' || text[end - 1] == '\r')) --end;
  return text.substr(begin, end - begin);
}

}  // namespace

WsClient::WsClient() = default;

WsClient::~WsClient() { Stop(); }

bool WsClient::Start(const std::string& url, Callbacks callbacks, std::string* error) {
  if (thread_.joinable()) {
    if (error) *error = "WS 客户端已经启动";
    return false;
  }
  WsEndpoint endpoint;
  if (!ParseWsUrl(url, &endpoint, error)) return false;

  url_ = url;
  endpoint_ = endpoint;
  callbacks_ = std::move(callbacks);
  stop_.store(false);
  reconnect_allowed_.store(true);
  connected_.store(false);
  thread_ = std::thread(&WsClient::ThreadMain, this);
  return true;
}

void WsClient::Stop() {
  stop_.store(true);
  wait_cv_.notify_all();
  const uintptr_t handle = socket_.load();
  if (handle != kInvalidSocket) {
    // shutdown 让阻塞的 recv/select 尽快返回；真正的 closesocket 在网络线程做，避免并发关闭。
    shutdown(static_cast<SOCKET>(handle), SD_BOTH);
  }
  if (thread_.joinable()) thread_.join();
  connected_.store(false);
  CloseSocketInternal();
}

void WsClient::ThreadMain() {
  int backoff_ms = 500;
  while (!stop_.load()) {
    std::string error;
    if (!ConnectSocket(&error)) {
      if (stop_.load()) break;
      CG_LOG_WARN("WS 连接失败：%s，%d ms 后重试", error.c_str(), backoff_ms);
      WaitBackoff(backoff_ms);
      backoff_ms = std::min(backoff_ms * 2, 5000);
      continue;
    }
    int handshake_status = 0;
    if (!Handshake(&error, &handshake_status)) {
      if (stop_.load()) break;
      if (handshake_status == 401 || handshake_status == 403) {
        // 令牌缺失/失效或权限不足：重连不会恢复，停止自动重连并走 4004 同一条“不可恢复”路径，
        // 由上层提示重新获取令牌（否则运维看到的是“一直在重连”）。
        CG_LOG_ERROR("WS 鉴权失败（HTTP %d）：%s", handshake_status, error.c_str());
        CloseSocketInternal();
        connected_.store(false);
        reconnect_allowed_.store(false);
        if (callbacks_.on_disconnected) {
          callbacks_.on_disconnected(handshake_status, "鉴权失败（令牌缺失或已失效）");
        }
        break;
      }
      CG_LOG_WARN("WS 握手失败：%s，%d ms 后重试", error.c_str(), backoff_ms);
      CloseSocketInternal();
      WaitBackoff(backoff_ms);
      backoff_ms = std::min(backoff_ms * 2, 5000);
      continue;
    }

    connected_.store(true);
    // 新连接建立后清掉上一次遗留的“本地请求重连”标记，避免刚连上就立刻又被断开。
    force_reconnect_.store(false);
    connect_count_.fetch_add(1);
    CG_LOG_INFO("WS 已连接：%s", url_.c_str());
    if (callbacks_.on_connected) callbacks_.on_connected();

    int code = 1006;
    std::string reason = "连接中断";
    ReadLoop(&code, &reason);

    const bool was_connected = connected_.exchange(false);
    CloseSocketInternal();
    if (stop_.load()) break;

    if (was_connected) {
      CG_LOG_WARN("WS 断开：code=%d，原因=%s，准备重连", code, reason.c_str());
      if (callbacks_.on_disconnected) callbacks_.on_disconnected(code, reason);
      if (!reconnect_allowed_.load()) {
        CG_LOG_INFO("按关闭码 %d 停止自动重连", code);
        break;
      }
    }
    backoff_ms = 500;
    WaitBackoff(500);
  }
  connected_.store(false);
}

bool WsClient::ConnectSocket(std::string* error) {
  addrinfo hints{};
  hints.ai_family = AF_UNSPEC;
  hints.ai_socktype = SOCK_STREAM;
  hints.ai_protocol = IPPROTO_TCP;

  addrinfo* result = nullptr;
  const std::string port_text = std::to_string(endpoint_.port);
  const int lookup = getaddrinfo(endpoint_.host.c_str(), port_text.c_str(), &hints, &result);
  if (lookup != 0) {
    if (error) *error = "getaddrinfo 失败：" + std::string(gai_strerrorA(lookup));
    return false;
  }

  SOCKET connected_socket = INVALID_SOCKET;
  for (addrinfo* item = result; item != nullptr; item = item->ai_next) {
    SOCKET candidate = socket(item->ai_family, item->ai_socktype, item->ai_protocol);
    if (candidate == INVALID_SOCKET) continue;

    u_long non_blocking = 1;
    ioctlsocket(candidate, FIONBIO, &non_blocking);

    bool ok = connect(candidate, item->ai_addr, static_cast<int>(item->ai_addrlen)) == 0;
    if (!ok && WSAGetLastError() == WSAEWOULDBLOCK) {
      fd_set writable;
      fd_set errors;
      FD_ZERO(&writable);
      FD_ZERO(&errors);
      FD_SET(candidate, &writable);
      FD_SET(candidate, &errors);
      timeval timeout{5, 0};
      const int selected = select(0, nullptr, &writable, &errors, &timeout);
      if (selected > 0 && FD_ISSET(candidate, &writable)) {
        int socket_error = 0;
        int option_size = sizeof(socket_error);
        getsockopt(candidate, SOL_SOCKET, SO_ERROR, reinterpret_cast<char*>(&socket_error), &option_size);
        ok = socket_error == 0;
      }
    }

    if (ok) {
      non_blocking = 0;
      ioctlsocket(candidate, FIONBIO, &non_blocking);
      BOOL no_delay = TRUE;
      setsockopt(candidate, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&no_delay), sizeof(no_delay));
      connected_socket = candidate;
      break;
    }
    closesocket(candidate);
  }
  freeaddrinfo(result);

  if (connected_socket == INVALID_SOCKET) {
    if (error) *error = "TCP 连接失败：" + endpoint_.host + ":" + port_text;
    return false;
  }
  socket_.store(static_cast<uintptr_t>(connected_socket));
  return true;
}

bool WsClient::Handshake(std::string* error, int* http_status) {
  const SOCKET handle = static_cast<SOCKET>(socket_.load());
  if (handle == INVALID_SOCKET) {
    if (error) *error = "socket 未连接";
    return false;
  }
  if (http_status != nullptr) *http_status = 0;

  uint8_t key_bytes[16] = {};
  FillRandom(key_bytes, sizeof(key_bytes));
  const std::string key = Base64Encode(key_bytes, sizeof(key_bytes));
  const std::string expected_accept = Sha1Base64(key + kWebSocketGuid);

  std::string request;
  request.reserve(256);
  request += "GET " + endpoint_.path + " HTTP/1.1\r\n";
  request += "Host: " + endpoint_.host;
  if (endpoint_.port != 80) request += ":" + std::to_string(endpoint_.port);
  request += "\r\n";
  request += "Upgrade: websocket\r\n";
  request += "Connection: Upgrade\r\n";
  request += "Sec-WebSocket-Key: " + key + "\r\n";
  request += "Sec-WebSocket-Version: 13\r\n";
  request += "User-Agent: cg-player/1.0\r\n";
  request += "\r\n";

  if (!SendAll(reinterpret_cast<const uint8_t*>(request.data()), request.size())) {
    if (error) *error = "发送握手请求失败：" + std::to_string(WSAGetLastError());
    return false;
  }

  std::string response;
  size_t header_end = std::string::npos;
  while (header_end == std::string::npos) {
    char buffer[1024] = {};
    const int received = recv(handle, buffer, static_cast<int>(sizeof(buffer)), 0);
    if (received <= 0) {
      if (error) *error = "读取握手响应失败（连接被关闭）";
      return false;
    }
    response.append(buffer, static_cast<size_t>(received));
    header_end = response.find("\r\n\r\n");
    if (response.size() > kMaxHandshakeResponse) {
      if (error) *error = "握手响应过大";
      return false;
    }
  }

  const std::string status_line = response.substr(0, response.find("\r\n"));
  // 解析 HTTP 状态码（"HTTP/1.1 401 Unauthorized"）：401/403 由上层按不可恢复处理。
  int status_code = 0;
  const size_t status_space = status_line.find(' ');
  if (status_space != std::string::npos) {
    status_code = std::atoi(status_line.c_str() + status_space + 1);
  }
  if (http_status != nullptr) *http_status = status_code;
  if (status_code != 101) {
    if (error) *error = "握手被拒绝：" + status_line;
    return false;
  }

  const std::string lower = ToLowerAscii(response.substr(0, header_end));
  const size_t accept_position = lower.find("sec-websocket-accept:");
  if (accept_position == std::string::npos) {
    if (error) *error = "握手响应缺少 Sec-WebSocket-Accept";
    return false;
  }
  const size_t value_begin = accept_position + std::strlen("sec-websocket-accept:");
  const size_t value_end = response.find("\r\n", value_begin);
  const std::string accept = TrimAscii(response.substr(value_begin, value_end - value_begin));
  if (accept != expected_accept) {
    if (error) *error = "Sec-WebSocket-Accept 校验失败";
    return false;
  }

  // 握手响应后面可能紧跟服务器推送的帧（例如 ready），留在读缓冲里。
  read_buffer_.assign(response.begin() + static_cast<std::ptrdiff_t>(header_end + 4), response.end());
  return true;
}

void WsClient::ReadLoop(int* code, std::string* reason) {
  *code = 1006;
  *reason = "连接中断";

  const SOCKET handle = static_cast<SOCKET>(socket_.load());
  if (handle == INVALID_SOCKET) return;

  std::vector<uint8_t> chunk(kReadChunkSize);
  std::vector<uint8_t> message;
  uint8_t message_opcode = 0;

  while (!stop_.load()) {
    if (force_reconnect_.exchange(false)) {
      // 上层要求主动重连：返回一个可恢复的关闭码，ThreadMain 会走正常的退避重连流程。
      *code = 1000;
      *reason = "本地请求重连";
      return;
    }
    fd_set readable;
    FD_ZERO(&readable);
    FD_SET(handle, &readable);
    timeval timeout{0, 200 * 1000};
    const int selected = select(0, &readable, nullptr, nullptr, &timeout);
    if (selected == SOCKET_ERROR) {
      *code = 1006;
      *reason = "select 失败：" + std::to_string(WSAGetLastError());
      return;
    }
    if (selected == 0) continue;

    const int received = recv(handle, reinterpret_cast<char*>(chunk.data()),
                              static_cast<int>(chunk.size()), 0);
    if (received == 0) {
      *code = 1006;
      *reason = "对端关闭 TCP 连接";
      return;
    }
    if (received == SOCKET_ERROR) {
      const int error = WSAGetLastError();
      if (error == WSAEWOULDBLOCK) continue;
      *code = 1006;
      *reason = "recv 失败：" + std::to_string(error);
      return;
    }

    read_buffer_.insert(read_buffer_.end(), chunk.begin(), chunk.begin() + received);
    // 缓冲上限 = 一条未完成的 1 MiB 消息（含 ≤14 字节帧头）+ 本次 recv 的块；
    // 不能用 1 MiB + 64 判定，否则恰好 1 MiB 的合法消息会因帧头/后续块被误判超限。
    if (read_buffer_.size() > kMaxMessageSize + kMaxFrameHeaderSize + kReadChunkSize) {
      *code = 1009;
      *reason = "读缓冲超过上限";
      return;
    }
    if (!ProcessFrames(&message, &message_opcode, code, reason)) return;
  }

  *code = 1000;
  *reason = "本地主动关闭";
}

bool WsClient::ProcessFrames(std::vector<uint8_t>* message, uint8_t* message_opcode, int* code,
                             std::string* reason) {
  while (true) {
    if (read_buffer_.size() < 2) return true;

    const uint8_t first = read_buffer_[0];
    const uint8_t second = read_buffer_[1];
    const bool fin = (first & 0x80) != 0;
    const uint8_t opcode = first & 0x0F;
    const bool masked = (second & 0x80) != 0;
    uint64_t length = second & 0x7F;
    size_t offset = 2;

    if (length == 126) {
      if (read_buffer_.size() < 4) return true;
      length = (static_cast<uint64_t>(read_buffer_[2]) << 8) | read_buffer_[3];
      offset = 4;
    } else if (length == 127) {
      if (read_buffer_.size() < 10) return true;
      length = 0;
      for (int i = 0; i < 8; ++i) length = (length << 8) | read_buffer_[2 + i];
      offset = 10;
    }

    uint8_t mask[4] = {0, 0, 0, 0};
    if (masked) {
      if (read_buffer_.size() < offset + 4) return true;
      memcpy(mask, read_buffer_.data() + offset, 4);
      offset += 4;
    }

    if (length > kMaxMessageSize) {
      *code = 1009;
      *reason = "单条消息超过 1 MiB";
      SendCloseFrame(1009, "message too big");
      return false;
    }
    if (read_buffer_.size() < offset + length) return true;

    const uint8_t* payload = read_buffer_.data() + offset;
    const size_t consumed = offset + static_cast<size_t>(length);

    if (opcode >= 0x8) {
      if (!fin || length > 125) {
        *code = 1002;
        *reason = "非法控制帧";
        return false;
      }
      uint8_t control[125] = {};
      for (size_t i = 0; i < length; ++i) {
        control[i] = static_cast<uint8_t>(payload[i] ^ (masked ? mask[i % 4] : 0));
      }
      if (opcode == 0x9) {
        SendFrame(0xA, control, static_cast<size_t>(length));  // ping -> pong
      } else if (opcode == 0xA) {
        // 传输层 pong：应用层 RTT 用 JSON ping/pong 单独测量，这里忽略。
      } else if (opcode == 0x8) {
        *code = length >= 2 ? static_cast<int>((control[0] << 8) | control[1]) : 1005;
        *reason = "对端发送 close 帧";
        SendCloseFrame(static_cast<uint16_t>(*code), "");
        read_buffer_.erase(read_buffer_.begin(), read_buffer_.begin() + static_cast<std::ptrdiff_t>(consumed));
        return false;
      } else {
        *code = 1002;
        *reason = "未知控制帧";
        return false;
      }
      read_buffer_.erase(read_buffer_.begin(), read_buffer_.begin() + static_cast<std::ptrdiff_t>(consumed));
      continue;
    }

    if (opcode == 0x0) {
      if (*message_opcode == 0) {
        *code = 1002;
        *reason = "收到没有起始帧的续帧";
        return false;
      }
      AppendPayload(message, payload, static_cast<size_t>(length), mask, masked);
    } else if (opcode == 0x1 || opcode == 0x2) {
      if (*message_opcode != 0) {
        *code = 1002;
        *reason = "上一条消息未结束又收到新消息";
        return false;
      }
      *message_opcode = opcode;
      message->clear();
      AppendPayload(message, payload, static_cast<size_t>(length), mask, masked);
    } else {
      *code = 1002;
      *reason = "未知 opcode";
      return false;
    }

    if (message->size() > kMaxMessageSize) {
      *code = 1009;
      *reason = "单条消息超过 1 MiB";
      SendCloseFrame(1009, "message too big");
      return false;
    }

    read_buffer_.erase(read_buffer_.begin(), read_buffer_.begin() + static_cast<std::ptrdiff_t>(consumed));

    if (fin) {
      if (*message_opcode == 0x1) {
        if (callbacks_.on_text) callbacks_.on_text(std::string(message->begin(), message->end()));
      } else if (*message_opcode == 0x2) {
        if (callbacks_.on_binary) callbacks_.on_binary(message->data(), message->size());
      }
      message->clear();
      *message_opcode = 0;
    }
  }
}

void WsClient::AppendPayload(std::vector<uint8_t>* out, const uint8_t* payload, size_t length,
                             const uint8_t mask[4], bool masked) {
  const size_t begin = out->size();
  out->resize(begin + length);
  for (size_t i = 0; i < length; ++i) {
    (*out)[begin + i] = static_cast<uint8_t>(payload[i] ^ (masked ? mask[i % 4] : 0));
  }
}

bool WsClient::SendText(const std::string& text) {
  return SendFrame(0x1, text.data(), text.size());
}

bool WsClient::SendBinary(const void* data, size_t len) {
  if (data == nullptr || len == 0) return false;
  return SendFrame(0x2, data, len);
}

bool WsClient::SendFrame(uint8_t opcode, const void* payload, size_t len) {
  std::lock_guard<std::mutex> lock(send_mutex_);
  if (!connected_.load()) return false;
  if (opcode >= 0x8 && len > 125) return false;

  std::vector<uint8_t> frame;
  frame.reserve(len + 14);
  frame.push_back(static_cast<uint8_t>(0x80 | opcode));

  uint8_t mask[4] = {};
  FillRandom(mask, sizeof(mask));
  if (len < 126) {
    frame.push_back(static_cast<uint8_t>(0x80 | len));
  } else if (len <= 0xFFFF) {
    frame.push_back(0x80 | 126);
    frame.push_back(static_cast<uint8_t>((len >> 8) & 0xFF));
    frame.push_back(static_cast<uint8_t>(len & 0xFF));
  } else {
    frame.push_back(0x80 | 127);
    for (int i = 7; i >= 0; --i) {
      frame.push_back(static_cast<uint8_t>((static_cast<uint64_t>(len) >> (i * 8)) & 0xFF));
    }
  }
  frame.insert(frame.end(), mask, mask + 4);

  const uint8_t* source = static_cast<const uint8_t*>(payload);
  for (size_t i = 0; i < len; ++i) {
    frame.push_back(static_cast<uint8_t>(source[i] ^ mask[i % 4]));
  }
  return SendAll(frame.data(), frame.size());
}

bool WsClient::SendCloseFrame(uint16_t code, const std::string& reason) {
  // RFC6455 7.4.1：1005/1006/1015 是“只能本地使用、禁止出现在线上”的保留码。
  // 对端发来这些码（例如没有状态码的 close 帧被记为 1005）时，回帧必须换成 1000，
  // 否则对端会按协议错误（1002）断开，重连日志里会多出一次无意义的“非法关闭码”。
  if (code == 1005 || code == 1006 || code == 1015) code = 1000;
  uint8_t payload[125] = {};
  size_t length = 0;
  if (code != 0) {
    payload[0] = static_cast<uint8_t>((code >> 8) & 0xFF);
    payload[1] = static_cast<uint8_t>(code & 0xFF);
    length = 2;
    const size_t copy = std::min(reason.size(), sizeof(payload) - length);
    memcpy(payload + length, reason.data(), copy);
    length += copy;
  }
  return SendFrame(0x8, payload, length);
}

bool WsClient::SendAll(const uint8_t* data, size_t len) {
  const SOCKET handle = static_cast<SOCKET>(socket_.load());
  if (handle == INVALID_SOCKET) return false;
  size_t sent = 0;
  while (sent < len) {
    const int result = send(handle, reinterpret_cast<const char*>(data + sent),
                            static_cast<int>(len - sent), 0);
    if (result == SOCKET_ERROR) {
      const int error = WSAGetLastError();
      if (error == WSAEWOULDBLOCK) {
        fd_set writable;
        FD_ZERO(&writable);
        FD_SET(handle, &writable);
        timeval timeout{1, 0};
        select(0, nullptr, &writable, nullptr, &timeout);
        continue;
      }
      return false;
    }
    sent += static_cast<size_t>(result);
  }
  return true;
}

void WsClient::CloseSocketInternal() {
  const uintptr_t handle = socket_.exchange(kInvalidSocket);
  if (handle != kInvalidSocket) {
    closesocket(static_cast<SOCKET>(handle));
  }
}

void WsClient::WaitBackoff(int milliseconds) {
  std::unique_lock<std::mutex> lock(wait_mutex_);
  wait_cv_.wait_for(lock, std::chrono::milliseconds(milliseconds), [this] { return stop_.load(); });
}

}  // namespace cg
