#include "transport/webrtc_transport.h"

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdlib>
#include <cstring>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

#include "api/audio_codecs/builtin_audio_decoder_factory.h"
#include "api/audio_codecs/builtin_audio_encoder_factory.h"
#include "api/create_peerconnection_factory.h"
#include "api/data_buffer.h"
#include "api/data_channel_interface.h"
#include "api/jsep.h"
#include "api/make_ref_counted.h"
#include "api/media_stream_interface.h"
#include "api/media_types.h"
#include "api/peer_connection_interface.h"
#include "api/rtc_error.h"
#include "api/rtp_parameters.h"
#include "api/rtp_receiver_interface.h"
#include "api/rtp_sender_interface.h"
#include "api/rtp_transceiver_interface.h"
#include "api/scoped_refptr.h"
#include "api/video/rotation.h"
#include "api/video/video_frame.h"
#include "api/video/video_source_interface.h"
#include "api/video_codecs/builtin_video_decoder_factory.h"
#include "pc/mediastreamtrack.h"
#include "pc/video_track_source.h"
#include "rtc_base/location.h"
#include "rtc_base/thread.h"

#include "transport/d3d11_video_frame_buffer.h"
#include "transport/offer_sdp_check.h"
#include "transport/webrtc_encoder.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

// ---------------------------------------------------------------- 视频源

// 自定义视频源：把采集帧直接推进 WebRTC 管线（OnFrame 来自 AdaptedVideoTrackSource）
class CapturedVideoSource : public webrtc::VideoTrackSource {
 public:
  static rtc::scoped_refptr<CapturedVideoSource> Create() { return rtc::make_ref_counted<CapturedVideoSource>(); }

  void PushFrame(const webrtc::VideoFrame& frame) { OnFrame(frame); }

  CapturedVideoSource() : webrtc::VideoTrackSource(/*remote=*/false) {
    // 自定义视频源的初始状态是 kInitializing，必须显式置为 kLive；
    // 否则 VideoTrack/VideoStreamEncoder 会认为源还没准备好，推帧不生效（黑屏）。
    SetState(webrtc::MediaSourceInterface::kLive);
  }
};

// ---------------------------------------------------------------- 音频

// 外部 PCM 音频源：只维护 observer（AudioTrack 用来感知状态）
class PcmAudioSource : public webrtc::AudioSourceInterface {
 public:
  static rtc::scoped_refptr<PcmAudioSource> Create() { return rtc::make_ref_counted<PcmAudioSource>(); }

  void RegisterObserver(ObserverInterface* observer) override {
    if (!observer) return;
    std::lock_guard<std::mutex> lock(mutex_);
    if (std::find(observers_.begin(), observers_.end(), observer) == observers_.end()) {
      observers_.push_back(observer);
    }
    observer->OnChanged();
  }

  void UnregisterObserver(ObserverInterface* observer) override {
    std::lock_guard<std::mutex> lock(mutex_);
    observers_.erase(std::remove(observers_.begin(), observers_.end(), observer), observers_.end());
  }

  SourceState state() const override { return MediaSourceInterface::kLive; }
  bool remote() const override { return false; }

  PcmAudioSource() = default;

 private:
  std::mutex mutex_;
  std::vector<ObserverInterface*> observers_;
};

// 外部 PCM 音频轨道：收集 sink（WebRTC 的 AudioRtpSender 会注册进来），
// 由 WASAPI 线程调用 PushPcm 直接把 48kHz/2ch/16bit 交给 WebRTC 的 Opus 编码。
class ExternalAudioTrack : public webrtc::MediaStreamTrack<webrtc::AudioTrackInterface> {
 public:
  static rtc::scoped_refptr<ExternalAudioTrack> Create(const std::string& id,
                                                       rtc::scoped_refptr<webrtc::AudioSourceInterface> source) {
    return rtc::make_ref_counted<ExternalAudioTrack>(id, std::move(source));
  }

  ExternalAudioTrack(const std::string& id, rtc::scoped_refptr<webrtc::AudioSourceInterface> source)
      : webrtc::MediaStreamTrack<webrtc::AudioTrackInterface>(id), source_(std::move(source)) {}

  std::string kind() const override { return webrtc::MediaStreamTrackInterface::kAudioKind; }
  webrtc::AudioSourceInterface* GetSource() const override { return source_.get(); }

  void AddSink(webrtc::AudioTrackSinkInterface* sink) override {
    if (!sink) return;
    std::lock_guard<std::mutex> lock(mutex_);
    if (std::find(sinks_.begin(), sinks_.end(), sink) == sinks_.end()) sinks_.push_back(sink);
    sink_count_.store(sinks_.size());
  }

  void RemoveSink(webrtc::AudioTrackSinkInterface* sink) override {
    std::lock_guard<std::mutex> lock(mutex_);
    sinks_.erase(std::remove(sinks_.begin(), sinks_.end(), sink), sinks_.end());
    sink_count_.store(sinks_.size());
  }

  void PushPcm(const int16_t* pcm, int frames) {
    std::lock_guard<std::mutex> lock(mutex_);
    for (webrtc::AudioTrackSinkInterface* sink : sinks_) {
      if (sink) sink->OnData(pcm, 16, 48000, 2, static_cast<size_t>(frames));
    }
  }

  size_t sink_count() const { return sink_count_.load(); }

 private:
  rtc::scoped_refptr<webrtc::AudioSourceInterface> source_;
  std::mutex mutex_;
  std::vector<webrtc::AudioTrackSinkInterface*> sinks_;
  std::atomic<size_t> sink_count_{0};
};

