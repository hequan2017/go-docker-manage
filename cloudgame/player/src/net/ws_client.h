// RFC6455 WebSocket 客户端（ws://，无 TLS）。
//
// 设计：
//   - 独立网络线程负责建连、握手、收帧、控制帧应答、断线重连；
//   - 回调都在网络线程触发，上层需要自行保证共享状态的线程安全；
//   - SendText / SendBinary 可从任意线程调用（内部有发送锁）；
//   - 文本帧用于信令 JSON（hello/offer/answer/ice/stats/ping），
//     二进制帧用于 UDP 回退模式下的输入事件（WebRTC 模式输入走 DataChannel）。
#pragma once

#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "net/net_init.h"  // kInvalidSocket
#include "net/net_util.h"

namespace cg {

class WsClient {
 public:
  struct Callbacks {
    std::function<void()> on_connected;                              // 握手成功（每次重连都会再次触发）
    std::function<void(int code, const std::string& reason)> on_disconnected;  // 非主动断开
    std::function<void(const std::string& text)> on_text;            // 完整文本消息
    std::function<void(const uint8_t* data, size_t len)> on_binary;  // 完整二进制消息
  };

  WsClient();
  ~WsClient();

  WsClient(const WsClient&) = delete;
  WsClient& operator=(const WsClient&) = delete;

  // 解析 URL 并启动网络线程（立即返回，连接结果通过回调通知）。
  bool Start(const std::string& url, Callbacks callbacks, std::string* error);

  // 停止网络线程并关闭连接；可重复调用。
  void Stop();

  bool SendText(const std::string& text);
  bool SendBinary(const void* data, size_t len);

  // 主动断开当前连接并让网络线程按退避重连（用于 ICE 失败/peer-left 后长时间收不到新 offer）。
  // 只置标记，真正的 shutdown 由网络线程在 ReadLoop 里做，避免跨线程关闭 socket。
  void ForceReconnect() { force_reconnect_.store(true); }

  // 遇到不可恢复的关闭码（4001 重复登录 / 4004 协议错误）时由上层调用，停止自动重连。
  void StopReconnecting() { reconnect_allowed_.store(false); }

  bool connected() const { return connected_.load(); }
  uint64_t connect_count() const { return connect_count_.load(); }

 private:
  void ThreadMain();
  bool ConnectSocket(std::string* error);
  // http_status 返回握手响应的 HTTP 状态码（0 表示没读到）；上层据此区分 401/403 不可恢复错误。
  bool Handshake(std::string* error, int* http_status);
  void ReadLoop(int* code, std::string* reason);
  bool ProcessFrames(std::vector<uint8_t>* message, uint8_t* message_opcode, int* code, std::string* reason);
  bool SendFrame(uint8_t opcode, const void* payload, size_t len);
  bool SendAll(const uint8_t* data, size_t len);
  bool SendCloseFrame(uint16_t code, const std::string& reason);
  void CloseSocketInternal();
  void WaitBackoff(int milliseconds);
  static void AppendPayload(std::vector<uint8_t>* out, const uint8_t* payload, size_t len,
                            const uint8_t mask[4], bool masked);

  std::string url_;
  WsEndpoint endpoint_;
  Callbacks callbacks_;
  std::thread thread_;

  std::atomic<bool> stop_{false};
  std::atomic<bool> reconnect_allowed_{true};
  std::atomic<bool> force_reconnect_{false};
  std::atomic<bool> connected_{false};
  std::atomic<uint64_t> connect_count_{0};
  std::atomic<uintptr_t> socket_{kInvalidSocket};

  std::mutex send_mutex_;
  std::mutex wait_mutex_;
  std::condition_variable wait_cv_;

  std::vector<uint8_t> read_buffer_;  // 只在网络线程访问
};

}  // namespace cg
