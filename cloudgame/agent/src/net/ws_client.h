// RFC6455 WebSocket 客户端（仅 ws://，本阶段信令走局域网明文）。
// 特点：后台线程连接 + 读帧、指数退避重连、发送加锁、支持文本/二进制/ping/pong/close。
// 回调都在网络线程上执行；不要在回调里调用 Stop()（会等待自身线程退出）。
#pragma once

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>

namespace cg {
namespace net {

struct WsCallbacks {
  std::function<void()> on_open;                          // 握手成功（含重连后再次成功）
  std::function<void(const std::string&)> on_text;        // 文本帧（信令 JSON）
  std::function<void(const uint8_t*, size_t)> on_binary;  // 二进制帧（输入事件）
  std::function<void(const std::string&)> on_closed;      // 连接断开（参数为原因）
};

class WsClient {
 public:
  WsClient(std::string url, WsCallbacks callbacks);
  ~WsClient();

  WsClient(const WsClient&) = delete;
  WsClient& operator=(const WsClient&) = delete;

  void Start();
  void Stop();

  bool SendText(const std::string& text);
  bool SendBinary(const uint8_t* data, size_t len);
  bool connected() const { return connected_.load(); }
  bool WaitConnected(int timeout_ms);
  std::string last_error() const;
  // 本端到信令服务器的出口 IPv4（连接成功后由 getsockname 得到）；未连接时为空串。
  // agent 用它在 stream-info.host 里告诉播放端往哪个地址发 UDP（UDP 回退模式）。
  std::string local_ip() const;
  const std::string& url() const { return url_; }

 private:
  struct Url {
    std::string host;
    uint16_t port = 0;
    std::string path;  // 含查询串，例如 /ws?token=xxx
  };

  static constexpr uintptr_t kInvalidSock = static_cast<uintptr_t>(~0ull);

  static bool ParseUrl(const std::string& url, Url* out, std::string* err);
  static void EnsureWinsock();

  void ThreadMain();
  bool ConnectOnce(std::string* err);
  bool Handshake(std::string* err);
  bool RecvLoop();
  bool RecvExact(uint8_t* buffer, size_t len, int64_t* last_recv_ms);
  bool SendAll(const uint8_t* data, size_t len);
  bool SendFrame(uint8_t opcode, const uint8_t* data, size_t len);
  void SetLastError(const std::string& error);
  // 记录不可恢复的关闭原因（信令关闭码 4001/4004 或握手 HTTP 401/403），命中后停止自动重连。
  void MarkFatal(int code, const std::string& reason);
  void MarkClosed();

  std::string url_;
  Url parsed_;
  WsCallbacks cb_;
  std::thread thread_;
  std::atomic<bool> running_{false};
  std::atomic<bool> connected_{false};
  std::atomic<uintptr_t> sock_{kInvalidSock};
  std::atomic<int> fatal_code_{0};  // 非 0 表示不可恢复，网络线程据此停止重连
  std::string pending_;  // 握手响应里多读到的字节，交给收帧循环消费（仅网络线程访问）
  std::mutex send_mutex_;
  mutable std::mutex state_mutex_;
  std::condition_variable state_cv_;
  std::string last_error_;
  std::string local_ip_;  // 受 state_mutex_ 保护
};

}  // namespace net
}  // namespace cg