// ---------------------------------------------------------------- SDP observers

class SdpCreateObserver : public webrtc::CreateSessionDescriptionObserver {
 public:
  using Success = std::function<void(webrtc::SessionDescriptionInterface*)>;
  using Failure = std::function<void(webrtc::RTCError)>;

  SdpCreateObserver(Success success, Failure failure) : success_(std::move(success)), failure_(std::move(failure)) {}

  void OnSuccess(webrtc::SessionDescriptionInterface* desc) override {
    if (success_) {
      success_(desc);
    } else {
      delete desc;
    }
  }
  void OnFailure(webrtc::RTCError error) override {
    if (failure_) failure_(error);
  }

 private:
  ~SdpCreateObserver() override = default;
  Success success_;
  Failure failure_;
};

class SetSdpObserver : public webrtc::SetSessionDescriptionObserver {
 public:
  static rtc::scoped_refptr<SetSdpObserver> Create(std::function<void()> on_success,
                                                   std::function<void(const std::string&)> on_failure) {
    return rtc::make_ref_counted<SetSdpObserver>(std::move(on_success), std::move(on_failure));
  }

  SetSdpObserver(std::function<void()> on_success, std::function<void(const std::string&)> on_failure)
      : on_success_(std::move(on_success)), on_failure_(std::move(on_failure)) {}

  void OnSuccess() override {
    if (on_success_) on_success_();
  }
  void OnFailure(webrtc::RTCError error) override {
    if (on_failure_) on_failure_(std::string("SetSessionDescription 失败: ") + error.message());
  }

 private:
  ~SetSdpObserver() override = default;
  std::function<void()> on_success_;
  std::function<void(const std::string&)> on_failure_;
};

// ---------------------------------------------------------------- DataChannel

class InputChannelObserver : public webrtc::DataChannelObserver {
 public:
  explicit InputChannelObserver(std::function<void(const uint8_t*, size_t)> on_input)
      : on_input_(std::move(on_input)) {}

  void OnStateChange() override {}
  void OnMessage(const webrtc::DataBuffer& buffer) override {
    if (on_input_ && buffer.data.size() > 0) on_input_(buffer.data.data(), buffer.data.size());
  }
  void OnBufferedAmountChange(uint64_t) override {}

 private:
  std::function<void(const uint8_t*, size_t)> on_input_;
};

// ---------------------------------------------------------------- PeerConnection observer

class PeerObserver : public webrtc::PeerConnectionObserver {
 public:
  PeerObserver(std::function<void(const IceCandidateInfo&)> on_ice,
               std::function<void(webrtc::PeerConnectionInterface::IceConnectionState)> on_state)
      : on_ice_(std::move(on_ice)), on_state_(std::move(on_state)) {}

  void OnSignalingChange(webrtc::PeerConnectionInterface::SignalingState) override {}

  void OnIceConnectionChange(webrtc::PeerConnectionInterface::IceConnectionState state) override {
    if (on_state_) on_state_(state);
  }

  void OnIceGatheringChange(webrtc::PeerConnectionInterface::IceGatheringState) override {}

  void OnIceCandidate(const webrtc::IceCandidateInterface* candidate) override {
    if (!candidate || !on_ice_) return;
    IceCandidateInfo info;
    info.candidate = candidate->candidate();
    info.sdp_mid = candidate->sdp_mid();
    info.sdp_mline_index = candidate->sdp_mline_index();
    on_ice_(info);
  }

  void OnDataChannel(rtc::scoped_refptr<webrtc::DataChannelInterface>) override {}

  void OnRenegotiationNeeded() override {}

  void OnAddTrack(rtc::scoped_refptr<webrtc::RtpReceiverInterface>,
                  const std::vector<rtc::scoped_refptr<webrtc::MediaStreamInterface>>&) override {}

  void OnTrack(rtc::scoped_refptr<webrtc::RtpTransceiverInterface>) override {}

 private:
  std::function<void(const IceCandidateInfo&)> on_ice_;
  std::function<void(webrtc::PeerConnectionInterface::IceConnectionState)> on_state_;
};

}  // namespace

struct WebRtcTransport::Impl {
  // ICE failed 后最多重建 PeerConnection 的次数（退避 1s / 2s / 4s）
  static constexpr int kMaxIceRebuilds = 3;

  StreamDescriptor descriptor;
  TransportCallbacks callbacks;
  std::vector<IceServerConfig> ice_servers;

  bool started = false;
  bool threads_started = false;
  std::atomic<bool> closed{false};

  // 以下会话状态只在 WebRTC signaling 线程上读写（Teardown 通过 signaling_mutex 串行化）。
  bool offer_created = false;  // 是否已为当前会话发过 offer（peer-left/重建时复位）
  int pc_generation = 0;       // PeerConnection 世代号，用于丢弃过期的 ICE 重建任务

  // 串行化“对 signaling 线程的 Post/Invoke”与 Teardown：
  // 避免 answer/ice 恰好在 Teardown 之后到达时，把任务投给已停止的线程并永久等待（P1-3）。
  std::mutex signaling_mutex;

  // ICE 失败重建：独立线程做指数退避等待（libwebrtc 各 milestone 的 PostDelayedTask 签名不一致）
  std::thread ice_retry_thread;
  std::atomic<int> ice_retry_count{0};
  std::atomic<bool> ice_retry_running{false};

