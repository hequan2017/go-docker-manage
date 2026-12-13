#include "app.h"

#include <windows.h>
#include <windowsx.h>

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <string>
#include <utility>
#include <vector>

#include "net/net_util.h"
#include "util/clock.h"
#include "util/log.h"
#include "util/text.h"
#include "wire.h"

namespace cg {
namespace {

constexpr size_t kMaxRawQueue = 8;      // 未解码的压缩帧上限
constexpr size_t kMaxDecodedQueue = 3;  // 待渲染帧上限
constexpr int64_t kFrameExpireUs = 80000;  // 到达超过 80ms 的帧直接丢弃

// UDP 回退握手：收到 stream-info 后发 client-ready；agent 没起流时每 2s 重试，10s 超时停止。
constexpr int64_t kClientReadyRetryUs = 2 * 1000 * 1000;
constexpr int64_t kClientReadyTimeoutUs = 10 * 1000 * 1000;
#if CG_ENABLE_WEBRTC
// WebRTC 重建预算：每次 ready 入房算一代，最多重建 3 次 PeerConnection，ICE 连通后恢复。
constexpr int kWebRtcRebuildBudget = 3;
// ICE failed / peer-left 清理后等待新 offer/stream-info 的超时：超过则主动断开 WS 触发信令重连。
constexpr int64_t kOfferWaitTimeoutUs = 10 * 1000 * 1000;
#endif
// D3D11 设备丢失后最多重建 3 次（每次内部还有 2 次连续失败上限），仍失败则退出。
constexpr int kMaxDeviceRecoveries = 3;

}  // namespace

App::App(HINSTANCE instance, Config config) : instance_(instance), config_(std::move(config)) {
#if CG_ENABLE_WEBRTC
  transport_name_ = "WebRTC";
#else
  transport_name_ = "UDP 回退";
#endif
}

App::~App() { Shutdown(); }

bool App::Init(std::string* error) {
  if (!RegisterWindowClass(error)) return false;
  if (!CreateMainWindow(error)) return false;
  if (!InitGraphics(error)) return false;
  if (!InitInput(error)) return false;

  frame_event_ = CreateEventW(nullptr, FALSE, FALSE, nullptr);
  if (frame_event_ == nullptr) {
    if (error) *error = "CreateEvent 失败：" + std::to_string(GetLastError());
    return false;
  }

  raw_input_.SetSender([this](const void* data, size_t length) {
    const InputEvent* input = static_cast<const InputEvent*>(data);
    const bool reliable =
        input == nullptr || input->type != static_cast<uint8_t>(InputType::kMouseMove);
#if CG_ENABLE_WEBRTC
    if (webrtc_active_.load()) {
      bool sent = false;
      {
        std::lock_guard<std::mutex> lock(webrtc_mutex_);
        sent = webrtc_.SendInput(data, length, reliable);
      }
      if (sent) return;
    }
#endif
    // WebRTC 通道尚未打开或 UDP 回退模式：走 WS 二进制帧（agent 侧可同时兼容）。
    ws_.SendBinary(data, length);
  });

  decode_running_.store(true);
  decode_thread_ = std::thread(&App::DecodeThreadMain, this);

  ConnectSignaling();
  StartHeartbeat();
  SetStatus("正在连接信令服务…");
  UpdateTitle();
  if (config_.fullscreen) ToggleFullscreen();

  initialized_ = true;
  CG_LOG_INFO("播放端初始化完成：信令=%s，会话=%s，传输=%s，窗口=%dx%d，音频=%s",
              config_.signaling.c_str(), config_.session.c_str(), transport_name_.c_str(),
              config_.width, config_.height, config_.no_audio ? "关闭" : "开启");
  return true;
}

bool App::RegisterWindowClass(std::string* error) {
  WNDCLASSEXW window_class{};
  window_class.cbSize = sizeof(window_class);
  window_class.style = CS_HREDRAW | CS_VREDRAW;
  window_class.lpfnWndProc = &App::WndProcThunk;
  window_class.hInstance = instance_ != nullptr ? instance_ : GetModuleHandleW(nullptr);
  window_class.hCursor = LoadCursorW(nullptr, IDC_ARROW);
  window_class.hbrBackground = nullptr;
  window_class.lpszClassName = L"cg-player-window";
  if (RegisterClassExW(&window_class) == 0) {
    if (error) *error = "RegisterClassExW 失败：" + std::to_string(GetLastError());
    return false;
  }
  return true;
}

bool App::CreateMainWindow(std::string* error) {
  RECT rect{0, 0, config_.width, config_.height};
  AdjustWindowRectEx(&rect, WS_OVERLAPPEDWINDOW, FALSE, 0);
  const int window_width = rect.right - rect.left;
  const int window_height = rect.bottom - rect.top;
  const int screen_width = GetSystemMetrics(SM_CXSCREEN);
  const int screen_height = GetSystemMetrics(SM_CYSCREEN);
  const int x = std::max(0, (screen_width - window_width) / 2);
  const int y = std::max(0, (screen_height - window_height) / 2);

  hwnd_ = CreateWindowExW(0, L"cg-player-window", L"cg-player", WS_OVERLAPPEDWINDOW, x, y,
                          window_width, window_height, nullptr, nullptr,
                          instance_ != nullptr ? instance_ : GetModuleHandleW(nullptr), this);
  if (hwnd_ == nullptr) {
    if (error) *error = "CreateWindowExW 失败：" + std::to_string(GetLastError());
    return false;
  }
  ShowWindow(hwnd_, SW_SHOW);
  UpdateWindow(hwnd_);
  return true;
}

bool App::InitGraphics(std::string* error) {
  RECT client{};
  GetClientRect(hwnd_, &client);
  const int width = std::max(1, static_cast<int>(client.right - client.left));
  const int height = std::max(1, static_cast<int>(client.bottom - client.top));
  if (!renderer_.Init(hwnd_, width, height, error)) return false;
  if (!overlay_.Init(error)) {
    // 叠层只是可观测性，失败不应阻塞播放
    CG_LOG_WARN("统计叠层初始化失败，将不显示叠层：%s", error != nullptr ? error->c_str() : "");
    if (error != nullptr) error->clear();
  }
  return true;
}

bool App::InitInput(std::string* error) { return raw_input_.Init(hwnd_, error); }

void App::ConnectSignaling() {
  WsClient::Callbacks callbacks;
  callbacks.on_connected = [this]() { OnWsConnected(); };
  callbacks.on_disconnected = [this](int code, const std::string& reason) {
    OnWsDisconnected(code, reason);
  };
  callbacks.on_text = [this](const std::string& text) { OnWsText(text); };
  callbacks.on_binary = [](const uint8_t*, size_t) {};

  const std::string url = BuildWsUrlWithToken(config_.signaling, config_.token);
  std::string error;
  if (!ws_.Start(url, std::move(callbacks), &error)) {
    CG_LOG_ERROR("启动 WS 客户端失败：%s", error.c_str());
    SetStatus("信令地址无效：" + error);
    return;
  }
  CG_LOG_INFO("连接信令服务：%s", config_.signaling.c_str());
}

void App::OnWsConnected() {
  ws_connected_.store(true);
  // 重连成功后恢复周期任务（1s stats / 2s ping）；断线时由 StopPeriodicTimers 停掉。
  periodic_timers_running_.store(true);
  last_ping_ms_.store(0);
  last_stats_send_ms_.store(0);
  rtt_us_.store(0);
  webrtc_connected_.store(false);
#if CG_ENABLE_WEBRTC
  // WebRTC 需要等 ready 里的 iceServers 再建 PeerConnection；UDP 回退连接上即可准备重建媒体。
  session_restart_pending_.store(false);
  // 新的 WS 代际：允许重新建链，重建预算复位。
  // 注意：这里不能复位 webrtc_negotiated_。若旧 PeerConnection 还在 active（例如 4003 重连时
  // 对端进程尚未发新 offer），清掉该标记会让随后到达的新 offer 被 SetRemoteDescription 应用
  // 到已协商过的旧 PC 上（旧 PC 与对端新 PC 的 ICE/DTLS 不匹配），表现为黑屏且不再重建。
  // “本代是否协商过”由 StartWebRtcLocked 在真正创建新接收端时复位。
  webrtc_rebuild_budget_.store(kWebRtcRebuildBudget);
#else
  session_restart_pending_.store(true);
#endif

  char buffer[512] = {};
  snprintf(buffer, sizeof(buffer),
           "{\"type\":\"hello\",\"sessionId\":%s,\"role\":\"player\",\"client\":\"cg-player/1.0\"}",
           json::Quote(config_.session).c_str());
  ws_.SendText(buffer);

  SetStatus("已连接信令，等待 ready");
  CG_LOG_INFO("已发送 hello（session=%s）", config_.session.c_str());
}

void App::OnWsDisconnected(int code, const std::string& reason) {
  // 断线后先停掉周期任务，避免在无连接状态下继续排 stats/ping（重连时 OnWsConnected 会重新启动）。
  StopPeriodicTimers();
  ws_connected_.store(false);
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    media_reset_pending_ = true;
  }
  webrtc_connected_.store(false);
#if CG_ENABLE_WEBRTC
  // WS 已断开：重连本身由 WsClient 负责，作废“等待新 offer”的计时器，
  // 否则会在重连退避期间再次请求强制重连，形成无意义的反复断开。
  webrtc_offer_wait_deadline_us_.store(0);
#endif
  char buffer[320] = {};
  switch (code) {
    case 1000:  // 本地主动请求重连（ICE 失败/peer-left 后长时间没有新 offer）
      if (reason == "本地请求重连") {
        snprintf(buffer, sizeof(buffer), "与云端实例断开，正在重连信令");
      } else {
        snprintf(buffer, sizeof(buffer), "信令断开（1000）：%s", reason.c_str());
      }
      break;
    case 4001:  // 同一会话在别处登录：继续重连会互踢，停止自动重连
      ws_.StopReconnecting();
      snprintf(buffer, sizeof(buffer), "会话已在其他播放端登录（4001），已停止重连");
      break;
    case 401:  // 令牌缺失/失效：HTTP 握手阶段就被拒，重连不会恢复
    case 403:
      ws_.StopReconnecting();
      snprintf(buffer, sizeof(buffer), "登录已失效（HTTP %d），请重新获取令牌后再启动", code);
      break;
    case 4003:  // 服务重启：正常退避重连
      snprintf(buffer, sizeof(buffer), "信令服务重启（4003），自动重连中…");
      break;
    case 4004:  // 协议错误：重连也不会好，停止并提示看日志
      ws_.StopReconnecting();
      snprintf(buffer, sizeof(buffer), "信令协议错误（4004）：%s，已停止重连", reason.c_str());
      break;
    default:
      snprintf(buffer, sizeof(buffer), "信令断开（%d）：%s", code, reason.c_str());
      break;
  }
  SetStatus(buffer);
  CG_LOG_WARN("%s", buffer);
}

