// 生命周期与线程编排：
//   WS 收线程（WsClient 内部）→ 信令处理 → 启动/停止媒体
//   采集线程 → 有界帧队列(3) → 发送线程 → ITransport（UDP 或 WebRTC）
//   音频线程（仅 UDP 回退：WASAPI 回环 → PushAudio；WebRTC 由内置 ADM 采集默认录音设备）
//   统计线程（每 1s 发 stats，3s 发 ping）
#pragma once

#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "adapt/quality_tiers.h"
#include "audio/wasapi_loopback.h"
#include "capture/dxgi_capture.h"
#include "capture/frame_queue.h"
#include "config.h"
#include "input/input_injector.h"
#include "metrics/metrics.h"
#include "net/ws_client.h"
#include "transport/transport.h"
#include "util/mini_json.h"

namespace cg {

class App {
 public:
  explicit App(Config config);
  ~App();

  int Run();

 private:
  void OnWsOpen();
  void OnWsText(const std::string& text);
  void OnWsBinary(const uint8_t* data, size_t len);
  void OnWsClosed(const std::string& reason);

  void HandleReady(const json::Value& message);
  void HandleClientReady(const json::Value& message);
  void HandlePeerJoined(const json::Value& message);
  void HandlePeerLeft();
  void HandleRequestKeyframe();
  void HandlePing(const json::Value& message);
  void HandlePong(const json::Value& message);

  void StartTransport(const std::vector<IceServerConfig>& ice_servers);
  // 对端确认在场后的统一入口：补发 stream-info，再按传输模式启动协商/媒体。
  // peer_rejoined=true 表示这是“新连接注册”触发的 peer-joined（同角色旧连接被顶替时
  // 信令不会补 peer-left），WebRTC 模式需要重建 PeerConnection 重新协商。
  void OnPeerAvailable(const char* trigger, bool resend_stream_info, bool peer_rejoined);
  // 握手静默超时告警（offer 无 answer / stream-info 无 client-ready），由 Run 循环驱动
  void CheckHandshakeTimeouts(int64_t now_ms);
  void StartMedia();
  void StopMedia();
  void SendStreamInfo();
  void SendJson(const std::string& text);
  void RequestQuit(const std::string& reason);

  void CaptureLoop();
  void SendLoop();
  void AudioLoop();
  void StatsLoop();

  StreamDescriptor BuildDescriptor() const;
  std::unique_ptr<ITransport> CreateTransport();

  // 成员顺序决定初始化顺序：config_ -> metrics_ -> ws_ -> ...
  Config config_;
  Metrics metrics_;
  net::WsClient ws_;
  InputInjector input_;
  FrameQueue frame_queue_;
  std::unique_ptr<ITransport> transport_;
  DxgiCapture capture_;
  WasapiLoopback audio_;
  AdaptiveController adaptive_;
  std::vector<IceServerConfig> ice_servers_;

  std::mutex media_mutex_;  // 串行化 StartMedia/StopMedia（ws 线程与主线程都会触发）
  std::atomic<bool> stop_{false};
  std::atomic<bool> media_started_{false};
  std::atomic<bool> transport_started_{false};

  std::mutex quit_mutex_;
  std::condition_variable quit_cv_;
  bool quit_ = false;
  std::string quit_reason_;
  int exit_code_ = 0;
  std::atomic<bool> quit_requested_{false};

  std::thread capture_thread_;
  std::thread send_thread_;
  std::thread audio_thread_;
  std::thread stats_thread_;

  std::string peer_host_;
  uint16_t peer_port_ = 0;
  bool peer_address_ready_ = false;    // 仅信令线程访问
  bool peer_joined_pending_ = false;   // peer-joined 早于 ready（仅信令线程访问）

  // 握手超时告警状态：信令线程写、Run/主线程读，用 atomic 避免竞争
  std::atomic<int64_t> udp_wait_since_ms_{0};
  std::atomic<int64_t> offer_wait_since_ms_{0};
  std::atomic<int64_t> last_handshake_warn_ms_{0};
  std::atomic<bool> remote_answer_seen_{false};
  std::atomic<bool> peer_session_active_{false};  // 对端在会话中（peer-joined 置位，peer-left 清除）
};

}  // namespace cg
