#include "app.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <objbase.h>

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstring>

#include "transport/udp_transport.h"
#if defined(CG_ENABLE_WEBRTC) && CG_ENABLE_WEBRTC
#include "transport/webrtc_transport.h"
#endif
#include "util/log.h"
#include "util/win_util.h"
#include "wire.h"

namespace cg {
namespace {

constexpr size_t kFrameQueueDepth = 3;  // 有界帧队列：满则丢最旧并请求关键帧

std::string PercentEncode(const std::string& text) {
  static const char* kHex = "0123456789ABCDEF";
  std::string out;
  out.reserve(text.size());
  for (unsigned char c : text) {
    const bool unreserved = (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' ||
                            c == '_' || c == '.' || c == '~';
    if (unreserved) {
      out.push_back(static_cast<char>(c));
    } else {
      out.push_back('%');
      out.push_back(kHex[c >> 4]);
      out.push_back(kHex[c & 0x0F]);
    }
  }
  return out;
}

std::string BuildSignalingUrl(const std::string& base, const std::string& token) {
  if (token.empty()) return base;
  std::string url = base;
  url += (url.find('?') == std::string::npos) ? '?' : '&';
  url += "token=" + PercentEncode(token);
  return url;
}

std::string MaskToken(const std::string& token) {
  if (token.size() <= 12) return "***";
  return token.substr(0, 8) + "..." + token.substr(token.size() - 4);
}

}  // namespace

App::App(Config config)
    : config_(std::move(config)),
      metrics_(config_.fps),
      ws_(BuildSignalingUrl(config_.signaling_url, config_.token),
          net::WsCallbacks{[this]() { OnWsOpen(); },
                           [this](const std::string& text) { OnWsText(text); },
                           [this](const uint8_t* data, size_t len) { OnWsBinary(data, len); },
                           [this](const std::string& reason) { OnWsClosed(reason); }}),
      frame_queue_(kFrameQueueDepth) {
  input_.SetEnabled(config_.input);
  adaptive_.Configure(config_.width, config_.height, config_.fps, config_.bitrate_kbps);
}

App::~App() {
  StopMedia();
  if (transport_) {
    transport_->Stop();
    transport_.reset();
  }
  ws_.Stop();
}

std::unique_ptr<ITransport> App::CreateTransport() {
#if defined(CG_ENABLE_WEBRTC) && CG_ENABLE_WEBRTC
  if (config_.transport == TransportMode::kWebRtc) {
    auto transport = std::make_unique<WebRtcTransport>();
    transport->SetIceServers(ice_servers_);
    return transport;
  }
#endif
  return std::make_unique<UdpTransport>();
}

StreamDescriptor App::BuildDescriptor() const {
  StreamDescriptor descriptor;
  descriptor.video_codec = "h264";
  descriptor.video_profile = "high";
  descriptor.width = config_.width;
  descriptor.height = config_.height;
  descriptor.fps = config_.fps;
  descriptor.bitrate_kbps = config_.bitrate_kbps;
  descriptor.audio = config_.audio;
  descriptor.udp_port = config_.udp_port;
  return descriptor;
}

void App::SendJson(const std::string& text) {
  if (!ws_.SendText(text)) {
    CG_LOG_WARN("信令发送失败（连接已断开），消息: %.120s", text.c_str());
  }
}

void App::RequestQuit(const std::string& reason) {
  {
    std::lock_guard<std::mutex> lock(quit_mutex_);
    if (quit_) return;
    quit_ = true;
    quit_reason_ = reason;
  }
  quit_requested_.store(true);
  stop_.store(true);
  input_.ReleaseAll();
  frame_queue_.Clear();
  quit_cv_.notify_all();
  CG_LOG_INFO("请求退出: %s", reason.c_str());
}

int App::Run() {
  CG_LOG_INFO("连接信令: %s（session=%s token=%s transport=%s）", config_.signaling_url.c_str(),
              config_.session_id.c_str(), MaskToken(config_.token).c_str(),
              TransportModeName(config_.transport));
  ws_.Start();

  std::string reason;
  {
    std::unique_lock<std::mutex> lock(quit_mutex_);
    int64_t last_hint_ms = win::NowMs();
    while (!quit_) {
      quit_cv_.wait_for(lock, std::chrono::milliseconds(500));
      if (quit_) break;
      const int64_t now = win::NowMs();
      if (!media_started_.load() && now - last_hint_ms >= 15000) {
        last_hint_ms = now;
        CG_LOG_INFO("等待播放端（尚未收到 peer-joined / client-ready）…");
      }
      CheckHandshakeTimeouts(now);
    }
    reason = quit_reason_;
  }

  CG_LOG_INFO("开始退出：%s", reason.c_str());
  StopMedia();
  if (transport_) {
    transport_->Stop();
    transport_.reset();
  }
  ws_.Stop();
  CG_LOG_INFO("会话结束：发送 %llu 帧（关键帧 %llu）、约 %s、丢帧 %llu、输入失败 %llu",
              static_cast<unsigned long long>(metrics_.total_frames()),
              static_cast<unsigned long long>(metrics_.total_keyframes()),
              win::HumanBytes(metrics_.total_bytes()).c_str(),
              static_cast<unsigned long long>(metrics_.total_dropped()),
              static_cast<unsigned long long>(input_.failed_events()));
  return exit_code_;
}

void App::OnWsOpen() {
  json::Writer writer;
  writer.BeginObject()
      .Key("type").Str(kMsgHello)
      .Key("sessionId").Str(config_.session_id)
      .Key("role").Str(kRoleAgent)
      .Key("client").Str(std::string("cg-agent/") + kAgentVersion + " (windows)")
      .EndObject();
  SendJson(writer.str());
  CG_LOG_INFO("已发送 hello（session=%s role=agent）", config_.session_id.c_str());
}

void App::OnWsClosed(const std::string& reason) {
  CG_LOG_WARN("信令连接断开: %s", reason.c_str());
  RequestQuit("信令连接断开: " + reason);
}

void App::OnWsText(const std::string& text) {
  json::Value message;
  std::string error;
  if (!json::Value::Parse(text, &message, &error)) {
    CG_LOG_WARN("信令 JSON 解析失败: %s（原文前 200 字节: %.200s）", error.c_str(), text.c_str());
    return;
  }
  const std::string type = message.GetString("type");
  if (type == kMsgReady) {
    HandleReady(message);
  } else if (type == kMsgPeerJoined) {
    HandlePeerJoined(message);
  } else if (type == kMsgPeerLeft) {
    CG_LOG_WARN("对端离开: role=%s（释放输入、停止媒体、等待重新加入）", message.GetString("role").c_str());
    HandlePeerLeft();
  } else if (type == kMsgClientReady) {
    HandleClientReady(message);
  } else if (type == kMsgRequestKeyframe) {
    HandleRequestKeyframe();
  } else if (type == kMsgStats) {
    metrics_.OnPeerStatsJson(text);
    CG_LOG_DEBUG("player stats: %s", metrics_.PeerSummary().c_str());
  } else if (type == kMsgPing) {
    HandlePing(message);
  } else if (type == kMsgPong) {
    HandlePong(message);
  } else if (type == kMsgBye) {
    CG_LOG_INFO("收到 bye: %s", message.GetString("reason").c_str());
    RequestQuit("对端 bye");
  } else if (type == kMsgError) {
    CG_LOG_ERROR("信令错误: code=%s message=%s", message.GetString("code").c_str(),
                 message.GetString("message").c_str());
    RequestQuit("信令返回 error");
  } else if (type == kMsgAnswer) {
    // WebRTC：player 对 agent offer 的应答，交给传输层设置远端描述。
    if (transport_) {
      std::string err;
      transport_->OnRemoteAnswer(message.GetString("sdp"), &err);
      if (!err.empty()) {
        CG_LOG_WARN("处理 answer 失败: %s", err.c_str());
      } else {
        remote_answer_seen_.store(true);
        offer_wait_since_ms_.store(0);
        CG_LOG_INFO("已设置远端 answer");
      }
    }
  } else if (type == kMsgIce) {
    // WebRTC：player 的 trickle ICE；字段与 player 发送的扁平结构一致。
    if (transport_) {
      IceCandidateInfo candidate;
      candidate.candidate = message.GetString("candidate");
      candidate.sdp_mid = message.GetString("sdpMid");
      candidate.sdp_mline_index = static_cast<int>(message.GetInt("sdpMLineIndex", 0));
      if (!candidate.candidate.empty()) {
        std::string err;
        transport_->OnRemoteIce(candidate, &err);
        if (!err.empty()) {
          CG_LOG_WARN("处理远端 ICE 失败: %s", err.c_str());
        }
      }
    }
  } else if (type == kMsgOffer) {
    CG_LOG_WARN("收到 offer：当前设计由 agent 作为 offerer，忽略（若改为 player 发起需扩展）");
  } else {
    CG_LOG_WARN("未知信令消息类型: %s", type.c_str());
  }
}

void App::OnWsBinary(const uint8_t* data, size_t len) {
  if (!config_.input) return;
  const size_t applied = input_.Inject(data, len);
  if (applied == 0 && len > 0) {
    CG_LOG_DEBUG("收到输入帧（%zu 字节）但未注入任何事件", len);
  }
}

void App::HandleReady(const json::Value& message) {
  CG_LOG_INFO("收到 ready: session=%s role=%s peerCount=%lld", message.GetString("sessionId").c_str(),
              message.GetString("role").c_str(), static_cast<long long>(message.GetInt("peerCount", 0)));

  std::vector<IceServerConfig> servers;
  if (const json::Value* array = message.Find("iceServers"); array && array->IsArray()) {
    for (const json::Value& item : array->items()) {
      IceServerConfig server;
      if (const json::Value* urls = item.Find("urls")) {
        if (urls->IsArray()) {
          for (const json::Value& url : urls->items()) {
            if (url.IsString()) server.urls.push_back(url.AsString());
          }
        } else if (urls->IsString()) {
          server.urls.push_back(urls->AsString());
        }
      }
      server.username = item.GetString("username");
      server.credential = item.GetString("credential");
      if (!server.urls.empty()) servers.push_back(std::move(server));
    }
  }
  CG_LOG_INFO("ready 下发 ICE 服务器 %zu 组", servers.size());

  StartTransport(servers);
  // 信令只做房间内转发、不缓存消息：player 后入房时收不到这条 stream-info，
  // HandlePeerJoined 会在对端加入时补发（P0-1）。
  SendStreamInfo();

  // player 可能比 agent 先进房：此时收不到 peer-joined，需要按 peerCount 直接开始协商/等待 client-ready
  const int64_t peer_count = message.GetInt("peerCount", 0);
  const bool peer_present = peer_joined_pending_ || peer_count >= 2;
  peer_joined_pending_ = false;
  if (!peer_present) return;
  CG_LOG_INFO("ready 时对端已在房间（peerCount=%lld，transport=%s），主动进入会话",
              static_cast<long long>(peer_count), TransportModeName(config_.transport));
  OnPeerAvailable("ready", false, false);
}

void App::StartTransport(const std::vector<IceServerConfig>& ice_servers) {
  if (transport_started_.exchange(true)) return;
  ice_servers_ = ice_servers;

  transport_ = CreateTransport();
  if (!transport_) {
    CG_LOG_ERROR("创建传输对象失败");
    RequestQuit("创建传输失败");
    return;
  }

  TransportCallbacks callbacks;
  callbacks.on_local_offer = [this](const std::string& sdp) {
    // 每次真正发出 offer（首连或 ICE 重建后）都重置等待标记，超时告警以实际发出的 offer 为准。
    // peer-left 之后旧 PC 的迟到回调不应再武装告警。
    if (peer_session_active_.load()) {
      remote_answer_seen_.store(false);
      offer_wait_since_ms_.store(win::NowMs());
      last_handshake_warn_ms_.store(0);
    }
    json::Writer writer;
    writer.BeginObject().Key("type").Str(kMsgOffer).Key("sdp").Str(sdp).EndObject();
    if (!writer.ok()) {
      CG_LOG_ERROR("offer JSON 构建失败");
      return;
    }
    SendJson(writer.str());
  };
  callbacks.on_local_ice = [this](const IceCandidateInfo& candidate) {
    json::Writer writer;
    writer.BeginObject()
        .Key("type").Str(kMsgIce)
        .Key("candidate").Str(candidate.candidate)
        .Key("sdpMid").Str(candidate.sdp_mid)
        .Key("sdpMLineIndex").Int(candidate.sdp_mline_index)
        .EndObject();
    if (!writer.ok()) {
      CG_LOG_ERROR("ice JSON 构建失败");
      return;
    }
    SendJson(writer.str());
  };
  callbacks.on_input = [this](const uint8_t* data, size_t len) {
    if (config_.input) input_.Inject(data, len);
  };
  callbacks.on_closed = [this](const std::string& reason) { RequestQuit(reason); };

  std::string error;
  if (!transport_->Start(BuildDescriptor(), callbacks, &error)) {
    CG_LOG_ERROR("传输启动失败: %s", error.c_str());
    RequestQuit("传输启动失败");
    return;
  }
  CG_LOG_INFO("传输已就绪: %s", TransportModeName(config_.transport));
}

void App::SendStreamInfo() {
  const StreamDescriptor descriptor = BuildDescriptor();
  const uint16_t udp_port = transport_ ? transport_->local_udp_port() : 0;
  const bool zero_copy = config_.zero_copy && config_.transport == TransportMode::kWebRtc;

  json::Writer writer;
  writer.BeginObject()
      .Key("type").Str(kMsgStreamInfo)
      .Key("codec").Str(descriptor.video_codec)
      .Key("profile").Str(descriptor.video_profile)
      .Key("width").Int(descriptor.width)
      .Key("height").Int(descriptor.height)
      .Key("fps").Int(descriptor.fps)
      .Key("bitrateKbps").Int(descriptor.bitrate_kbps)
      .Key("gop").Int(descriptor.fps * 2)
      .Key("transport").Str(TransportModeName(config_.transport))
      // host：本端到信令的出口 IPv4。UDP 回退模式播放端据此往哪里发 client-ready/收流；
      // player 会优先用 stream-info.host，缺失时才回落到信令地址（多网卡下会选错）。
      .Key("host").Str(ws_.local_ip())
      .Key("udpPort").Int(udp_port)
      .Key("zeroCopy").Bool(zero_copy)
      .Key("encoder").Str("h264_nvenc")
      .Key("agentVersion").Str(kAgentVersion);
  // --no-audio：不建音频轨，这里如实下发 null（播放端据此不期待音频）。
  // WebRTC 模式播放端从 RTP 拿音轨，本段只用于叠层显示；UDP 回退才按这段启动 Opus 解码。
  if (descriptor.audio) {
    writer.Key("audio")
        .BeginObject()
        .Key("codec").Str(descriptor.audio_codec)
        .Key("sampleRate").Int(descriptor.audio_sample_rate)
        .Key("channels").Int(descriptor.audio_channels)
        .Key("bitrateKbps").Int(descriptor.audio_bitrate_kbps)
        .EndObject();
  } else {
    writer.Key("audio").Null();
  }
  writer.EndObject();
  if (!writer.ok()) {
    CG_LOG_WARN("stream-info JSON 构建失败");
  }
  SendJson(writer.str());
  CG_LOG_INFO("已发送 stream-info: %dx%d@%d %dkbps transport=%s udpPort=%u audio=%s", descriptor.width,
              descriptor.height, descriptor.fps, descriptor.bitrate_kbps, TransportModeName(config_.transport),
              static_cast<unsigned>(udp_port), descriptor.audio ? "on" : "off");
}

void App::HandleClientReady(const json::Value& message) {
  const std::string host = message.GetString("host");
  const int64_t port = message.GetInt("port", 0);
  CG_LOG_INFO("收到 client-ready: %s:%lld", host.c_str(), static_cast<long long>(port));

  peer_host_ = host;
  peer_port_ = (port > 0 && port <= 65535) ? static_cast<uint16_t>(port) : 0;
  peer_address_ready_ = !peer_host_.empty() && peer_port_ != 0;

  if (config_.transport != TransportMode::kUdp) {
    // WebRTC 模式下 player 正常不会发 client-ready；按“对端已就绪”幂等处理即可。
    OnPeerAvailable("client-ready", false, false);
    return;
  }
  if (!peer_address_ready_) {
    CG_LOG_ERROR("client-ready 缺少有效的 host/port，UDP 无法发送媒体");
    return;
  }
  if (!transport_started_.load()) {
    CG_LOG_WARN("client-ready 早于 ready（传输尚未创建），已记录地址，ready 后自动启动媒体");
    return;
  }
  OnPeerAvailable("client-ready", false, false);
}

void App::HandlePeerJoined(const json::Value& message) {
  CG_LOG_INFO("对端加入: role=%s", message.GetString("role").c_str());
  if (!transport_started_.load()) {
    // ready（含 ICE 配置）还没到：记下来，ready 处理后补发 stream-info 并发起协商。
    peer_joined_pending_ = true;
    CG_LOG_WARN("对端已加入，但传输尚未就绪（等待 ready 消息里的 ICE 配置）；ready 后补做");
    return;
  }
  OnPeerAvailable("peer-joined", true, true);
}

void App::HandlePeerLeft() {
  peer_session_active_.store(false);
  input_.ReleaseAll();
  udp_wait_since_ms_.store(0);
  offer_wait_since_ms_.store(0);
  remote_answer_seen_.store(false);
  last_handshake_warn_ms_.store(0);

  // 先停媒体线程（采集/发送/音频），再关闭传输层 PeerConnection，避免 PushAudio/PushFrame
  // 与重建/关闭并发访问轨道和视频源。
  StopMedia();

  if (config_.transport == TransportMode::kWebRtc) {
    // 关闭当前 PeerConnection 并复位 offer_created，等待下一次 peer-joined 重新协商；
    // 工厂/线程保留，避免每次断线都重建 WebRTC 线程（P0-2）。
    if (transport_) transport_->OnPeerLeft();
  } else {
    peer_host_.clear();
    peer_port_ = 0;
    peer_address_ready_ = false;
  }
}

void App::OnPeerAvailable(const char* trigger, bool resend_stream_info, bool peer_rejoined) {
  CG_LOG_INFO("进入会话（触发: %s，transport=%s）", trigger, TransportModeName(config_.transport));
  // 从“无对端”进入会话时清掉上一轮的等待标记；同一对端的重复事件不打断进行中的协商。
  const bool was_active = peer_session_active_.exchange(true);
  if (!was_active) {
    remote_answer_seen_.store(false);
    offer_wait_since_ms_.store(0);
    last_handshake_warn_ms_.store(0);
  }
  if (resend_stream_info) SendStreamInfo();

  if (config_.transport == TransportMode::kWebRtc) {
    if (transport_) {
      // 收到 peer-joined 说明**新连接**注册了。若上一轮会话还活着，说明同角色旧连接被顶替
      // 而 hub 不会给对端补 peer-left（hub.Unregister 身份不匹配直接返回），旧 PC 要等 ICE
      // 超时才失败（约 30s 黑屏）。这里主动关掉旧 PC，让下面的 OnPeerJoined 重建并发新 offer。
      if (was_active && peer_rejoined) {
        CG_LOG_WARN("对端重新入房（未收到 peer-left）：重建 PeerConnection 重新协商");
        transport_->OnPeerLeft();
      }
      transport_->OnPeerJoined();
    }
    // 等待起点由 on_local_offer 设置（transport 若已有进行中的 offer 则不会重复发）。
    // Run 循环据 offer_wait_since_ms_ 在 10s 后告警，避免静默互等。
    StartMedia();
    return;
  }

  // UDP：player 收到 stream-info 后才发 client-ready 告知端口；这里记录等待起点。
  udp_wait_since_ms_.store(win::NowMs());
  last_handshake_warn_ms_.store(0);
  if (!peer_address_ready_) {
    CG_LOG_INFO("UDP 模式等待 player 的 client-ready（UDP 端口）");
    return;
  }
  if (!transport_) return;
  std::string error;
  if (!transport_->SetPeerAddress(peer_host_, peer_port_, &error)) {
    CG_LOG_ERROR("设置播放端 UDP 地址失败: %s", error.c_str());
    return;
  }
  udp_wait_since_ms_.store(0);
  StartMedia();
}

void App::CheckHandshakeTimeouts(int64_t now_ms) {
  if (quit_requested_.load()) return;
  if (!peer_session_active_.load()) return;

  const bool webrtc = config_.transport == TransportMode::kWebRtc;
  int64_t since_ms = 0;
  if (webrtc) {
    if (remote_answer_seen_.load()) return;
    since_ms = offer_wait_since_ms_.load();
  } else {
    if (media_started_.load()) return;
    since_ms = udp_wait_since_ms_.load();
  }
  if (since_ms <= 0 || now_ms - since_ms < 10000) return;

  const int64_t last_warn = last_handshake_warn_ms_.load();
  if (last_warn != 0 && now_ms - last_warn < 10000) return;
  last_handshake_warn_ms_.store(now_ms);

  const long long waited_s = static_cast<long long>((now_ms - since_ms) / 1000);
  if (webrtc) {
    CG_LOG_WARN("已发送 offer，%lld 秒仍未收到 answer：player 可能未入房/未启用 WebRTC，或信令未转发（不静默等待）",
                waited_s);
  } else {
    CG_LOG_WARN(
        "已发送 stream-info，%lld 秒仍未收到 client-ready：player 可能没收到 stream-info，或 UDP 端口被拦截（不静默等待）",
        waited_s);
  }
}

void App::HandleRequestKeyframe() {
  CG_LOG_INFO("收到关键帧请求，下一次编码强制 IDR");
  if (transport_) transport_->ForceKeyframe();
}

void App::HandlePing(const json::Value& message) {
  json::Writer writer;
  writer.BeginObject()
      .Key("type").Str(kMsgPong)
      .Key("t").Int(message.GetInt("t", win::WallMs()))
      .EndObject();
  SendJson(writer.str());
}

void App::HandlePong(const json::Value& message) {
  const int64_t sent_ms = message.GetInt("t", 0);
  if (sent_ms <= 0) return;
  const double rtt = static_cast<double>(win::WallMs() - sent_ms);
  metrics_.OnRttMs(rtt);
  CG_LOG_DEBUG("WS RTT: %.1f ms", rtt);
}

void App::StartMedia() {
  std::lock_guard<std::mutex> lock(media_mutex_);
  if (!transport_started_.load() || quit_requested_.load()) return;
  // peer-left 之后重新入房需要再次启动：StopMedia 会把 stop_ 置 true，这里复位。
  // 退出语义由 quit_requested_ 判定，避免 RequestQuit 与 StartMedia 竞争时把 stop_ 又翻回 false。
  stop_.store(false);
  if (quit_requested_.load()) {
    stop_.store(true);
    return;
  }
  if (media_started_.exchange(true)) return;

  capture_thread_ = std::thread(&App::CaptureLoop, this);
  send_thread_ = std::thread(&App::SendLoop, this);
  // 音频线程只服务 UDP 回退（WASAPI 回环 → Opus → UDP）。
  // WebRTC 模式由 libwebrtc 内置 ADM 采集系统“默认录音设备”，Opus 也在 WebRTC 内部编码；
  // agent 若再抓一路回环，既白占设备、PCM 也送不进 RTP（audit §0-7）。
  const bool udp_audio = config_.audio && config_.transport == TransportMode::kUdp;
  if (udp_audio) {
    audio_thread_ = std::thread(&App::AudioLoop, this);
  } else if (config_.audio) {
    CG_LOG_INFO("WebRTC 模式音频由内置 ADM 采集默认录音设备，不启动 WASAPI 回环/Opus 线程");
  }
  stats_thread_ = std::thread(&App::StatsLoop, this);
  CG_LOG_INFO("媒体管线已启动（采集/发送%s/统计线程）", udp_audio ? "/音频" : "");
}

void App::StopMedia() {
  std::lock_guard<std::mutex> lock(media_mutex_);
  if (!media_started_.exchange(false)) return;
  stop_.store(true);
  frame_queue_.Clear();
  if (capture_thread_.joinable()) capture_thread_.join();
  if (send_thread_.joinable()) send_thread_.join();
  if (audio_thread_.joinable()) audio_thread_.join();
  if (stats_thread_.joinable()) stats_thread_.join();
  CG_LOG_INFO("媒体管线已停止");
}

void App::CaptureLoop() {
  const HRESULT com_result = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  const bool com_ok = SUCCEEDED(com_result);

  const bool use_gpu = config_.zero_copy && config_.transport == TransportMode::kWebRtc;
  if (use_gpu) {
    CG_LOG_WARN(
        "启用零拷贝（实验特性）：采集 Blt 与回读已用同一把 D3D11 立即上下文锁串行化，但编码积压时环形纹理仍可能被覆盖；"
        "联调请优先 --no-zero-copy");
  }
  std::string error;
  if (!capture_.Init(config_.width, config_.height, config_.fps, use_gpu, config_.cursor, &error)) {
    CG_LOG_ERROR("采集初始化失败: %s", error.c_str());
    RequestQuit("采集初始化失败");
    if (com_ok) CoUninitialize();
    return;
  }
  CG_LOG_INFO("采集就绪: %s 源 %dx%d -> %dx%d（%s）", capture_.output_name().c_str(), capture_.src_width(),
              capture_.src_height(), config_.width, config_.height,
              capture_.gpu_path() ? "全显卡 NV12" : "CPU NV12");

  const int frame_interval_ms = 1000 / std::max(1, config_.fps_limit);
  int64_t last_push_ms = 0;

  while (!stop_.load()) {
    const int64_t elapsed_ms = win::NowMs() - last_push_ms;
    int timeout_ms = 100;
    if (frame_interval_ms > 0 && elapsed_ms < frame_interval_ms) {
      timeout_ms = static_cast<int>(std::min<int64_t>(100, std::max<int64_t>(1, frame_interval_ms - elapsed_ms)));
    }

    CapturedFrame frame;
    if (!capture_.Acquire(timeout_ms, &frame, &error)) {
      if (!error.empty()) {
        CG_LOG_WARN("采集失败: %s", error.c_str());
        error.clear();
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
      }
      continue;
    }

    const int64_t now_ms = win::NowMs();
    if (now_ms - last_push_ms < frame_interval_ms) {
      // --fps-limit 降档：本帧直接丢弃（纹理要归还引用）
      if (frame.texture) ReleaseTexture(frame.texture);
      continue;
    }
    last_push_ms = now_ms;

    frame.enqueue_us = win::NowUs();
    metrics_.OnCapture(frame.capture_us);

    if (frame_queue_.Push(std::move(frame))) {
      metrics_.OnFrameDropped();
      CG_LOG_WARN("帧队列已满（深度 %zu），丢弃最旧帧并请求关键帧", kFrameQueueDepth);
      if (transport_) transport_->ForceKeyframe();
    }
    metrics_.OnQueueDepth(frame_queue_.size());
  }

  capture_.Shutdown();
  if (com_ok) CoUninitialize();
  CG_LOG_INFO("采集线程退出");
}

void App::SendLoop() {
  while (!stop_.load()) {
    CapturedFrame frame;
    if (!frame_queue_.Pop(&frame, 100)) continue;

    metrics_.OnQueueWait(win::NowUs() - frame.enqueue_us);

    if (transport_) {
      std::string error;
      if (!transport_->PushFrame(frame, &error) && !error.empty()) {
        CG_LOG_WARN("发送帧失败: %s", error.c_str());
      }
    }

    if (frame.texture) {
      ReleaseTexture(frame.texture);
      frame.texture = nullptr;
    }
    if (!frame.nv12.empty()) frame_queue_.Recycle(std::move(frame.nv12));
  }
  CG_LOG_INFO("发送线程退出");
}

void App::AudioLoop() {
  // 防御：WebRTC 模式的音频走内置 ADM，本线程不启动（见 StartMedia）。
  if (config_.transport != TransportMode::kUdp) {
    CG_LOG_WARN("音频线程仅用于 UDP 回退，WebRTC 模式不应启动（已忽略）");
    return;
  }
  const HRESULT com_result = CoInitializeEx(nullptr, COINIT_MULTITHREADED);
  const bool com_ok = SUCCEEDED(com_result);

  std::string error;
  bool opened = audio_.Open(&error);
  if (!opened) {
    CG_LOG_WARN("音频回环打开失败（本次会话静音，稍后重试）: %s", error.c_str());
  }
  int64_t next_retry_ms = opened ? 0 : win::NowMs() + 3000;

  while (!stop_.load()) {
    if (!audio_.IsOpen()) {
      if (win::NowMs() < next_retry_ms) {
        std::this_thread::sleep_for(std::chrono::milliseconds(100));
        continue;
      }
      std::string reopen_error;
      if (!audio_.Open(&reopen_error)) {
        CG_LOG_WARN("重试打开音频回环失败: %s（3 秒后再试）", reopen_error.c_str());
        next_retry_ms = win::NowMs() + 3000;
        std::this_thread::sleep_for(std::chrono::milliseconds(200));
        continue;
      }
      CG_LOG_INFO("音频回环已恢复");
    }

    std::string pump_error;
    const bool got = audio_.Pump(
        50,
        // 只把 PCM 交给传输层；音频码率由 TransportStats.audio_kbps 上报（PCM 字节数不是码率）
        [this](const int16_t* pcm, int frames) {
          if (transport_) transport_->PushAudio(pcm, frames);
        },
        &pump_error);
    (void)got;

    if (!pump_error.empty()) {
      CG_LOG_WARN("音频采集异常: %s（重建设备）", pump_error.c_str());
      audio_.Close();
      next_retry_ms = win::NowMs() + 1000;
    }
  }

  audio_.Close();
  if (com_ok) CoUninitialize();
  CG_LOG_INFO("音频线程退出");
}

void App::StatsLoop() {
  int64_t last_stats_ms = win::NowMs();
  int64_t last_ping_ms = last_stats_ms;
  int64_t last_peer_log_ms = last_stats_ms;

  while (!stop_.load()) {
    std::this_thread::sleep_for(std::chrono::milliseconds(100));
    const int64_t now = win::NowMs();

    if (now - last_ping_ms >= 3000) {
      last_ping_ms = now;
      json::Writer writer;
      writer.BeginObject().Key("type").Str(kMsgPing).Key("t").Int(win::WallMs()).EndObject();
      SendJson(writer.str());
    }

    if (now - last_peer_log_ms >= 5000) {
      last_peer_log_ms = now;
      const std::string summary = metrics_.PeerSummary();
      if (!summary.empty()) CG_LOG_DEBUG("%s", summary.c_str());
    }

    if (now - last_stats_ms < 1000) continue;
    last_stats_ms = now;

    if (transport_) {
      const TransportStats stats = transport_->stats();
      metrics_.OnTransportStats(stats.fps, stats.encode_ms, stats.bitrate_kbps, stats.audio_kbps,
                                stats.frames_sent, stats.bytes_sent, stats.keyframes);
    }
    const std::string stats_json = metrics_.BuildStatsJson(now);
    if (!stats_json.empty()) SendJson(stats_json);
  }
  CG_LOG_INFO("统计线程退出");
}

}  // namespace cg