void App::OnWsText(const std::string& text) {
  json::Value message;
  std::string error;
  if (!json::Value::Parse(text, &message, &error)) {
    CG_LOG_WARN("信令 JSON 解析失败：%s（原始：%.160s）", error.c_str(), text.c_str());
    return;
  }
  if (!message.is_object()) return;
  HandleSignalMessage(message);
}

void App::HandleSignalMessage(const json::Value& message) {
  const std::string type = message.GetString("type");

  if (type == kMsgReady) {
    if (const json::Value* ice_servers = message.Find("iceServers");
        ice_servers != nullptr && ice_servers->is_array()) {
      std::vector<IceServerConfig> servers;
      for (const json::Value& item : ice_servers->items()) {
        if (item.is_string()) {
          IceServerConfig server;
          server.urls.push_back(item.AsString());
          servers.push_back(std::move(server));
          continue;
        }
        if (!item.is_object()) continue;
        IceServerConfig server;
        if (const json::Value* urls = item.Find("urls");
            urls != nullptr && urls->is_array()) {
          for (const json::Value& url : urls->items()) {
            if (url.is_string()) server.urls.push_back(url.AsString());
          }
        } else if (const json::Value* url = item.Find("url");
                   url != nullptr && url->is_string()) {
          server.urls.push_back(url->AsString());
        }
        server.username = item.GetString("username", "");
        server.credential = item.GetString("credential", "");
        if (!server.urls.empty()) servers.push_back(std::move(server));
      }
      if (!servers.empty()) {
        {
          std::lock_guard<std::mutex> lock(ice_mutex_);
          ice_servers_ = servers;
        }
#if CG_ENABLE_WEBRTC
        std::lock_guard<std::mutex> lock(webrtc_mutex_);
        if (webrtc_active_.load()) webrtc_.SetIceServers(servers);
#endif
        CG_LOG_INFO("信令下发 %zu 个 ICE 服务器（下次建链生效）", servers.size());
      }
    }
    // ready 已带 iceServers，主线程据此建 PeerConnection（或重建上一次会话的接收端）。
    session_restart_pending_.store(true);
#if CG_ENABLE_WEBRTC
    SetStatus("已入房，等待 agent 的 offer / stream-info");
#else
    // UDP 回退（P0-1）：ready 就入房，先把接收端绑好，端口先固定；
    // 收到 stream-info 才发 client-ready，避免“agent 先进房导致 stream-info 被 hub 丢弃”时永久挂起。
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      udp_bind_pending_ = true;
    }
    SetStatus("已入房，等待 agent 的 stream-info");
#endif
    CG_LOG_INFO("ready：peerCount=%lld", static_cast<long long>(message.GetInt("peerCount", 0)));
    return;
  }

  if (type == kMsgPeerJoined) {
    const std::string role = message.GetString("role");
    SetStatus(role == kRoleAgent ? "agent 已加入" : "对端已加入");
    CG_LOG_INFO("peer-joined：role=%s", role.c_str());
    return;
  }

  if (type == kMsgPeerLeft) {
    const std::string role = message.GetString("role");
    SetStatus(role == kRoleAgent ? "agent 已离开，等待重连" : "对端已离开");
    CG_LOG_INFO("peer-left：role=%s", role.c_str());
    if (role == kRoleAgent) {
#if CG_ENABLE_WEBRTC
      // agent 离开后 PeerConnection 已经没有意义：主线程清理，等 agent 重新入房发新 offer。
      // 记录请求时的代际，避免清理动作晚于“新 offer 已重建接收端”而误停新连接。
      webrtc_reset_generation_.store(webrtc_generation_.load());
      webrtc_reset_pending_.store(true);
      webrtc_connected_.store(false);
#endif
      // UDP 回退：媒体已中断，新 agent 只认新的 client-ready，必须重新握手。
      RearmClientReady("agent 已离开");
    }
    return;
  }

  if (type == kMsgStreamInfo) {
    HandleStreamInfo(message);
    return;
  }

  if (type == kMsgOffer) {
    HandleOfferMessage(message);
    return;
  }

  if (type == kMsgAnswer) {
#if CG_ENABLE_WEBRTC
    const std::string sdp = message.GetString("sdp");
    if (!sdp.empty()) {
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      webrtc_.HandleAnswer(sdp);
    }
#endif
    return;
  }

  if (type == kMsgIce) {
    HandleIceMessage(message);
    return;
  }

  if (type == kMsgPong) {
    const int64_t sent_ms = message.GetInt("t", 0);
    if (sent_ms > 0) {
      const int64_t rtt_us = (NowMs() - sent_ms) * 1000;
      if (rtt_us >= 0) rtt_us_.store(rtt_us);
    }
    return;
  }

  if (type == kMsgPing) {
    char buffer[128] = {};
    snprintf(buffer, sizeof(buffer), "{\"type\":\"pong\",\"t\":%lld}",
             static_cast<long long>(message.GetInt("t", 0)));
    ws_.SendText(buffer);
    return;
  }

  if (type == kMsgStats) {
    const double capture_ms = message.GetNumber("captureMs", 0.0);
    const double encode_ms = message.GetNumber("encodeMs", 0.0);
    if (capture_ms > 0.0) agent_capture_us_.store(static_cast<int64_t>(capture_ms * 1000.0));
    if (encode_ms > 0.0) agent_encode_us_.store(static_cast<int64_t>(encode_ms * 1000.0));
    return;
  }

  if (type == kMsgError) {
    char buffer[256] = {};
    snprintf(buffer, sizeof(buffer), "信令错误：%s %s", message.GetString("code", "").c_str(),
             message.GetString("message", "").c_str());
    SetStatus(buffer);
    CG_LOG_ERROR("%s", buffer);
    return;
  }

  if (type == kMsgBye) {
    SetStatus("对端结束会话：" + message.GetString("reason", ""));
    CG_LOG_INFO("收到 bye：%s", message.GetString("reason", "").c_str());
    return;
  }

  CG_LOG_INFO("未知信令消息类型：%s", type.c_str());
}