  std::unique_ptr<rtc::Thread> network_thread;
  std::unique_ptr<rtc::Thread> worker_thread;
  std::unique_ptr<rtc::Thread> signaling_thread;

  rtc::scoped_refptr<webrtc::PeerConnectionFactoryInterface> factory;
  rtc::scoped_refptr<webrtc::PeerConnectionInterface> pc;
  rtc::scoped_refptr<webrtc::RtpSenderInterface> video_sender;
  rtc::scoped_refptr<CapturedVideoSource> video_source;
  rtc::scoped_refptr<webrtc::VideoTrackInterface> video_track;
  rtc::scoped_refptr<PcmAudioSource> audio_source;
  rtc::scoped_refptr<ExternalAudioTrack> audio_track;
  rtc::scoped_refptr<webrtc::DataChannelInterface> input_channel;
  rtc::scoped_refptr<webrtc::DataChannelInterface> input_fast_channel;

  std::unique_ptr<InputChannelObserver> input_observer;
  std::unique_ptr<InputChannelObserver> input_fast_observer;
  std::unique_ptr<PeerObserver> peer_observer;

  std::shared_ptr<EncoderCounters> counters = std::make_shared<EncoderCounters>();
  std::shared_ptr<EncoderRegistry> registry = std::make_shared<EncoderRegistry>();

  // 保护发送/音频线程会读取的源与轨道指针：ICE 重建会在 signaling 线程替换 audio_track，
  // 而音频线程同时在 PushPcm，必须用锁复制一份引用后再使用（避免 scoped_refptr 竞争）。
  mutable std::mutex track_mutex;

  mutable std::mutex mutex;
  int64_t window_start_ms = 0;
  uint64_t last_frames = 0;
  uint64_t last_bytes = 0;
  uint64_t last_encode_us = 0;
  uint64_t last_samples = 0;
  bool warned_no_audio_sink = false;

  // 在 signaling 线程同步/异步执行任务；线程未运行或传输已关闭时返回 false。
  bool InvokeOnSignalingThread(std::function<void()> task);
  bool PostOnSignalingThread(std::function<void()> task);
  void ClosePeerConnectionOnSignalingThread();
  void CreatePeerConnectionOnSignalingThread(bool* ok, std::string* error);
  void ApplySenderParametersOnSignalingThread();
  void CreateOfferOnSignalingThread();
  void PrepareOfferOnSignalingThread();
  void RebuildPeerConnectionOnSignalingThread(const char* reason);
  void ScheduleIceRebuildOnSignalingThread();
  void JoinIceRetryThread();
  void PublishIceState(webrtc::PeerConnectionInterface::IceConnectionState state);
  void Teardown();
};

bool WebRtcTransport::Impl::InvokeOnSignalingThread(std::function<void()> task) {
  std::lock_guard<std::mutex> lock(signaling_mutex);
  if (closed.load() || !threads_started || !signaling_thread || !signaling_thread->IsRunning()) return false;
  if (signaling_thread->IsCurrent()) {
    task();
    return true;
  }
  // 用 lambda 包一层：不同 milestone 的 Invoke 形参可能是 std::function 或右值 AnyInvocable。
  signaling_thread->Invoke<void>(RTC_FROM_HERE, [task = std::move(task)]() { task(); });
  return true;
}

bool WebRtcTransport::Impl::PostOnSignalingThread(std::function<void()> task) {
  std::lock_guard<std::mutex> lock(signaling_mutex);
  if (closed.load() || !threads_started || !signaling_thread || !signaling_thread->IsRunning()) return false;
  signaling_thread->PostTask(RTC_FROM_HERE, [task = std::move(task)]() { task(); });
  return true;
}

// 关闭当前 PeerConnection 并复位会话状态；调用方必须已持有 signaling_mutex 且运行在 signaling 线程。
void WebRtcTransport::Impl::ClosePeerConnectionOnSignalingThread() {
  if (input_channel) {
    input_channel->UnregisterObserver();
    input_channel->Close();
    input_channel = nullptr;
  }
  if (input_fast_channel) {
    input_fast_channel->UnregisterObserver();
    input_fast_channel->Close();
    input_fast_channel = nullptr;
  }
  video_sender = nullptr;
  if (video_track) video_track->set_enabled(false);
  video_track = nullptr;
  {
    std::lock_guard<std::mutex> track_lock(track_mutex);
    if (audio_track) audio_track->set_enabled(false);
    audio_track = nullptr;
  }
  if (pc) pc->Close();
  pc = nullptr;
  input_observer.reset();
  input_fast_observer.reset();
  peer_observer.reset();
  offer_created = false;
  ++pc_generation;
}

