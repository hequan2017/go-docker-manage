// 播放端主对象：窗口、消息循环、渲染循环、信令/媒体生命周期。
//
// 线程模型：
//   - 主线程：Win32 消息、D3D11 渲染、叠层、每秒统计；
//   - WS 线程（WsClient 内部）：收信令文本帧，只更新受锁保护的状态/转发 WebRTC 信令；
//   - UDP 收流线程（仅回退链路）：重组帧后压入原始帧队列；
//   - 解码线程（仅回退链路）：FFmpeg 解码 -> NV12 渲染队列；
//   - WebRTC 内部线程（默认链路）：解码 + VideoSink，解码帧直接进渲染队列。
#pragma once

#include <windows.h>

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <deque>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "audio/audio_player.h"
#include "config.h"
#include "decode/h264_decoder.h"
#include "input/raw_input.h"
#include "net/heartbeat.h"
#include "net/udp_receiver.h"
#include "net/ws_client.h"
#include "render/d3d11_renderer.h"
#include "transport/transport_types.h"
#include "ui/overlay.h"
#include "util/json.h"

#if CG_ENABLE_WEBRTC
#include "transport/webrtc_receiver.h"
#endif

namespace cg {

class App {
 public:
  App(HINSTANCE instance, Config config);
  ~App();

  App(const App&) = delete;
  App& operator=(const App&) = delete;

  bool Init(std::string* error);
  int Run();

 private:
  struct StreamInfo {
    std::string codec = "h264";
    std::string transport;  // agent 声明的传输："webrtc" / "udp"（空=未知，按当前模式处理）
    int width = 0;
    int height = 0;
    int fps = 60;
    int bitrate_kbps = 0;
    uint16_t udp_port = 0;
    std::string agent_host;
    bool has_audio = false;
    int audio_sample_rate = 48000;
    int audio_channels = 2;
    bool valid = false;
  };

  struct RawFrame {
    std::vector<uint8_t> data;
    uint32_t frame_id = 0;
    bool keyframe = false;
    int64_t recv_us = 0;
  };

  static LRESULT CALLBACK WndProcThunk(HWND hwnd, UINT message, WPARAM wparam, LPARAM lparam);
  LRESULT WndProc(HWND hwnd, UINT message, WPARAM wparam, LPARAM lparam);

  bool RegisterWindowClass(std::string* error);
  bool CreateMainWindow(std::string* error);
  bool InitGraphics(std::string* error);
  bool InitInput(std::string* error);
  void Shutdown();

  void ConnectSignaling();
  void OnWsConnected();
  void OnWsDisconnected(int code, const std::string& reason);
  void OnWsText(const std::string& text);
  void HandleSignalMessage(const json::Value& message);
  void HandleStreamInfo(const json::Value& message);
  void HandleOfferMessage(const json::Value& message);
  void HandleIceMessage(const json::Value& message);

  bool StartUdpMedia(const StreamInfo& info);
  // 收到 stream-info：接收端已预绑定则复用（不换端口），否则新绑；随后发起 client-ready 握手。
  void ApplyStreamInfoMedia(const StreamInfo& info);
  // client-ready 握手：立即发一次，之后每 2s 重试，直到收到媒体或超时（UDP 回退链路）。
  void BeginClientReadyHandshake();
  void SendClientReady(int attempt);
  void MarkClientReadySatisfied(const char* source);
  void RearmClientReady(const char* reason);
  void StopPeriodicTimers();
  // 只停 UDP 回退链路（接收端/音频/握手状态），不影响 WebRTC；仅主线程调用。
  void StopUdpMedia();
  void StopMedia();
  void PublishDecodedFrame(DecodedFrame&& frame);

  void OnVideoFrame(UdpReceiver::VideoFrame&& frame);
  void OnAudioPacket(const uint8_t* data, size_t length, int64_t recv_us);
  void DecodeThreadMain();
  bool TakeFrameForRender(DecodedFrame* frame);

  void Tick();
  void StartHeartbeat();
  void PollHeartbeat();
  void SendStats(int64_t now_ms);
  void SendPing(int64_t now_ms);
  void RequestKeyframe(const char* reason);
  void UpdateTitle();
  void ToggleFullscreen();
  void ToggleOverlay();
  void ToggleCapture();
  void OnFocusLost();
  void OnFocusGained();
  void Quit();
  void SetStatus(const std::string& status);
  std::string StatusText() const;
  std::string BuildTitle() const;
  OverlayStats BuildOverlayStats();
  void ApplyPendingResize();
  void SetDecoderName(const std::string& name);
  // D3D11 设备丢失后重建 ID3D11Device/交换链；失败时更新状态并返回 false（由 Run 退出）。
  bool RecoverRenderer(const char* reason);

#if CG_ENABLE_WEBRTC
  // 调用前必须持有 webrtc_mutex_。
  void StartWebRtcLocked();
  // 重建预算：本代（一次 ready 入房）最多重建 3 次 PeerConnection，ICE 连通后恢复。
  bool ConsumeWebRtcRebuildBudget();
#endif

  HINSTANCE instance_ = nullptr;
  Config config_;
  HWND hwnd_ = nullptr;
  bool quit_ = false;
  bool fullscreen_ = false;
  bool initialized_ = false;
  bool shutdown_done_ = false;
  bool window_focused_ = false;
  WINDOWPLACEMENT saved_placement_{};
  LONG saved_style_ = 0;