void App::HandleStreamInfo(const json::Value& message) {
#if CG_ENABLE_WEBRTC
  // 收到 stream-info 说明 agent 仍然存活：取消“等待新 offer/stream-info”的超时兜底。
  webrtc_offer_wait_deadline_us_.store(0);
#endif
  StreamInfo info;
  info.codec = message.GetString("codec", "h264");
  info.transport = message.GetString("transport", "");
  info.width = static_cast<int>(message.GetInt("width", 0));
  info.height = static_cast<int>(message.GetInt("height", 0));
  info.fps = static_cast<int>(message.GetInt("fps", 60));
  info.bitrate_kbps = static_cast<int>(message.GetInt("bitrateKbps", 0));
  info.udp_port = static_cast<uint16_t>(message.GetInt("udpPort", 0));
  info.agent_host = message.GetString("host", "");
  info.valid = true;

  if (const json::Value* audio = message.Find("audio");
      audio != nullptr && audio->is_object()) {
    info.has_audio = audio->GetString("codec", "") == "opus";
    info.audio_sample_rate = static_cast<int>(audio->GetInt("sampleRate", 48000));
    info.audio_channels = static_cast<int>(audio->GetInt("channels", 2));
  }

  bool media_established = false;
  bool media_flowing = false;
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    stream_info_ = info;
    // 媒体已建立时，重复/延迟到达的 stream-info 只更新叠层信息，绝不重建已建立的连接。
    media_established = stream_started_ && (udp_media_active_.load()
#if CG_ENABLE_WEBRTC
                                            || webrtc_active_.load()
#endif
    );
    media_flowing = client_ready_confirmed_;
    if (!media_established) stream_info_pending_ = true;
  }

  CG_LOG_INFO("收到 stream-info：codec=%s %dx%d@%d %d kbps，transport=%s，udpPort=%u，audio=%s",
              info.codec.c_str(), info.width, info.height, info.fps, info.bitrate_kbps,
              info.transport.empty() ? "未声明" : info.transport.c_str(),
              static_cast<unsigned>(info.udp_port), info.has_audio ? "opus" : "无");

  if (media_established) {
    if (!media_flowing && udp_media_active_.load()) {
      // agent 重发 stream-info 通常说明它没收到 client-ready：只重发握手，不重建 UDP 接收端，
      // 否则本机端口会变，agent 刚拿到的地址立刻失效。
      RearmClientReady("收到重发的 stream-info 且尚未收到媒体");
    } else {
      CG_LOG_INFO("收到重复 stream-info（媒体已建立），仅更新叠层信息，不重建媒体");
    }
  }
}

void App::HandleOfferMessage(const json::Value& message) {
  const std::string sdp = message.GetString("sdp");
  if (sdp.empty()) {
    CG_LOG_WARN("收到 offer 但缺少 sdp 字段");
    return;
  }
#if CG_ENABLE_WEBRTC
  // 新 offer 到达：取消 peer-left / ICE failed 后启动的“等待新 offer”超时兜底。
  webrtc_offer_wait_deadline_us_.store(0);
#endif
  CG_LOG_INFO("收到 offer（%zu 字节）", sdp.size());
#if CG_ENABLE_WEBRTC
  std::lock_guard<std::mutex> lock(webrtc_mutex_);
  if (webrtc_negotiated_.load()) {
    // 本代已经协商过一次：再收到 offer 说明 agent 重建了会话（或旧 PC 已 failed/closed），
    // 旧 PeerConnection 不能复用（否则黑屏），按预算重建后再应用新 offer。
    if (!ConsumeWebRtcRebuildBudget()) {
      CG_LOG_ERROR("WebRTC 重建预算已用尽（本代 %d 次），忽略本次 offer；等信令重新入房后再试",
                   kWebRtcRebuildBudget);
      SetStatus("WebRTC 重建次数用尽，等待信令重连");
      return;
    }
    CG_LOG_WARN("旧 PeerConnection 不可复用，重建接收端（剩余重建预算 %d）",
                webrtc_rebuild_budget_.load());
    StartWebRtcLocked();  // 内部先 Stop 旧实例
  } else if (!webrtc_active_.load()) {
    StartWebRtcLocked();
  }
  if (webrtc_active_.load()) {
    webrtc_negotiated_.store(true);
    webrtc_.HandleOffer(sdp);
  } else {
    SetStatus("WebRTC 启动失败，无法处理 offer");
  }
#else
  SetStatus("本构建未启用 WebRTC，无法处理 offer");
  CG_LOG_WARN("收到 offer，但构建时未启用 libwebrtc（-DCG_TRANSPORT=udp）");
#endif
}

void App::HandleIceMessage(const json::Value& message) {
  const std::string candidate = message.GetString("candidate");
  if (candidate.empty()) return;
  const std::string mid = message.GetString("sdpMid");
  const int mline = static_cast<int>(message.GetInt("sdpMLineIndex", 0));
#if CG_ENABLE_WEBRTC
  std::lock_guard<std::mutex> lock(webrtc_mutex_);
  if (webrtc_active_.load()) webrtc_.HandleRemoteIce(candidate, mid, mline);
#endif
}

void App::StartHeartbeat() {
  if (config_.control.empty()) {
    CG_LOG_WARN(
        "未配置 --control/--control-token/--session-id：控制面心跳关闭。"
        "控制面会在 90 秒无心跳后自动结算并关闭会话（计费/在线时长也会失真）");
    return;
  }
  HeartbeatConfig hb;
  hb.base_url = config_.control;
  hb.token = config_.control_token;
  hb.session_id = config_.control_session_id;

  HeartbeatCallbacks callbacks;
  callbacks.on_should_stop = [this](int64_t remaining_seconds, const std::string& reason) {
    std::string message = reason;
    if (remaining_seconds >= 0) {
      message += "（剩余 " + std::to_string(remaining_seconds) + " 秒）";
    }
    {
      std::lock_guard<std::mutex> lock(heartbeat_mutex_);
      heartbeat_message_ = message;
    }
    heartbeat_should_stop_.store(true);
  };
  callbacks.on_fatal = [this](const std::string& reason) {
    {
      std::lock_guard<std::mutex> lock(heartbeat_mutex_);
      heartbeat_message_ = reason;
    }
    heartbeat_fatal_.store(true);
  };

  std::string error;
  if (!heartbeat_.Start(hb, std::move(callbacks), &error)) {
    CG_LOG_ERROR("控制面心跳启动失败：%s", error.c_str());
  }
}

void App::PollHeartbeat() {
  if (heartbeat_fatal_.exchange(false)) {
    std::string message;
    {
      std::lock_guard<std::mutex> lock(heartbeat_mutex_);
      message = heartbeat_message_;
    }
    heartbeat_.Stop();
    SetStatus("控制面心跳失败：" + message);
    CG_LOG_ERROR("%s", message.c_str());
  }
  if (heartbeat_should_stop_.exchange(false)) {
    std::string message;
    {
      std::lock_guard<std::mutex> lock(heartbeat_mutex_);
      message = heartbeat_message_;
    }
    heartbeat_.Stop();
    SetStatus(message);
    CG_LOG_WARN("%s：播放器主动结束（控制面会在心跳超时后完成结算）", message.c_str());
    Quit();
  }
}

#if CG_ENABLE_WEBRTC
void App::StartWebRtcLocked() {
  webrtc_.Stop();
  webrtc_connected_.store(false);
  // 代际号：旧接收端在 Stop 期间仍可能回调（例如 ICE failed），用代际过滤，
  // 避免迟到的回调把刚建好的新 PeerConnection 又清掉。
  const uint64_t generation = webrtc_generation_.fetch_add(1) + 1;
  WebRtcCallbacks callbacks;
  callbacks.send_signal = [this](const std::string& json) { ws_.SendText(json); };
  callbacks.on_frame = [this](DecodedFrame&& frame) {
    last_frame_us_.store(frame.recv_us);
    PublishDecodedFrame(std::move(frame));
  };
  callbacks.on_keyframe_needed = [this]() { RequestKeyframe("WebRTC 丢包/解码失败"); };
  callbacks.on_state = [this](const std::string& state) { SetStatus(state); };
  callbacks.on_decoder = [this](const std::string& name) { SetDecoderName(name); };
  callbacks.on_ice_connected = [this, generation](bool connected) {
    if (webrtc_generation_.load() != generation) return;  // 旧接收端的迟到回调
    const bool was_connected = webrtc_connected_.exchange(connected);
    if (connected && !was_connected) {
      // 链路真正连通：重建预算复位（此前失败的次数不再累计）。
      webrtc_rebuild_budget_.store(kWebRtcRebuildBudget);
      // ICE 真正连通后才允许请求关键帧，避免协商阶段空发 request-keyframe。
      last_keyframe_request_us_.store(0);
      RequestKeyframe("WebRTC 已连接，等待首帧");
    }
  };
  callbacks.on_ice_failed = [this, generation]() {
    // ICE 失败不可恢复：PeerConnection 只清理不重建，等 agent 的新 offer。
    // 该回调运行在 WebRTC signaling 线程，这里只置原子标记，实际清理交给主线程 Tick（避免自锁）。
    if (webrtc_generation_.load() != generation) return;  // 旧接收端的迟到回调
    webrtc_reset_generation_.store(generation);
    webrtc_reset_pending_.store(true);
  };

  std::vector<IceServerConfig> ice_servers;
  {
    std::lock_guard<std::mutex> lock(ice_mutex_);
    ice_servers = ice_servers_;
  }

  std::string error;
  if (!webrtc_.Start(config_.session, ice_servers, !config_.no_audio, std::move(callbacks),
                     &error)) {
    webrtc_active_.store(false);
    CG_LOG_ERROR("WebRTC 接收端启动失败：%s", error.c_str());
    SetStatus("WebRTC 启动失败：" + error);
    return;
  }
  webrtc_active_.store(true);
  webrtc_negotiated_.store(false);  // 新建的 PeerConnection 还没协商过
  CG_LOG_INFO("WebRTC 接收端已启动（等待 offer）");
}