void WebRtcTransport::Impl::CreatePeerConnectionOnSignalingThread(bool* ok, std::string* error) {
  // 轨道在 signaling 线程创建，避免工厂内部的线程断言
  video_track = factory->CreateVideoTrack("cg-video", video_source);
  if (!video_track) {
    *error = "创建视频轨道失败";
    return;
  }
  {
    std::lock_guard<std::mutex> track_lock(track_mutex);
    audio_track = ExternalAudioTrack::Create("cg-audio", audio_source);
  }

  webrtc::PeerConnectionInterface::RTCConfiguration config;
  config.sdp_semantics = webrtc::SdpSemantics::kUnifiedPlan;
  config.continual_gathering_policy = webrtc::PeerConnectionInterface::GATHER_CONTINUALLY;
  config.type = webrtc::PeerConnectionInterface::IceTransportsType::kAll;
  for (const IceServerConfig& server : ice_servers) {
    webrtc::PeerConnectionInterface::IceServer ice;
    ice.urls = server.urls;
    ice.username = server.username;
    ice.password = server.credential;
    config.servers.push_back(std::move(ice));
  }
  CG_LOG_INFO("WebRTC 配置: ICE 服务器 %zu 组，SDP 语义 unified-plan", config.servers.size());

  peer_observer = std::make_unique<PeerObserver>(
      [this](const IceCandidateInfo& info) {
        if (callbacks.on_local_ice) callbacks.on_local_ice(info);
      },
      [this](webrtc::PeerConnectionInterface::IceConnectionState state) { PublishIceState(state); });

  webrtc::PeerConnectionDependencies dependencies(peer_observer.get());
  auto result = factory->CreatePeerConnectionOrError(config, std::move(dependencies));
  if (!result.ok()) {
    *error = std::string("创建 PeerConnection 失败: ") + result.error().message();
    return;
  }
  pc = result.value();
  if (!pc) {
    *error = "CreatePeerConnectionOrError 返回空指针";
    return;
  }

  webrtc::RtpTransceiverInit init;
  init.direction = webrtc::RtpTransceiverDirection::kSendOnly;
  auto video_result = pc->AddTrack(video_track, {"cg-stream"}, init);
  if (!video_result.ok()) {
    *error = std::string("添加视频轨道失败: ") + video_result.error().message();
    return;
  }
  video_sender = video_result.value();
  if (descriptor.audio) {
    auto audio_result = pc->AddTrack(audio_track, {"cg-stream"}, init);
    if (!audio_result.ok()) {
      CG_LOG_WARN("添加音频轨道失败（将无声音）: %s", audio_result.error().message().c_str());
    }
  }

  // input：可靠有序，传按键/滚轮等必须送达的事件
  webrtc::DataChannelInit reliable;
  reliable.protocol = "cg-input-v1";
  auto reliable_result = pc->CreateDataChannelOrError("input", &reliable);
  if (!reliable_result.ok()) {
    *error = std::string("创建 DataChannel(input) 失败: ") + reliable_result.error().message();
    return;
  }
  input_channel = reliable_result.value();
  input_observer = std::make_unique<InputChannelObserver>([this](const uint8_t* data, size_t len) {
    if (callbacks.on_input) callbacks.on_input(data, len);
  });
  input_channel->RegisterObserver(input_observer.get());

  // input-fast：不可靠无序，传鼠标移动（丢了下一帧就补上）
  webrtc::DataChannelInit fast;
  fast.ordered = false;
  fast.maxRetransmits = 0;
  fast.protocol = "cg-input-v1";
  auto fast_result = pc->CreateDataChannelOrError("input-fast", &fast);
  if (!fast_result.ok()) {
    *error = std::string("创建 DataChannel(input-fast) 失败: ") + fast_result.error().message();
    return;
  }
  input_fast_channel = fast_result.value();
  input_fast_observer = std::make_unique<InputChannelObserver>([this](const uint8_t* data, size_t len) {
    if (callbacks.on_input) callbacks.on_input(data, len);
  });
  input_fast_channel->RegisterObserver(input_fast_observer.get());

  // 码率/帧率必须按 --bitrate/--fps 下发，否则 WebRTC 用默认值（起始几百 kbps、30fps），
  // 与 stream-info 宣称的档位不一致，画质和流畅度都会明显低于配置。
  ApplySenderParametersOnSignalingThread();

  *ok = true;
}

// 把命令行档位（--bitrate/--fps）落到 PeerConnection 与视频 RtpSender 上：
//   - SetBitrate：start=max=目标值，min=目标的 1/4（留下降码率空间，GCC 仍可在区间内调整）
//   - encodings[0].max_framerate：让 VideoStreamEncoder 按 --fps 分配帧率（默认是 30）
// 失败只告警：退回 libwebrtc 默认行为，不影响首连。
void WebRtcTransport::Impl::ApplySenderParametersOnSignalingThread() {
  if (!pc) return;
  if (descriptor.bitrate_kbps > 0) {
    const int min_kbps = std::max(500, descriptor.bitrate_kbps / 4);
    webrtc::PeerConnectionInterface::BitrateSettings bitrate;
    bitrate.start_bitrate_bps = descriptor.bitrate_kbps * 1000;
    bitrate.max_bitrate_bps = descriptor.bitrate_kbps * 1000;
    bitrate.min_bitrate_bps = min_kbps * 1000;
    (void)pc->SetBitrate(bitrate);
    CG_LOG_INFO("WebRTC 码率区间: %d-%d kbps（起始 %d）", min_kbps, descriptor.bitrate_kbps,
                descriptor.bitrate_kbps);
  }
  if (!video_sender || descriptor.fps <= 0) return;
  webrtc::RtpParameters parameters = video_sender->GetParameters();
  if (parameters.encodings.empty()) return;
  parameters.encodings[0].max_framerate = static_cast<double>(descriptor.fps);
  webrtc::RTCError error = video_sender->SetParameters(parameters);
  if (!error.ok()) {
    CG_LOG_WARN("设置视频 max_framerate=%d 失败（沿用 WebRTC 默认帧率）: %s", descriptor.fps,
                error.message().c_str());
  } else {
    CG_LOG_INFO("WebRTC 视频帧率上限: %d fps", descriptor.fps);
  }
}