  D3D11Renderer renderer_;
  Overlay overlay_;
  RawInput raw_input_;
  AudioPlayer audio_;
  H264Decoder decoder_;  // 仅 UDP 回退链路，解码线程独占
  WsClient ws_;
  Heartbeat heartbeat_;  // 可选：控制面会话心跳（未配置 --control 时不启用）
  std::unique_ptr<UdpReceiver> udp_;

#if CG_ENABLE_WEBRTC
  WebRtcReceiver webrtc_;
#endif
  std::mutex webrtc_mutex_;
  std::atomic<bool> webrtc_active_{false};
  std::atomic<bool> webrtc_connected_{false};
  std::mutex ice_mutex_;
  std::vector<IceServerConfig> ice_servers_;

#if CG_ENABLE_WEBRTC
  // 重建预算/待清理标记。放在 webrtc_mutex_ 之外，便于 WebRTC 回调线程只做原子写。
  std::atomic<int> webrtc_rebuild_budget_{3};
  std::atomic<bool> webrtc_reset_pending_{false};  // peer-left / ICE failed 请求清理，由主线程执行
  // 发起清理请求时的接收端代际：主线程执行清理前比对，避免把刚收到新 offer 重建好的
  // PeerConnection 又停掉（ICE failed 的延迟回调 + 新 offer 的竞态）。
  std::atomic<uint64_t> webrtc_reset_generation_{0};
  std::atomic<bool> webrtc_negotiated_{false};     // 本代是否已协商过（决定新 offer 是否必须重建）
  std::atomic<uint64_t> webrtc_generation_{0};     // 接收端代际，用于丢弃旧实例的迟到回调
  // ICE failed / peer-left 清理后等待新 offer/stream-info 的截止时间（0 = 未启动）。
  // 超时仍无新 offer/stream-info 时主动断开 WS 触发信令重连，避免永久停在“等待新的 offer”。
  std::atomic<int64_t> webrtc_offer_wait_deadline_us_{0};
#endif

  std::thread decode_thread_;
  std::atomic<bool> decode_running_{false};

  mutable std::mutex raw_mutex_;
  std::condition_variable raw_cv_;
  std::deque<RawFrame> raw_queue_;
  std::mutex decoded_mutex_;
  std::deque<DecodedFrame> decoded_queue_;
  HANDLE frame_event_ = nullptr;

  mutable std::mutex stream_mutex_;
  StreamInfo stream_info_;
  std::string status_ = "未连接";
  std::string decoder_name_ = "未初始化";
  std::string transport_name_;
  bool stream_info_pending_ = false;
  bool stream_started_ = false;
  bool decoder_reinit_ = false;
  bool media_reset_pending_ = false;
  std::string local_ip_;
  uint16_t local_udp_port_ = 0;
  // UDP 回退握手状态（全部由 stream_mutex_ 保护）。
#if !CG_ENABLE_WEBRTC
  bool udp_bind_pending_ = false;        // ready 后先绑定接收端，等 stream-info 再发 client-ready
#endif
  bool client_ready_pending_ = false;    // 还需要（重）发 client-ready
  bool client_ready_confirmed_ = false;  // 已收到媒体，停止重试
  int client_ready_attempts_ = 0;
  int64_t last_client_ready_us_ = 0;
  int64_t client_ready_deadline_us_ = 0;

  std::atomic<bool> ws_connected_{false};
  std::atomic<bool> session_restart_pending_{false};
  // 心跳回调（心跳线程）只置标记与文本，主线程 Tick 里再更新状态/退出。
  std::atomic<bool> heartbeat_should_stop_{false};
  std::atomic<bool> heartbeat_fatal_{false};
  std::mutex heartbeat_mutex_;
  std::string heartbeat_message_;
  std::atomic<bool> udp_media_active_{false};
  std::atomic<bool> periodic_timers_running_{false};  // WS 断开时置 false，停掉 1s stats / 2s ping
  std::atomic<bool> force_redraw_{true};
  std::atomic<int64_t> last_ping_ms_{0};
  std::atomic<int64_t> rtt_us_{0};
  std::atomic<int64_t> queue_us_{0};
  std::atomic<int64_t> decode_us_{0};
  std::atomic<int64_t> render_us_{0};
  std::atomic<int64_t> last_frame_us_{0};
  std::atomic<int64_t> last_keyframe_request_us_{0};
  std::atomic<int64_t> last_decode_log_ms_{0};
  std::atomic<int64_t> agent_capture_us_{0};
  std::atomic<int64_t> agent_encode_us_{0};
  std::atomic<uint64_t> frames_received_{0};
  std::atomic<uint64_t> frames_decoded_{0};
  std::atomic<uint64_t> frames_rendered_{0};
  std::atomic<uint64_t> frames_dropped_{0};
  std::atomic<uint64_t> packets_lost_{0};

  // 统计窗口（仅主线程）
  int64_t stats_window_us_ = 0;
  uint64_t stats_last_rendered_ = 0;
  uint64_t stats_last_received_ = 0;
  uint64_t stats_last_bytes_ = 0;
  uint64_t stats_last_lost_ = 0;
  double measured_fps_ = 0.0;
  double measured_recv_fps_ = 0.0;
  double measured_bitrate_kbps_ = 0.0;
  std::atomic<int64_t> last_stats_send_ms_{0};
  int64_t last_title_ms_ = 0;

  bool pending_resize_ = false;
  int pending_width_ = 0;
  int pending_height_ = 0;
  // D3D11 设备丢失恢复：每秒最多尝试一次，整个进程最多重建 kMaxDeviceRecoveries 次。
  int64_t last_device_recover_ms_ = 0;
  int device_recover_count_ = 0;
};

}  // namespace cg