bool App::ConsumeWebRtcRebuildBudget() {
  int remaining = webrtc_rebuild_budget_.load();
  while (remaining > 0) {
    if (webrtc_rebuild_budget_.compare_exchange_weak(remaining, remaining - 1)) return true;
  }
  return false;
}
#endif

void App::Tick() {
  const int64_t now_ms = NowMs();

  bool reset_media = false;
  bool start_media = false;
  bool restart_session = false;
#if !CG_ENABLE_WEBRTC
  bool bind_udp = false;
#endif
  StreamInfo pending_info;

  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    if (media_reset_pending_) {
      media_reset_pending_ = false;
      reset_media = true;
    }
#if !CG_ENABLE_WEBRTC
    if (udp_bind_pending_) {
      udp_bind_pending_ = false;
      bind_udp = true;
    }
#endif
    if (stream_info_pending_) {
      stream_info_pending_ = false;
      start_media = true;
      pending_info = stream_info_;
    }
  }
  restart_session = session_restart_pending_.exchange(false);
#if CG_ENABLE_WEBRTC
  const bool reset_webrtc = webrtc_reset_pending_.exchange(false);
  const uint64_t reset_generation = webrtc_reset_generation_.load();
#endif

  if (reset_media) StopMedia();

#if CG_ENABLE_WEBRTC
  if (reset_webrtc && reset_generation != webrtc_generation_.load()) {
    // 清理请求发出后，WS 线程已经用新 offer 重建了接收端（代际已变）：
    // 这次清理针对的是旧 PC，直接丢弃，否则会把刚建好的连接停掉（黑屏竞态）。
    CG_LOG_INFO("忽略过期的 WebRTC 清理请求（请求代际 %llu，当前代际 %llu）",
                static_cast<unsigned long long>(reset_generation),
                static_cast<unsigned long long>(webrtc_generation_.load()));
  } else if (reset_webrtc) {
    // peer-left / ICE failed：PeerConnection 已不可用，清理掉等 agent 的新 offer。
    // 这里不自动重建（对端没发 offer 时重建也没用），重建预算在收到新 offer 时扣减。
    {
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      webrtc_.Stop();
      webrtc_active_.store(false);
    }
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      stream_started_ = false;  // 等新 offer 再恢复，避免空发 request-keyframe
    }
    webrtc_connected_.store(false);
    SetStatus("WebRTC 连接失效，已清理并等待新的 offer");
    CG_LOG_WARN(
        "WebRTC 连接失效（peer-left / ICE 失败）：已清理 PeerConnection，等待新 offer（剩余重建预算 %d）",
        webrtc_rebuild_budget_.load());
    // 兜底：清理后 10 秒内仍没有新 offer/stream-info，说明 agent 没有重建（或 offer 丢失）。
    // 只清理不重连会让播放端永久停在“等待新的 offer”，所以超时后主动断开信令触发重连。
    webrtc_offer_wait_deadline_us_.store(NowUs() + kOfferWaitTimeoutUs);
  }
#endif

  if (restart_session) {
#if CG_ENABLE_WEBRTC
    if (!webrtc_active_.load()) {
      StopMedia();
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      // 等锁期间 WS 线程可能已经因 offer 先启动了接收端，这里再确认一次，避免把已协商的连接重建掉。
      if (!webrtc_active_.load()) StartWebRtcLocked();
    }
#else
    StopMedia();
#endif
  }

#if CG_ENABLE_WEBRTC
  const int64_t offer_wait_deadline = webrtc_offer_wait_deadline_us_.load();
  if (offer_wait_deadline != 0 && NowUs() >= offer_wait_deadline) {
    webrtc_offer_wait_deadline_us_.store(0);
    SetStatus("与云端实例断开，正在重连信令");
    CG_LOG_WARN(
        "ICE 失败/peer-left 后 %d 秒内未收到新的 offer 或 stream-info：主动断开信令触发重连",
        static_cast<int>(kOfferWaitTimeoutUs / 1000000));
    ws_.ForceReconnect();
  }
#endif

#if CG_ENABLE_WEBRTC
  // UDP 回退与 WebRTC 互斥：接收端已建立时，停掉此前因 stream-info（未声明 transport）提前启动的
  // UDP 链路，避免 UDP 线程空转、client-ready 继续重发，以及 10s 超时状态覆盖 WebRTC 状态。
  if (webrtc_active_.load() && udp_media_active_.load()) {
    CG_LOG_INFO("WebRTC 接收端已建立，停止先启动的 UDP 回退链路");
    StopUdpMedia();
  }
#endif

#if !CG_ENABLE_WEBRTC
  if (bind_udp) {
    // UDP 回退（P0-1）：ready 后先绑定接收端。stream-info 可能因“agent 先进房”被 hub 丢弃，
    // 先绑好端口，agent 补发 stream-info 时才能立刻回 client-ready。
    if (!udp_media_active_.load()) {
      StreamInfo placeholder;
      {
        std::lock_guard<std::mutex> lock(stream_mutex_);
        placeholder = stream_info_;
      }
      StartUdpMedia(placeholder);
    }
  }
#endif

  if (start_media) ApplyStreamInfoMedia(pending_info);

  // UDP 回退握手：收到 stream-info 后发 client-ready；每 2s 重试，直到收到媒体或 10s 超时。
  bool send_client_ready = false;
  int client_ready_attempt = 0;
  bool client_ready_timeout = false;
  int client_ready_timeout_attempts = 0;
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    if (client_ready_pending_) {
      const int64_t now_us = NowUs();
      if (client_ready_deadline_us_ == 0) {
        client_ready_deadline_us_ = now_us + kClientReadyTimeoutUs;
      }
      if (last_client_ready_us_ == 0 || now_us - last_client_ready_us_ >= kClientReadyRetryUs) {
        last_client_ready_us_ = now_us;
        ++client_ready_attempts_;
        client_ready_attempt = client_ready_attempts_;
        send_client_ready = true;
      }
      if (now_us >= client_ready_deadline_us_) {
        client_ready_pending_ = false;
        client_ready_timeout = true;
        client_ready_timeout_attempts = client_ready_attempts_;
      }
    }
  }
  if (send_client_ready) SendClientReady(client_ready_attempt);
  if (client_ready_timeout) {
    SetStatus("UDP 未收到媒体，client-ready 握手超时");
    CG_LOG_WARN(
        "UDP 回退：client-ready 已重试 %d 次仍无媒体，停止重试"
        "（agent 重发 stream-info 或信令重连后可再次触发）",
        client_ready_timeout_attempts);
  }

  ApplyPendingResize();
  PollHeartbeat();
  raw_input_.FlushPendingMove();

  if (!periodic_timers_running_.load() && stats_window_us_ != 0) {
    // WS 已断开：清零统计窗口，避免重连后第一条 stats 用跨断线的时间窗口算出异常码率。
    stats_window_us_ = 0;
    stats_last_rendered_ = frames_rendered_.load();
    stats_last_received_ = frames_received_.load();
    stats_last_bytes_ = 0;
    stats_last_lost_ = 0;
    measured_fps_ = 0.0;
    measured_recv_fps_ = 0.0;
    measured_bitrate_kbps_ = 0.0;
  }
  if (periodic_timers_running_.load() &&
      (last_stats_send_ms_.load() == 0 || now_ms - last_stats_send_ms_.load() >= 1000)) {
#if CG_ENABLE_WEBRTC
    if (webrtc_active_.load()) {
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      webrtc_.PollStats();
    }
#endif
    SendStats(now_ms);
  }
  if (periodic_timers_running_.load() &&
      (last_ping_ms_.load() == 0 || now_ms - last_ping_ms_.load() >= 2000)) {
    SendPing(now_ms);
  }

  // 只有“声明的参数已到 + 媒体通道已建立”才催 IDR：
  // WebRTC 收到 stream-info 但还没收到 offer 时，不应该每 1.5s 发一次 request-keyframe。
  bool media_expected = stream_started_ && (udp_media_active_.load()
#if CG_ENABLE_WEBRTC
                                           || webrtc_active_.load()
#endif
  );
#if CG_ENABLE_WEBRTC
  if (webrtc_active_.load() && webrtc_connected_.load()) media_expected = true;
#endif
  if (media_expected) {
    bool transport_ready = true;
#if CG_ENABLE_WEBRTC
    if (webrtc_active_.load()) transport_ready = webrtc_connected_.load();
#endif
    if (transport_ready) {
      const int64_t last_frame = last_frame_us_.load();
      if (last_frame == 0 || NowUs() - last_frame > 1500000) {
        RequestKeyframe("超过 1.5 秒未收到视频帧");
      }
    }
  }

  if (now_ms - last_title_ms_ >= 500) UpdateTitle();
}