void WebRtcTransport::Impl::CreateOfferOnSignalingThread() {
  if (!pc || closed.load()) return;
  if (offer_created) return;
  offer_created = true;

  webrtc::PeerConnectionInterface::RTCOfferAnswerOptions options;
  rtc::scoped_refptr<SdpCreateObserver> observer = rtc::make_ref_counted<SdpCreateObserver>(
      [this](webrtc::SessionDescriptionInterface* desc) {
        if (!desc) return;
        std::string sdp;
        if (!desc->ToString(&sdp)) {
          CG_LOG_ERROR("SDP 序列化失败");
          delete desc;
          return;
        }
        rtc::scoped_refptr<SetSdpObserver> set_observer = SetSdpObserver::Create(
            []() { CG_LOG_INFO("本地 SDP 已设置，等待 answer"); },
            [](const std::string& error) { CG_LOG_ERROR("%s", error.c_str()); });
        if (!pc) {
          // 建连/关闭竞态：没有 PC 时 desc 仍归本函数所有，必须释放，否则泄漏。
          delete desc;
          CG_LOG_WARN("offer 生成期间 PeerConnection 已释放，丢弃本次 offer");
          return;
        }
        pc->SetLocalDescription(set_observer.get(), desc);  // desc 所有权转移给 WebRTC
        LogOfferSdp(sdp);
        CG_LOG_INFO("本地 offer 已生成并经信令发送（H264/DataChannel 见上一条自检日志）");
        if (callbacks.on_local_offer) callbacks.on_local_offer(sdp);
      },
      [this](webrtc::RTCError error) {
        // 允许后续 peer-joined 再试：否则一次 CreateOffer 失败会让会话永久停在“等 offer”。
        offer_created = false;
        CG_LOG_ERROR("创建 offer 失败（下次 peer-joined 会重试）: %s", error.message().c_str());
      });

  pc->CreateOffer(observer.get(), options);
}

void WebRtcTransport::Impl::PublishIceState(webrtc::PeerConnectionInterface::IceConnectionState state) {
  switch (state) {
    case webrtc::PeerConnectionInterface::kIceConnectionNew:
      CG_LOG_INFO("ICE: new");
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionChecking:
      CG_LOG_INFO("ICE: checking");
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionConnected:
      CG_LOG_INFO("ICE: connected");
      ice_retry_count.store(0);
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionCompleted:
      CG_LOG_INFO("ICE: completed（P2P 打洞完成）");
      ice_retry_count.store(0);
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionDisconnected:
      CG_LOG_WARN("ICE: disconnected（等待恢复）");
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionFailed:
      CG_LOG_ERROR("ICE: failed（候选对不可达，检查防火墙/UDP 放行与 ICE 配置）");
      // 不再直接退出进程：按指数退避重建 PeerConnection，最多 kMaxIceRebuilds 次，
      // 连续失败后才通过 on_closed 让上层退出（P0-2）。
      ScheduleIceRebuildOnSignalingThread();
      break;
    case webrtc::PeerConnectionInterface::kIceConnectionClosed:
      // 本端 Teardown/重建也会触发 closed，不能当成致命错误。
      // 复位 offer 标记（PeerConnection 已不可用），下一次 peer-joined 会重建并重新协商。
      offer_created = false;
      CG_LOG_INFO("ICE: closed（本端关闭或重建触发，已复位 offer，等待下一次 peer-joined）");
      break;
    default:
      break;
  }
}

// 每次 peer-joined 都可能需要一次新的协商：PC 仍可用时按 offer_created 幂等，
// PC 已 closed/failed 时先重建，避免旧 PC 把新的 answer/ice 全吃掉（P0-2）。
void WebRtcTransport::Impl::PrepareOfferOnSignalingThread() {
  if (closed.load() || !factory) return;

  const bool pc_usable =
      pc && pc->signaling_state() != webrtc::PeerConnectionInterface::kClosed &&
      pc->ice_connection_state() != webrtc::PeerConnectionInterface::kIceConnectionFailed &&
      pc->ice_connection_state() != webrtc::PeerConnectionInterface::kIceConnectionClosed;

  if (pc_usable) {
    if (offer_created) {
      CG_LOG_INFO("已有进行中的 offer，忽略重复的 peer-joined（等待 answer/ICE）");
      return;
    }
    CreateOfferOnSignalingThread();
    return;
  }

  CG_LOG_INFO("PeerConnection 不可用（%s），先重建再发起协商", pc ? "已关闭或 ICE failed" : "尚未创建");
  ClosePeerConnectionOnSignalingThread();
  bool ok = false;
  std::string error;
  CreatePeerConnectionOnSignalingThread(&ok, &error);
  if (!ok) {
    CG_LOG_ERROR("为对端重建 PeerConnection 失败: %s", error.c_str());
    return;
  }
  CreateOfferOnSignalingThread();
}

void WebRtcTransport::Impl::RebuildPeerConnectionOnSignalingThread(const char* reason) {
  if (closed.load() || !factory) return;
  CG_LOG_WARN("重建 PeerConnection（原因: %s）", reason);
  ClosePeerConnectionOnSignalingThread();
  bool ok = false;
  std::string error;
  CreatePeerConnectionOnSignalingThread(&ok, &error);
  if (!ok) {
    CG_LOG_ERROR("重建 PeerConnection 失败: %s", error.c_str());
    return;
  }
  // 重建后重新发 offer，player 会带着新的 answer/ice 回来。
  CreateOfferOnSignalingThread();
}