bool App::StartUdpMedia(const StreamInfo& info) {
  StopMedia();
  udp_media_active_.store(true);

  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    // info.valid=false 表示“ready 后预绑定”，真正的 stream-info 还没到：
    // 此时不能置 stream_started_，否则重复 stream-info 会被误判成“媒体已建立”而不再回 client-ready。
    if (info.valid) {
      stream_info_ = info;
      stream_started_ = true;
    }
    decoder_reinit_ = info.valid;
  }

  udp_.reset(new UdpReceiver());
  std::string error;
  const bool started = udp_->Start(
      [this](UdpReceiver::VideoFrame&& frame) { OnVideoFrame(std::move(frame)); },
      [this](const uint8_t* data, size_t length, int64_t recv_us) {
        OnAudioPacket(data, length, recv_us);
      },
      [this]() { RequestKeyframe("UDP 丢包"); }, &error);
  if (!started) {
    udp_.reset();
    CG_LOG_ERROR("UDP 启动失败：%s", error.c_str());
    SetStatus("UDP 绑定失败：" + error);
    std::lock_guard<std::mutex> lock(stream_mutex_);
    stream_started_ = false;
    return false;
  }
  local_udp_port_ = udp_->local_port();

  if (info.valid && info.has_audio && !config_.no_audio) {
    std::string audio_error;
    if (!audio_.Start(&audio_error)) {
      CG_LOG_WARN("音频启动失败，改为纯视频：%s", audio_error.c_str());
    }
  }

  // 以 agent 地址（stream-info 带 host 时）或信令地址为探路目标，得到本机出口 IP。
  // 预绑定时也先探一次，stream-info 到达后即可立刻发 client-ready。
  WsEndpoint endpoint;
  std::string parse_error;
  std::string probe_host;
  uint16_t probe_port = 8443;
  if (!info.agent_host.empty()) {
    probe_host = info.agent_host;
  } else if (ParseWsUrl(config_.signaling, &endpoint, &parse_error)) {
    probe_host = endpoint.host;
    probe_port = endpoint.port;
  }
  if (!probe_host.empty()) {
    local_ip_ = ProbeLocalIpv4(probe_host, probe_port, &parse_error);
  }
  if (local_ip_.empty()) {
    local_ip_ = "127.0.0.1";
    CG_LOG_WARN("本机出口 IP 探测失败（%s），client-ready 使用 127.0.0.1", parse_error.c_str());
  }

  if (info.valid) {
    CG_LOG_INFO("UDP 接收端已就绪：本机端口 %u，出口 IP %s，开始 client-ready 握手",
                static_cast<unsigned>(local_udp_port_), local_ip_.c_str());
    BeginClientReadyHandshake();
    SetStatus("串流中（UDP 回退）");
  } else {
    CG_LOG_INFO("UDP 接收端已预绑定：本机端口 %u，出口 IP %s，等 stream-info 后再发 client-ready",
                static_cast<unsigned>(local_udp_port_), local_ip_.c_str());
    SetStatus("UDP 接收端已就绪，等待 stream-info");
  }
  return true;
}

void App::ApplyStreamInfoMedia(const StreamInfo& info) {
#if CG_ENABLE_WEBRTC
  // stream-info 里 agent 会声明 transport；WebRTC 构建要据此判断该走哪个通道。
  const bool agent_udp = !info.transport.empty() && info.transport != "webrtc";
  if (info.transport == "webrtc" && !webrtc_active_.load()) {
    // agent 明确声明用 WebRTC：绝不能启动 UDP 回退（agent 不会推 UDP），只记录信息等 offer。
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      stream_info_ = info;
      // agent 已在 peer-joined 时先发 stream-info、后发 offer，若这里不置位，
      // 标题/叠层的分辨率要等到下一次 stream-info（可能整个会话都不再来）。
      // 只标记“参数已就绪”，真正的媒体就绪仍由 PeerConnection 决定。
      stream_started_ = true;
    }
    SetStatus("等待 agent 的 WebRTC offer");
    CG_LOG_INFO("stream-info 声明 transport=webrtc，等待 offer（不启动 UDP 回退）");
    return;
  }
  if (webrtc_active_.load() && !agent_udp) {
    // WebRTC 模式下 stream-info 只用于显示分辨率/码率，媒体由 PeerConnection 负责。
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      stream_info_ = info;
      stream_started_ = true;
    }
    SetStatus("WebRTC 收流中");
    return;
  }
  if (agent_udp) {
    CG_LOG_WARN("agent 声明 transport=%s，切换到 UDP 回退链路", info.transport.c_str());
  }
#else
  if (info.transport == "webrtc") {
    CG_LOG_ERROR("agent 使用 WebRTC，但本播放器构建未启用 WebRTC（-DCG_TRANSPORT=udp）");
    SetStatus("agent 使用 WebRTC，本构建不支持（需 WebRTC 版本播放器）");
    return;
  }
#endif

  // 已经预绑定 UDP 端口（ready 后）：只更新参数并发 client-ready，不重建接收端，
  // 否则本机端口变化，agent 刚拿到的 client-ready 就失效了。
  if (udp_media_active_.load()) {
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      stream_info_ = info;
      stream_started_ = true;
      decoder_reinit_ = true;  // 还没有帧，按 stream-info 提示重建解码器
    }
    CG_LOG_INFO("复用已绑定的 UDP 接收端（本机端口 %u），开始 client-ready 握手",
                static_cast<unsigned>(local_udp_port_));
    // 预绑定时还没有 stream-info，音频要等这里拿到“是否带音频”再启动。
    if (info.has_audio && !config_.no_audio) {
      std::string audio_error;
      if (!audio_.Start(&audio_error)) {
        CG_LOG_WARN("音频启动失败，改为纯视频：%s", audio_error.c_str());
      }
    }
    BeginClientReadyHandshake();
    SetStatus("串流中（UDP 回退）");
    return;
  }
  StartUdpMedia(info);
}

void App::BeginClientReadyHandshake() {
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    if (local_udp_port_ == 0) return;
    client_ready_pending_ = true;
    client_ready_confirmed_ = false;
    client_ready_attempts_ = 0;
    last_client_ready_us_ = 0;  // 下一轮 Tick 立刻发第一条
    client_ready_deadline_us_ = 0;
  }
  last_keyframe_request_us_.store(0);
  RequestKeyframe("开始收流");
  CG_LOG_INFO("UDP 回退：开始 client-ready 握手（每 2s 重试，直到收到媒体或 %d 秒超时）",
              static_cast<int>(kClientReadyTimeoutUs / 1000000));
}

void App::SendClientReady(int attempt) {
  if (local_udp_port_ == 0) return;
  if (!ws_connected_.load()) return;
  const std::string host = local_ip_.empty() ? std::string("127.0.0.1") : local_ip_;
  char buffer[192] = {};
  snprintf(buffer, sizeof(buffer), "{\"type\":\"client-ready\",\"host\":%s,\"port\":%u}",
           json::Quote(host).c_str(), local_udp_port_);
  if (ws_.SendText(buffer)) {
    CG_LOG_INFO("已发送 client-ready（第 %d 次）：%s:%u", attempt, host.c_str(),
                static_cast<unsigned>(local_udp_port_));
  }
}

void App::MarkClientReadySatisfied(const char* source) {
  bool was_pending = false;
  int attempts = 0;
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    if (client_ready_confirmed_ && !client_ready_pending_) return;
    was_pending = client_ready_pending_;
    attempts = client_ready_attempts_;
    client_ready_pending_ = false;
    client_ready_confirmed_ = true;
  }
  if (was_pending) {
    CG_LOG_INFO("UDP 已收到%s，client-ready 握手完成（共发送 %d 次）", source, attempts);
  }
}

void App::RearmClientReady(const char* reason) {
  bool armed = false;
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    if (!udp_media_active_.load() || !stream_started_) return;
    client_ready_pending_ = true;
    client_ready_confirmed_ = false;
    client_ready_attempts_ = 0;
    last_client_ready_us_ = 0;
    client_ready_deadline_us_ = 0;
    armed = true;
  }
  if (armed) CG_LOG_INFO("UDP 回退：%s，重新开始 client-ready 握手", reason);
}

void App::StopPeriodicTimers() {
  // WS 断开后停掉 1s stats / 2s ping：避免无连接时继续排队发送；重连时 OnWsConnected 重新启动。
  periodic_timers_running_.store(false);
  last_stats_send_ms_.store(0);
  last_ping_ms_.store(0);
}

void App::StopUdpMedia() {
  const bool was_active = udp_media_active_.exchange(false);
  if (udp_) {
    udp_->Stop();
    udp_.reset();
  }
  audio_.Stop();
  local_udp_port_ = 0;
  local_ip_.clear();

  {
    std::lock_guard<std::mutex> lock(raw_mutex_);
    raw_queue_.clear();
  }
  {
    std::lock_guard<std::mutex> lock(decoded_mutex_);
    decoded_queue_.clear();
  }
  // client-ready 握手状态跟着 UDP 链路一起复位，下次 stream-info 重新开始。
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    client_ready_pending_ = false;
    client_ready_confirmed_ = false;
    client_ready_attempts_ = 0;
    last_client_ready_us_ = 0;
    client_ready_deadline_us_ = 0;
  }
  if (was_active) CG_LOG_INFO("UDP 回退链路已停止");
}

void App::StopMedia() {
  StopUdpMedia();

#if CG_ENABLE_WEBRTC
  {
    std::lock_guard<std::mutex> lock(webrtc_mutex_);
    webrtc_.Stop();
  }
  webrtc_active_.store(false);
#endif

  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    stream_started_ = false;
    decoder_reinit_ = true;
  }
  webrtc_connected_.store(false);
  CG_LOG_INFO("媒体会话已停止");
}

void App::PublishDecodedFrame(DecodedFrame&& frame) {
  const int64_t now_us = NowUs();
  if (frame.recv_us == 0) frame.recv_us = now_us;
  if (frame.decode_ms > 0.0) {
    decode_us_.store(static_cast<int64_t>(frame.decode_ms * 1000.0));
  }
  if (now_us - frame.recv_us > kFrameExpireUs) {
    frames_dropped_.fetch_add(1);
    return;
  }
  frames_received_.fetch_add(1);
  frames_decoded_.fetch_add(1);
  {
    std::lock_guard<std::mutex> lock(decoded_mutex_);
    while (decoded_queue_.size() >= kMaxDecodedQueue) {
      decoded_queue_.pop_front();
      frames_dropped_.fetch_add(1);
    }
    decoded_queue_.push_back(std::move(frame));
  }
  force_redraw_.store(true);
  if (frame_event_ != nullptr) SetEvent(frame_event_);
}

void App::OnVideoFrame(UdpReceiver::VideoFrame&& frame) {
  last_frame_us_.store(frame.recv_us);
  // 收到真实媒体：client-ready 握手成功，停掉 2s 重试。
  MarkClientReadySatisfied("视频帧");

  RawFrame raw;
  raw.data = std::move(frame.data);
  raw.frame_id = frame.frame_id;
  raw.keyframe = frame.keyframe;
  raw.recv_us = frame.recv_us;

  bool queue_overflow = false;
  {
    std::lock_guard<std::mutex> lock(raw_mutex_);
    while (raw_queue_.size() >= kMaxRawQueue) {
      raw_queue_.pop_front();
      frames_dropped_.fetch_add(1);
      queue_overflow = true;
    }
    raw_queue_.push_back(std::move(raw));
  }
  raw_cv_.notify_one();
  if (queue_overflow) RequestKeyframe("解码队列溢出");
}

void App::OnAudioPacket(const uint8_t* data, size_t length, int64_t recv_us) {
  (void)recv_us;
  MarkClientReadySatisfied("音频包");
  audio_.PushOpus(data, length);
}

void App::DecodeThreadMain() {
  bool decoder_ready = false;

  while (decode_running_.load()) {
    bool reinitialize = false;
    int hint_width = 0;
    int hint_height = 0;
    {
      std::lock_guard<std::mutex> lock(stream_mutex_);
      reinitialize = decoder_reinit_;
      decoder_reinit_ = false;
      hint_width = stream_info_.width;
      hint_height = stream_info_.height;
    }
    if (reinitialize) {
      if (!udp_media_active_.load()) {
        // WebRTC 模式（或还没有 UDP 会话）由自定义 VideoDecoder 负责解码，
        // 这条线程不需要再建一个软/硬解器。
        decoder_.Close();
        decoder_ready = false;
        continue;
      }
      decoder_.Close();
      decoder_ready = false;
      std::string error;
      if (decoder_.Init(hint_width, hint_height, &error)) {
        decoder_ready = true;
        SetDecoderName(decoder_.name());
        CG_LOG_INFO("UDP 解码器就绪：%s（提示 %dx%d）", decoder_.name().c_str(), hint_width,
                    hint_height);
      } else {
        SetDecoderName("初始化失败");
        CG_LOG_ERROR("解码器初始化失败：%s", error.c_str());
      }
    }

    RawFrame frame;
    bool have_frame = false;
    {
      std::unique_lock<std::mutex> lock(raw_mutex_);
      raw_cv_.wait_for(lock, std::chrono::milliseconds(20), [this] {
        return !raw_queue_.empty() || !decode_running_.load();
      });
      if (!raw_queue_.empty()) {
        frame = std::move(raw_queue_.front());
        raw_queue_.pop_front();
        have_frame = true;
      }
    }
    if (!have_frame) continue;
    if (!decoder_ready) {
      frames_dropped_.fetch_add(1);
      continue;
    }

    const int64_t now_us = NowUs();
    if (now_us - frame.recv_us > kFrameExpireUs) {
      frames_dropped_.fetch_add(1);
      RequestKeyframe("压缩帧在队列中已过期");
      continue;
    }
    queue_us_.store(now_us - frame.recv_us);

    std::vector<DecodedFrame> frames;
    std::string error;
    const int64_t start_us = NowUs();
    const bool decoded = decoder_.Decode(frame.data.data(), frame.data.size(), frame.recv_us,
                                        frame.keyframe, &frames, &error);
    if (!decoded) {
      const int64_t now_ms = NowMs();
      if (now_ms - last_decode_log_ms_.load() > 1000) {
        last_decode_log_ms_.store(now_ms);
        CG_LOG_WARN("解码失败：%s", error.c_str());
      }
      RequestKeyframe("解码失败");
      continue;
    }
    decode_us_.store(NowUs() - start_us);

    for (DecodedFrame& output : frames) {
      PublishDecodedFrame(std::move(output));
    }
  }
}

bool App::TakeFrameForRender(DecodedFrame* frame) {
  if (frame == nullptr) return false;
  std::lock_guard<std::mutex> lock(decoded_mutex_);
  const int64_t now_us = NowUs();
  while (!decoded_queue_.empty() && now_us - decoded_queue_.front().recv_us > kFrameExpireUs) {
    decoded_queue_.pop_front();
    frames_dropped_.fetch_add(1);
  }
  if (decoded_queue_.empty()) return false;
  while (decoded_queue_.size() > 1) {
    decoded_queue_.pop_front();
    frames_dropped_.fetch_add(1);
  }
  *frame = std::move(decoded_queue_.front());
  decoded_queue_.pop_front();
  return true;
}

void App::SendStats(int64_t now_ms) {
  last_stats_send_ms_.store(now_ms);
  const int64_t now_us = NowUs();
  if (stats_window_us_ == 0) stats_window_us_ = now_us;
  const double seconds = static_cast<double>(now_us - stats_window_us_) / 1000000.0;

  uint64_t bytes = 0;
  uint64_t lost = 0;
  double jitter_ms = 0.0;
  double bitrate_kbps = 0.0;
  double loss_percent = 0.0;  // 控制面心跳上报的丢包率（百分比）
  // WebRTC 模式下优先上报候选对 currentRoundTripTime（媒体面真实 RTT），
  // 与叠层保持一致；拿不到时回落到 WS ping 的 RTT。agent 侧按 rttMs 记录质量。
  double media_rtt_ms = 0.0;

#if CG_ENABLE_WEBRTC
  const bool webrtc = webrtc_active_.load();
#else
  constexpr bool webrtc = false;
#endif
  if (webrtc) {
#if CG_ENABLE_WEBRTC
    WebRtcStatsSnapshot snapshot;
    {
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      snapshot = webrtc_.Snapshot();
    }
    bytes = snapshot.bytes_received;
    lost = snapshot.packets_lost;
    jitter_ms = snapshot.jitter_ms;
    if (snapshot.valid && snapshot.rtt_ms > 0.0) media_rtt_ms = snapshot.rtt_ms;
    if (snapshot.valid) loss_percent = snapshot.fraction_lost * 100.0;
    packets_lost_.store(lost);
#endif
  } else if (udp_) {
    const UdpReceiver::Stats udp_stats = udp_->Snapshot();
    bytes = udp_stats.bytes;
    lost = udp_stats.fragments_lost;
    jitter_ms = udp_stats.jitter_ms;
    packets_lost_.store(lost);
  }

  const uint64_t received = frames_received_.load();
  if (seconds > 0.2) {
    measured_fps_ = static_cast<double>(frames_rendered_.load() - stats_last_rendered_) / seconds;
    measured_recv_fps_ = static_cast<double>(received - stats_last_received_) / seconds;
    if (bytes >= stats_last_bytes_) {
      bitrate_kbps = static_cast<double>(bytes - stats_last_bytes_) * 8.0 / 1000.0 / seconds;
    }
    measured_bitrate_kbps_ = bitrate_kbps;
  }
  stats_last_rendered_ = frames_rendered_.load();
  stats_last_received_ = received;
  stats_last_bytes_ = bytes;
  stats_last_lost_ = lost;
  stats_window_us_ = now_us;

  const double rtt_ms = media_rtt_ms > 0.0 ? media_rtt_ms : rtt_us_.load() / 1000.0;
  char buffer[640] = {};
  snprintf(buffer, sizeof(buffer),
           "{\"type\":\"stats\",\"side\":\"player\",\"fps\":%.1f,\"bitrateKbps\":%.1f,"
           "\"rttMs\":%.1f,\"jitterMs\":%.1f,\"packetsLost\":%llu,\"decodeMs\":%.2f,"
           "\"renderMs\":%.2f,\"queueMs\":%.2f,\"recvFps\":%.1f,\"droppedFrames\":%llu}",
           measured_fps_, measured_bitrate_kbps_, rtt_ms, jitter_ms,
           static_cast<unsigned long long>(lost), decode_us_.load() / 1000.0,
           render_us_.load() / 1000.0, queue_us_.load() / 1000.0, measured_recv_fps_,
           static_cast<unsigned long long>(frames_dropped_.load()));
  ws_.SendText(buffer);
  // 控制面心跳：WS stats 给 agent 看，HTTP 心跳给控制面计费/在线状态用，两者互不替代。
  if (heartbeat_.enabled()) {
    heartbeat_.SetMetrics(measured_fps_, measured_bitrate_kbps_, rtt_ms, loss_percent);
  }
}