// ICE failed：指数退避（1s/2s/4s）后重建 PeerConnection，最多 kMaxIceRebuilds 次。
void WebRtcTransport::Impl::ScheduleIceRebuildOnSignalingThread() {
  if (closed.load()) return;
  if (ice_retry_running.exchange(true)) {
    CG_LOG_WARN("ICE 重建已在进行中，忽略重复的 failed 回调");
    return;
  }

  const int attempt = ice_retry_count.load() + 1;
  if (attempt > kMaxIceRebuilds) {
    ice_retry_running.store(false);
    CG_LOG_ERROR("ICE 连续失败 %d 次且重建无效，请求退出", kMaxIceRebuilds);
    if (callbacks.on_closed) callbacks.on_closed("ICE 连接失败（已重建 3 次仍不可达）");
    return;
  }
  ice_retry_count.store(attempt);
  const int delay_ms = 1000 << (attempt - 1);
  const int generation = pc_generation;

  if (ice_retry_thread.joinable()) ice_retry_thread.join();
  // 上一轮线程退出时会把标记清掉（join 之后才返回），这里重新置位，避免并发 failed 回调再起一轮。
  ice_retry_running.store(true);
  ice_retry_thread = std::thread([this, attempt, delay_ms, generation]() {
    const int64_t deadline = win::NowMs() + delay_ms;
    while (!closed.load() && win::NowMs() < deadline) {
      std::this_thread::sleep_for(std::chrono::milliseconds(20));
    }
    if (!closed.load()) {
      InvokeOnSignalingThread([this, attempt, generation]() {
        if (closed.load()) return;
        if (generation != pc_generation) {
          CG_LOG_INFO("PeerConnection 已被其他流程重建，放弃本次 ICE 重建");
          return;
        }
        if (pc && (pc->ice_connection_state() == webrtc::PeerConnectionInterface::kIceConnectionConnected ||
                   pc->ice_connection_state() == webrtc::PeerConnectionInterface::kIceConnectionCompleted)) {
          CG_LOG_INFO("ICE 已自行恢复，取消本次重建");
          return;
        }
        CG_LOG_WARN("ICE 失败后重建 PeerConnection（第 %d/%d 次）", attempt, kMaxIceRebuilds);
        RebuildPeerConnectionOnSignalingThread("ICE 连接失败");
      });
    }
    ice_retry_running.store(false);
  });
}

void WebRtcTransport::Impl::JoinIceRetryThread() {
  if (!ice_retry_thread.joinable()) return;
  if (ice_retry_thread.get_id() == std::this_thread::get_id()) {
    // 防御：万一从重试线程自身进入 Teardown，不能 join 自己
    ice_retry_thread.detach();
    return;
  }
  ice_retry_thread.join();
}

WebRtcTransport::WebRtcTransport() : impl_(std::make_unique<Impl>()) {}

WebRtcTransport::~WebRtcTransport() { Stop(); }

bool WebRtcTransport::SetIceServers(const std::vector<IceServerConfig>& servers) {
  if (impl_->started) {
    CG_LOG_WARN("SetIceServers 在 Start 之后调用，已忽略（ICE 配置只在建连时使用）");
    return false;
  }
  impl_->ice_servers = servers;
  return true;
}

bool WebRtcTransport::Start(const StreamDescriptor& descriptor, TransportCallbacks callbacks, std::string* err) {
  Impl& im = *impl_;
  if (im.started) return true;
  im.descriptor = descriptor;
  im.callbacks = std::move(callbacks);
  im.window_start_ms = win::NowMs();
  im.closed.store(false);
  im.offer_created = false;
  im.pc_generation = 0;
  im.ice_retry_count.store(0);
  im.ice_retry_running.store(false);

  im.network_thread = rtc::Thread::CreateWithSocketServer();
  im.worker_thread = rtc::Thread::Create();
  im.signaling_thread = rtc::Thread::Create();
  if (!im.network_thread || !im.worker_thread || !im.signaling_thread) {
    *err = "创建 WebRTC 线程失败（内存不足）";
    im.Teardown();
    return false;
  }
  // 先标记：后续任一步失败都由 Teardown 统一 Stop（对未启动线程 Stop 是安全的）
  im.threads_started = true;
  if (!im.network_thread->Start()) {
    *err = "启动 WebRTC network 线程失败";
    im.Teardown();
    return false;
  }
  if (!im.worker_thread->Start()) {
    *err = "启动 WebRTC worker 线程失败";
    im.Teardown();
    return false;
  }
  if (!im.signaling_thread->Start()) {
    *err = "启动 WebRTC signaling 线程失败";
    im.Teardown();
    return false;
  }

  im.factory = webrtc::CreatePeerConnectionFactory(
      im.network_thread.get(), im.worker_thread.get(), im.signaling_thread.get(),
      /*default_adm=*/nullptr, webrtc::CreateBuiltinAudioEncoderFactory(), webrtc::CreateBuiltinAudioDecoderFactory(),
      std::make_unique<NvencVideoEncoderFactory>(im.counters, im.registry),
      webrtc::CreateBuiltinVideoDecoderFactory(), /*audio_mixer=*/nullptr, /*audio_processing=*/nullptr);
  if (!im.factory) {
    *err = "CreatePeerConnectionFactory 失败";
    im.Teardown();
    return false;
  }

  // 视频源/音频源是引用计数对象，可在任意线程创建；Track 在 signaling 线程创建（见下）
  {
    std::lock_guard<std::mutex> track_lock(im.track_mutex);
    im.video_source = CapturedVideoSource::Create();
    im.audio_source = PcmAudioSource::Create();
  }

  bool ok = false;
  std::string pc_error;
  if (!im.InvokeOnSignalingThread(
          [&im, &ok, &pc_error]() { im.CreatePeerConnectionOnSignalingThread(&ok, &pc_error); })) {
    *err = "WebRTC signaling 线程未就绪";
    im.Teardown();
    return false;
  }
  if (!ok) {
    *err = pc_error.empty() ? "创建 PeerConnection 失败" : pc_error;
    im.Teardown();
    return false;
  }

  im.started = true;
  CG_LOG_INFO("WebRTC 传输就绪: %dx%d@%d %dkbps，DataChannel: input / input-fast", descriptor.width,
              descriptor.height, descriptor.fps, descriptor.bitrate_kbps);

  // 注意：这里不立即发 offer。信令只转发给房间里的对端，对端未到时 offer 会丢失，
  // 而 offer_created 幂等标记会让后续 peer-joined 无法补发。offer 由 OnPeerJoined 触发。
  return true;
}