void App::SendPing(int64_t now_ms) {
  last_ping_ms_.store(now_ms);
  char buffer[128] = {};
  snprintf(buffer, sizeof(buffer), "{\"type\":\"ping\",\"t\":%lld}",
           static_cast<long long>(now_ms));
  ws_.SendText(buffer);
}

void App::RequestKeyframe(const char* reason) {
#if CG_ENABLE_WEBRTC
  // WebRTC 模式下只有 ICE 已连通才发，避免 offer/answer 阶段就催 IDR。
  if (webrtc_active_.load() && !webrtc_connected_.load()) return;
#endif
  const int64_t now_us = NowUs();
  const int64_t last = last_keyframe_request_us_.load();
  if (now_us - last < 1000000) return;  // 1 秒节流
  last_keyframe_request_us_.store(now_us);
  if (!ws_connected_.load()) return;
  ws_.SendText("{\"type\":\"request-keyframe\"}");
  CG_LOG_WARN("请求关键帧：%s", reason != nullptr ? reason : "未说明");
}

void App::SetStatus(const std::string& status) {
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    status_ = status;
  }
  force_redraw_.store(true);
}

std::string App::StatusText() const {
  std::lock_guard<std::mutex> lock(stream_mutex_);
  return status_;
}

void App::SetDecoderName(const std::string& name) {
  std::lock_guard<std::mutex> lock(stream_mutex_);
  decoder_name_ = name;
}

std::string App::BuildTitle() const {
  std::string status;
  StreamInfo info;
  bool started = false;
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    status = status_;
    info = stream_info_;
    started = stream_started_;
  }
  char buffer[512] = {};
  if (started && info.width > 0) {
    snprintf(buffer, sizeof(buffer),
             "cg-player · %s · %s · %dx%d@%d · 解码 %.1fms · RTT %.0fms", config_.session.c_str(),
             status.c_str(), info.width, info.height, info.fps, decode_us_.load() / 1000.0,
             rtt_us_.load() / 1000.0);
  } else {
    snprintf(buffer, sizeof(buffer), "cg-player · %s · %s", config_.session.c_str(), status.c_str());
  }
  return std::string(buffer);
}

void App::UpdateTitle() {
  last_title_ms_ = NowMs();
  if (hwnd_ == nullptr) return;
  const std::wstring title = Utf8ToWide(BuildTitle());
  SetWindowTextW(hwnd_, title.c_str());
}

OverlayStats App::BuildOverlayStats() {
  OverlayStats stats;
  stats.session = config_.session;
  stats.transport = transport_name_;
  stats.webrtc = webrtc_active_.load();
  {
    std::lock_guard<std::mutex> lock(stream_mutex_);
    stats.connection = status_;
    stats.decoder = decoder_name_;
    if (stream_info_.width > 0) {
      char buffer[64] = {};
      snprintf(buffer, sizeof(buffer), "%dx%d@%d", stream_info_.width, stream_info_.height,
               stream_info_.fps);
      stats.resolution = buffer;
    }
  }

  stats.render_fps = measured_fps_;
  stats.recv_fps = measured_recv_fps_;
  stats.bitrate_kbps = measured_bitrate_kbps_;
  stats.rtt_ms = rtt_us_.load() / 1000.0;
  stats.decode_ms = decode_us_.load() / 1000.0;
  stats.queue_ms = queue_us_.load() / 1000.0;
  stats.agent_capture_ms = agent_capture_us_.load() / 1000.0;
  stats.agent_encode_ms = agent_encode_us_.load() / 1000.0;
  stats.dropped_frames = frames_dropped_.load();
  stats.lost_packets = packets_lost_.load();
  stats.mouse_captured = raw_input_.captured();

#if CG_ENABLE_WEBRTC
  if (webrtc_active_.load()) {
    WebRtcStatsSnapshot snapshot;
    {
      std::lock_guard<std::mutex> lock(webrtc_mutex_);
      snapshot = webrtc_.Snapshot();
    }
    if (snapshot.valid) {
      stats.jitter_ms = snapshot.jitter_ms;
      stats.lost_packets = snapshot.packets_lost;
      if (snapshot.rtt_ms > 0.0) stats.rtt_ms = snapshot.rtt_ms;
    }
  } else
#endif
  {
    if (udp_) {
      const UdpReceiver::Stats udp_stats = udp_->Snapshot();
      stats.jitter_ms = udp_stats.jitter_ms;
      stats.lost_packets = udp_stats.fragments_lost;
    }
  }

  const AudioPlayer::Stats audio_stats = audio_.Snapshot();
  if (audio_stats.running) {
    char buffer[192] = {};
    snprintf(buffer, sizeof(buffer), "%s（缓冲 %.0f ms）", audio_stats.format.c_str(),
             audio_stats.buffer_ms);
    stats.audio = buffer;
  } else if (config_.no_audio) {
    stats.audio = "已按 --no-audio 关闭";
  } else if (webrtc_active_.load()) {
    stats.audio = "WebRTC 内置音频（ADM 播放）";
  } else {
    stats.audio = "未启用";
  }
  return stats;
}

void App::ApplyPendingResize() {
  if (!pending_resize_) return;
  pending_resize_ = false;
  if (pending_width_ <= 0 || pending_height_ <= 0) return;
  overlay_.ResetTarget();
  std::string error;
  if (!renderer_.Resize(pending_width_, pending_height_, &error)) {
    CG_LOG_WARN("交换链重建失败：%s", error.c_str());
  }
  force_redraw_.store(true);
}

bool App::RecoverRenderer(const char* reason) {
  const char* text = reason != nullptr ? reason : "未说明";
  if (device_recover_count_ >= kMaxDeviceRecoveries) {
    SetStatus("D3D11 设备丢失，重建次数用尽，播放器退出");
    CG_LOG_ERROR("D3D11 设备丢失（%s）：已重建 %d 次仍未恢复，播放器退出", text,
                 device_recover_count_);
    return false;
  }
  ++device_recover_count_;

  // 叠层的 D2D render target AddRef 了旧交换链的后备缓冲：重建前必须先释放，
  // 否则旧缓冲释放不掉，新交换链 GetBuffer 会一直失败（表现为黑屏）。
  overlay_.ResetTarget();
  SetStatus("D3D11 设备丢失，正在重建…");
  CG_LOG_WARN("D3D11 设备丢失（%s）：尝试重建（第 %d 次）", text, device_recover_count_);

  std::string error;
  if (!renderer_.RecoverFromDeviceLost(&error)) {
    SetStatus("D3D11 设备丢失，渲染无法恢复，播放器退出");
    CG_LOG_ERROR("D3D11 设备丢失（%s）且重建失败：%s，播放器退出", text, error.c_str());
    return false;
  }
  SetStatus("D3D11 设备已重建，恢复渲染");
  CG_LOG_INFO("D3D11 设备/交换链已重建（%s），恢复渲染", text);
  force_redraw_.store(true);
  return true;
}

void App::ToggleFullscreen() {
  if (hwnd_ == nullptr) return;
  if (!fullscreen_) {
    saved_style_ = static_cast<LONG>(GetWindowLongPtrW(hwnd_, GWL_STYLE));
    saved_placement_.length = sizeof(saved_placement_);
    GetWindowPlacement(hwnd_, &saved_placement_);

    HMONITOR monitor = MonitorFromWindow(hwnd_, MONITOR_DEFAULTTONEAREST);
    MONITORINFO info{};
    info.cbSize = sizeof(info);
    GetMonitorInfoW(monitor, &info);

    SetWindowLongPtrW(hwnd_, GWL_STYLE, WS_POPUP | WS_VISIBLE);
    SetWindowPos(hwnd_, HWND_TOP, info.rcMonitor.left, info.rcMonitor.top,
                 info.rcMonitor.right - info.rcMonitor.left,
                 info.rcMonitor.bottom - info.rcMonitor.top,
                 SWP_FRAMECHANGED | SWP_SHOWWINDOW);
    fullscreen_ = true;
    CG_LOG_INFO("切换到全屏（无边框窗口）");
  } else {
    SetWindowLongPtrW(hwnd_, GWL_STYLE, saved_style_);
    SetWindowPlacement(hwnd_, &saved_placement_);
    SetWindowPos(hwnd_, nullptr, 0, 0, 0, 0,
                 SWP_FRAMECHANGED | SWP_NOMOVE | SWP_NOSIZE | SWP_SHOWWINDOW);
    fullscreen_ = false;
    CG_LOG_INFO("退出全屏");
  }
  force_redraw_.store(true);
}