void WebRtcTransport::Impl::Teardown() {
  closed.store(true);
  // 先停 ICE 退避线程：它只观察 closed，不会再向 signaling 线程投递任务。
  JoinIceRetryThread();

  {
    // 与 Invoke/Post 共用同一把锁，保证不会把任务投给已停止的 signaling 线程（否则 Invoke 永久等待）。
    std::lock_guard<std::mutex> lock(signaling_mutex);
    if (threads_started && signaling_thread && signaling_thread->IsRunning()) {
      if (signaling_thread->IsCurrent()) {
        ClosePeerConnectionOnSignalingThread();
      } else {
        signaling_thread->Invoke<void>(RTC_FROM_HERE, [this]() { ClosePeerConnectionOnSignalingThread(); });
      }
    } else {
      // 线程未启动/已停止：回调不会再触发，直接释放引用。
      input_channel = nullptr;
      input_fast_channel = nullptr;
      pc = nullptr;
      input_observer.reset();
      input_fast_observer.reset();
      peer_observer.reset();
      video_track = nullptr;
      {
        std::lock_guard<std::mutex> track_lock(track_mutex);
        audio_track = nullptr;
      }
      offer_created = false;
      ++pc_generation;
    }
  }

  {
    std::lock_guard<std::mutex> track_lock(track_mutex);
    video_source = nullptr;
    audio_source = nullptr;
    factory = nullptr;
  }

  if (threads_started) {
    if (signaling_thread) signaling_thread->Stop();
    if (worker_thread) worker_thread->Stop();
    if (network_thread) network_thread->Stop();
    threads_started = false;
  }
  signaling_thread.reset();
  worker_thread.reset();
  network_thread.reset();
  ice_retry_count.store(0);
  ice_retry_running.store(false);
  started = false;
}

void WebRtcTransport::Stop() {
  Impl& im = *impl_;
  if (!im.started && !im.threads_started && !im.pc && !im.ice_retry_thread.joinable()) return;
  im.Teardown();
  CG_LOG_INFO("WebRTC 传输已停止");
}

bool WebRtcTransport::PushFrame(const CapturedFrame& frame, std::string* err) {
  Impl& im = *impl_;
  rtc::scoped_refptr<CapturedVideoSource> video_source;
  {
    std::lock_guard<std::mutex> track_lock(im.track_mutex);
    video_source = im.video_source;
  }
  if (!im.started || !video_source) {
    *err = "WebRTC 传输未启动";
    return false;
  }
  if (frame.width <= 0 || frame.height <= 0) {
    *err = "帧尺寸非法";
    return false;
  }

  rtc::scoped_refptr<webrtc::VideoFrameBuffer> buffer;
  if (frame.texture) {
    buffer = D3D11VideoFrameBuffer::Create(frame.texture, frame.width, frame.height);
  } else {
    buffer = Nv12VideoFrameBuffer::Create(frame.nv12.data(), frame.nv12.size(), frame.width, frame.height);
  }
  if (!buffer) {
    *err = "构造 VideoFrameBuffer 失败（纹理或 NV12 数据为空）";
    return false;
  }

  webrtc::VideoFrame video_frame = webrtc::VideoFrame::Builder()
                                       .set_video_frame_buffer(buffer)
                                       .set_timestamp_us(win::NowUs())
                                       .set_rotation(webrtc::kVideoRotation_0)
                                       .build();
  video_source->PushFrame(video_frame);
  return true;
}

void WebRtcTransport::PushAudio(const int16_t* pcm, int frames) {
  Impl& im = *impl_;
  rtc::scoped_refptr<ExternalAudioTrack> audio_track;
  {
    std::lock_guard<std::mutex> track_lock(im.track_mutex);
    audio_track = im.audio_track;
  }
  if (!im.started || !audio_track || !pcm || frames <= 0) return;
  audio_track->PushPcm(pcm, frames);
}

void WebRtcTransport::ForceKeyframe() { impl_->registry->ForceKeyframe(); }

bool WebRtcTransport::SetTargetBitrate(int bitrate_kbps) {
  if (bitrate_kbps <= 0) return false;
  return impl_->registry->SetTargetRates(bitrate_kbps, 0);
}

bool WebRtcTransport::SetTargetFps(int fps) {
  if (fps <= 0) return false;
  return impl_->registry->SetTargetRates(0, fps);
}