void App::ToggleOverlay() {
  overlay_.Toggle();
  force_redraw_.store(true);
  CG_LOG_INFO("统计叠层：%s", overlay_.visible() ? "显示" : "隐藏");
}

void App::ToggleCapture() { raw_input_.ToggleCapture(); }

void App::OnFocusLost() {
  if (!window_focused_) return;
  window_focused_ = false;
  raw_input_.OnFocusLost();
}

void App::OnFocusGained() {
  if (window_focused_) return;
  window_focused_ = true;
  raw_input_.OnFocusGained();
}

void App::Quit() {
  if (quit_) return;
  quit_ = true;
  if (ws_.connected()) ws_.SendText("{\"type\":\"bye\",\"reason\":\"player 退出\"}");
  if (frame_event_ != nullptr) SetEvent(frame_event_);
  if (hwnd_ != nullptr) PostMessageW(hwnd_, WM_CLOSE, 0, 0);
}

LRESULT CALLBACK App::WndProcThunk(HWND hwnd, UINT message, WPARAM wparam, LPARAM lparam) {
  App* self = nullptr;
  if (message == WM_NCCREATE) {
    auto* create = reinterpret_cast<CREATESTRUCTW*>(lparam);
    self = static_cast<App*>(create->lpCreateParams);
    SetWindowLongPtrW(hwnd, GWLP_USERDATA, reinterpret_cast<LONG_PTR>(self));
  } else {
    self = reinterpret_cast<App*>(GetWindowLongPtrW(hwnd, GWLP_USERDATA));
  }
  if (self != nullptr) return self->WndProc(hwnd, message, wparam, lparam);
  return DefWindowProcW(hwnd, message, wparam, lparam);
}

LRESULT App::WndProc(HWND hwnd, UINT message, WPARAM wparam, LPARAM lparam) {
  switch (message) {
    case WM_SIZE: {
      if (wparam != SIZE_MINIMIZED) {
        pending_width_ = LOWORD(lparam);
        pending_height_ = HIWORD(lparam);
        if (pending_width_ > 0 && pending_height_ > 0) pending_resize_ = true;
      }
      return 0;
    }

    case WM_INPUT:
      raw_input_.HandleRawInput(lparam);
      return 0;

    case WM_MOUSEMOVE:
      raw_input_.HandleMouseMove(GET_X_LPARAM(lparam), GET_Y_LPARAM(lparam));
      return 0;

    case WM_SETFOCUS:
      OnFocusGained();
      break;

    case WM_KILLFOCUS:
      OnFocusLost();
      break;

    case WM_ACTIVATE:
      if (LOWORD(wparam) == WA_INACTIVE) {
        OnFocusLost();
      } else {
        OnFocusGained();
      }
      break;

    case WM_ACTIVATEAPP:
      if (wparam == FALSE) {
        OnFocusLost();
      } else {
        OnFocusGained();
      }
      break;

    case WM_SETCURSOR:
      if (LOWORD(lparam) == HTCLIENT && raw_input_.captured()) {
        SetCursor(nullptr);
        return TRUE;
      }
      break;

    case WM_KEYDOWN:
    case WM_SYSKEYDOWN: {
      const bool control = (GetKeyState(VK_CONTROL) & 0x8000) != 0;
      const bool shift = (GetKeyState(VK_SHIFT) & 0x8000) != 0;
      // lparam bit30 = 该键此前已按下：这是系统自动重复，不是新的按下沿。
      // F1/F9/F11 都是“切换”型热键，必须忽略重复，否则按住不放会连续翻转叠层/捕获/全屏
      // （全屏来回切换会伴随 Win32 窗口状态抖动，鼠标捕获反复 ShowCursor 还会导致光标计数错乱）。
      const bool repeat = (lparam & (1L << 30)) != 0;
      if (wparam == VK_F1) {
        if (!repeat) ToggleOverlay();
        return 0;
      }
      if (wparam == VK_F9) {
        if (!repeat) ToggleCapture();
        return 0;
      }
      if (wparam == VK_F11) {
        if (!repeat) ToggleFullscreen();
        return 0;
      }
      if (control && shift && (wparam == 'Q' || wparam == 'q')) {
        if (!repeat) Quit();
        return 0;
      }
      if (wparam == VK_ESCAPE) {
        // Esc 不拦截：Raw Input 已经把它发给远端。
        return 0;
      }
      break;
    }

    case WM_CLOSE:
      DestroyWindow(hwnd);
      return 0;

    case WM_DESTROY:
      PostQuitMessage(0);
      return 0;

    case WM_ERASEBKGND:
      return 1;

    case WM_PAINT: {
      PAINTSTRUCT paint{};
      BeginPaint(hwnd, &paint);
      EndPaint(hwnd, &paint);
      return 0;
    }

    default:
      break;
  }
  return DefWindowProcW(hwnd, message, wparam, lparam);
}

int App::Run() {
  int64_t last_draw_ms = 0;

  while (!quit_) {
    MSG message;
    while (PeekMessageW(&message, nullptr, 0, 0, PM_REMOVE)) {
      if (message.message == WM_QUIT) {
        quit_ = true;
        break;
      }
      TranslateMessage(&message);
      DispatchMessageW(&message);
    }
    if (quit_) break;
    if (hwnd_ == nullptr || IsIconic(hwnd_)) {
      Sleep(10);
      continue;
    }

    Tick();

    if (frame_event_ != nullptr) WaitForSingleObject(frame_event_, 8);

    DecodedFrame frame;
    const bool has_frame = TakeFrameForRender(&frame);
    const int64_t now_ms = NowMs();
    const bool redraw_requested = force_redraw_.exchange(false);
    if (!has_frame && !redraw_requested && now_ms - last_draw_ms < 200) continue;

    last_draw_ms = now_ms;
    const int64_t render_start_us = NowUs();
    std::string error;
    if (has_frame && frame.nv12) {
      if (!renderer_.DrawVideo(frame.nv12->data(), frame.width, frame.height, &error)) {
        if (now_ms - last_decode_log_ms_.load() > 1000) {
          last_decode_log_ms_.store(now_ms);
          CG_LOG_WARN("渲染失败：%s", error.c_str());
        }
      }
    } else {
      renderer_.ClearBlack();
    }

    overlay_.Render(renderer_.backbuffer_surface(), renderer_.width(), renderer_.height(),
                    BuildOverlayStats());
    const bool presented = renderer_.Present();
    render_us_.store(NowUs() - render_start_us);
    if (has_frame) frames_rendered_.fetch_add(1);
    if (!presented && renderer_.device_lost()) {
      // Present 只标记不重试：这里统一重建设备/交换链；失败或次数用尽才退出（不再死循环）。
      if (now_ms - last_device_recover_ms_ < 1000) continue;  // 每秒最多重建一次，避免每帧重建
      last_device_recover_ms_ = now_ms;
      if (RecoverRenderer("Present 失败")) {
        // 重建用的是旧窗口尺寸：把最近一次 WM_SIZE 记下的客户区尺寸重新应用一遍。
        pending_resize_ = pending_width_ > 0 && pending_height_ > 0;
      } else {
        quit_ = true;
      }
    }
  }

  Shutdown();
  return 0;
}

void App::Shutdown() {
  if (shutdown_done_) return;
  shutdown_done_ = true;

  CG_LOG_INFO("开始关闭播放端…");
  quit_ = true;
  decode_running_.store(false);
  raw_cv_.notify_all();
  if (decode_thread_.joinable()) decode_thread_.join();

  // 收尾：先释放远端仍按住的键/鼠标（kFocus up + 按键抬起），再发 bye。
  // 否则 Alt+F4/关窗口退出时远端可能停在“某个键一直按下”的状态，直到 agent 发现 WS 断开。
  if (ws_.connected()) {
    raw_input_.OnFocusLost();
    ws_.SendText("{\"type\":\"bye\",\"reason\":\"player 关闭\"}");
  }

  // 心跳线程用 WinHTTP，独立于 WS/媒体；先停它，避免 App 成员析构后回调仍在使用 this。
  heartbeat_.Stop();
  StopMedia();
  ws_.Stop();
  raw_input_.Shutdown();
  audio_.Stop();
  overlay_.Shutdown();
  renderer_.Shutdown();

  if (frame_event_ != nullptr) {
    CloseHandle(frame_event_);
    frame_event_ = nullptr;
  }
  if (hwnd_ != nullptr) {
    if (IsWindow(hwnd_)) DestroyWindow(hwnd_);
    hwnd_ = nullptr;
  }
  CG_LOG_INFO("播放端已退出");
}

}  // namespace cg