void WebRtcTransport::OnRemoteAnswer(const std::string& sdp, std::string* err) {
  Impl& im = *impl_;
  std::string local_error;
  const bool invoked = im.InvokeOnSignalingThread([&im, &sdp, &local_error]() {
    if (!im.pc) {
      // 重建窗口内到达的旧 answer：丢弃即可，新 PC 会等 player 对新 offer 的 answer。
      local_error = "PeerConnection 尚未就绪，已忽略本次 answer";
      return;
    }
    webrtc::SdpParseError parse_error;
    std::unique_ptr<webrtc::SessionDescriptionInterface> description(
        webrtc::CreateSessionDescription(webrtc::SdpType::kAnswer, sdp, &parse_error));
    if (!description) {
      local_error = "解析 answer SDP 失败: " + parse_error.description;
      return;
    }
    rtc::scoped_refptr<SetSdpObserver> observer = SetSdpObserver::Create(
        [&im]() {
          CG_LOG_INFO("远端 answer 已设置，开始 ICE 连通性检查");
          // 协商完成后 encodings 才稳定：这里再下发一次 --fps（SetBitrate 在建立 PC 时已设置）。
          im.ApplySenderParametersOnSignalingThread();
        },
        [](const std::string& error) { CG_LOG_ERROR("%s", error.c_str()); });
    im.pc->SetRemoteDescription(observer.get(), description.release());
  });
  if (!invoked) {
    if (err) *err = "传输已停止，无法设置 answer";
    return;
  }
  if (!local_error.empty() && err) *err = local_error;
}

void WebRtcTransport::OnRemoteIce(const IceCandidateInfo& candidate, std::string* err) {
  Impl& im = *impl_;
  std::string local_error;
  const bool invoked = im.InvokeOnSignalingThread([&im, &candidate, &local_error]() {
    if (!im.pc) {
      local_error = "PeerConnection 尚未就绪，已忽略本次 candidate";
      return;
    }
    webrtc::SdpParseError parse_error;
    std::unique_ptr<webrtc::IceCandidateInterface> ice(
        webrtc::CreateIceCandidate(candidate.sdp_mid, candidate.sdp_mline_index, candidate.candidate, &parse_error));
    if (!ice) {
      local_error = "解析 ICE candidate 失败: " + parse_error.description;
      return;
    }
    if (!im.pc->AddIceCandidate(ice.get())) {
      local_error = "AddIceCandidate 失败";
    }
  });
  if (!invoked) {
    if (err) *err = "传输已停止，无法添加 candidate";
    return;
  }
  if (!local_error.empty() && err) *err = local_error;
}

void WebRtcTransport::OnPeerJoined() {
  Impl& im = *impl_;
  if (!im.started) {
    CG_LOG_DEBUG("传输未启动，忽略 peer-joined");
    return;
  }
  im.ice_retry_count.store(0);  // 新对端：重置 ICE 重建计数
  if (!im.PostOnSignalingThread([&im]() {
        if (im.closed.load()) return;
        im.PrepareOfferOnSignalingThread();
      })) {
    CG_LOG_WARN("对端加入时 WebRTC 传输正在关闭，忽略本次协商");
  }
}

void WebRtcTransport::OnPeerLeft() {
  Impl& im = *impl_;
  if (!im.started) return;
  im.ice_retry_count.store(0);
  if (!im.PostOnSignalingThread([&im]() {
        if (im.closed.load()) return;
        CG_LOG_INFO("peer-left：关闭当前 PeerConnection 并复位 offer_created，等待下一次 peer-joined");
        im.ClosePeerConnectionOnSignalingThread();
      })) {
    CG_LOG_WARN("peer-left 时 WebRTC 传输正在关闭，忽略");
  }
}

TransportStats WebRtcTransport::stats() const {
  Impl& im = *impl_;
  TransportStats out;
  const uint64_t frames = im.counters->frames.load();
  const uint64_t bytes = im.counters->bytes.load();
  const uint64_t encode_us = im.counters->encode_us.load();
  const uint64_t samples = im.counters->samples.load();

  std::lock_guard<std::mutex> lock(im.mutex);
  const int64_t now = win::NowMs();
  const int64_t elapsed_ms = std::max<int64_t>(1, now - im.window_start_ms);
  out.fps = static_cast<double>(frames - im.last_frames) * 1000.0 / static_cast<double>(elapsed_ms);
  out.bitrate_kbps =
      static_cast<int>(static_cast<double>(bytes - im.last_bytes) * 8.0 / static_cast<double>(elapsed_ms));
  const uint64_t sample_delta = samples - im.last_samples;
  if (sample_delta > 0) {
    out.encode_ms = static_cast<double>(encode_us - im.last_encode_us) / static_cast<double>(sample_delta) / 1000.0;
  }
  out.frames_sent = frames;
  out.bytes_sent = bytes;
  out.keyframes = im.counters->keyframes.load();
  // 音频由 WebRTC 内部 Opus 编码，取不到编码后字节数：audioKbps 保持 0（宁缺勿错）。
  out.audio_kbps = 0;
  im.last_frames = frames;
  im.last_bytes = bytes;
  im.last_encode_us = encode_us;
  im.last_samples = samples;
  im.window_start_ms = now;

  bool audio_without_sink = false;
  {
    std::lock_guard<std::mutex> track_lock(im.track_mutex);
    audio_without_sink = im.descriptor.audio && im.audio_track && im.audio_track->sink_count() == 0;
  }
  if (audio_without_sink && !im.warned_no_audio_sink) {
    im.warned_no_audio_sink = true;
    CG_LOG_WARN("WebRTC 尚未注册音频 sink（AudioRtpSender 未接管外部音轨），音频可能无法发送");
  }
  return out;
}

}  // namespace cg
