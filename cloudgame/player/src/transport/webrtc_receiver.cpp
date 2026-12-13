#include "transport/webrtc_receiver.h"

#if CG_ENABLE_WEBRTC

#include "api/audio_codecs/builtin_audio_decoder_factory.h"
#include "api/audio_codecs/builtin_audio_encoder_factory.h"
#include "api/candidate.h"
#include "api/create_peerconnection_factory.h"
#include "api/data_buffer.h"
#include "api/data_channel_interface.h"
#include "api/jsep.h"
#include "api/make_ref_counted.h"
#include "api/media_stream_interface.h"
#include "api/peer_connection_interface.h"
#include "api/rtc_error.h"
#include "api/rtp_receiver_interface.h"
#include "api/rtp_transceiver_interface.h"
#include "api/scoped_refptr.h"
#include "api/stats/rtc_stats_collector_callback.h"
#include "api/stats/rtc_stats_report.h"
#include "api/stats/rtcstats_objects.h"
#include "api/video/i420_buffer.h"
#include "api/video/rotation.h"
#include "api/video/video_frame.h"
#include "api/video/video_sink_interface.h"
#include "api/video_codecs/builtin_video_encoder_factory.h"
#include "api/video_codecs/sdp_video_format.h"
#include "api/video_codecs/video_codec.h"
#include "api/video_codecs/video_decoder.h"
#include "api/video_codecs/video_decoder_factory.h"
#include "rtc_base/copy_on_write_buffer.h"
#include "rtc_base/location.h"
#include "rtc_base/thread.h"
#if CG_WEBRTC_USE_NV12
#include "api/video/nv12_buffer.h"
#endif

#include <algorithm>
#include <atomic>
#include <cstdio>
#include <cstring>
#include <map>
#include <memory>
#include <mutex>
#include <string>
#include <utility>
#include <vector>

#include "util/clock.h"
#include "util/json.h"
#include "util/log.h"

namespace cg {
namespace {

// offer 之前到达的远端 ICE 候选先入队，setRemoteDescription 后统一补交；上限防止异常对端刷爆内存。
constexpr size_t kMaxPendingIceCandidates = 256;

// ---------------------------------------------------------------------------
// 信令回调小工具：把 WebRTC 的 C++ 观察者适配成 lambda。
// ---------------------------------------------------------------------------

class CreateSdpObserver : public webrtc::CreateSessionDescriptionObserver {
 public:
  using Success = std::function<void(webrtc::SessionDescriptionInterface*)>;
  using Failure = std::function<void(const std::string&)>;

  CreateSdpObserver(Success success, Failure failure)
      : success_(std::move(success)), failure_(std::move(failure)) {}

  void OnSuccess(webrtc::SessionDescriptionInterface* description) override {
    if (success_) success_(description);
  }
  void OnFailure(webrtc::RTCError error) override {
    if (failure_) failure_(error.message());
  }

 private:
  Success success_;
  Failure failure_;
};

class SetSdpObserver : public webrtc::SetSessionDescriptionObserver {
 public:
  using Success = std::function<void()>;
  using Failure = std::function<void(const std::string&)>;

  SetSdpObserver(Success success, Failure failure)
      : success_(std::move(success)), failure_(std::move(failure)) {}

  void OnSuccess() override {
    if (success_) success_();
  }
  void OnFailure(webrtc::RTCError error) override {
    if (failure_) failure_(error.message());
  }

 private:
  Success success_;
  Failure failure_;
};

class StatsCollector : public webrtc::RTCStatsCollectorCallback {
 public:
  using Callback = std::function<void(const webrtc::RTCStatsReport&)>;

  explicit StatsCollector(Callback callback) : callback_(std::move(callback)) {}

  void OnStatsDelivered(const rtc::scoped_refptr<const webrtc::RTCStatsReport>& report) override {
    if (callback_ && report) callback_(*report);
  }

 private:
  Callback callback_;
};

// ---------------------------------------------------------------------------
// 帧格式转换：cg NV12 <-> WebRTC 帧缓冲
// ---------------------------------------------------------------------------

rtc::scoped_refptr<webrtc::VideoFrameBuffer> MakeWebRtcBuffer(const DecodedFrame& frame) {
  if (!frame.nv12 || frame.width <= 0 || frame.height <= 0) return nullptr;
  const size_t y_size = static_cast<size_t>(frame.width) * static_cast<size_t>(frame.height);
  const uint8_t* source = frame.nv12->data();

#if CG_WEBRTC_USE_NV12
  // M120 提供 kNV12 帧缓冲，避免解码后再转 I420。若 milestone 不支持，-DCG_WEBRTC_USE_NV12=OFF。
  auto buffer = webrtc::NV12Buffer::Create(frame.width, frame.height);
  if (!buffer) return nullptr;
  uint8_t* destination_y = buffer->MutableDataY();
  const int stride_y = buffer->StrideY();
  for (int row = 0; row < frame.height; ++row) {
    memcpy(destination_y + static_cast<size_t>(row) * stride_y,
           source + static_cast<size_t>(row) * frame.width, static_cast<size_t>(frame.width));
  }
  uint8_t* destination_uv = buffer->MutableDataUV();
  const int stride_uv = buffer->StrideUV();
  for (int row = 0; row < frame.height / 2; ++row) {
    memcpy(destination_uv + static_cast<size_t>(row) * stride_uv,
           source + y_size + static_cast<size_t>(row) * frame.width,
           static_cast<size_t>(frame.width));
  }
  return buffer;
#else
  auto buffer = webrtc::I420Buffer::Create(frame.width, frame.height);
  if (!buffer) return nullptr;
  uint8_t* destination_y = buffer->MutableDataY();
  const int stride_y = buffer->StrideY();
  for (int row = 0; row < frame.height; ++row) {
    memcpy(destination_y + static_cast<size_t>(row) * stride_y,
           source + static_cast<size_t>(row) * frame.width, static_cast<size_t>(frame.width));
  }
  uint8_t* destination_u = buffer->MutableDataU();
  uint8_t* destination_v = buffer->MutableDataV();
  for (int row = 0; row < frame.height / 2; ++row) {
    const uint8_t* source_uv = source + y_size + static_cast<size_t>(row) * frame.width;
    for (int column = 0; column < frame.width / 2; ++column) {
      destination_u[column] = source_uv[column * 2];
      destination_v[column] = source_uv[column * 2 + 1];
    }
    destination_u += buffer->StrideU();
    destination_v += buffer->StrideV();
  }
  return buffer;
#endif
}

// I420 -> NV12（自己的解码器输出同格式，这里主要用于兼容 libwebrtc 内置软解路径）。
void ConvertI420ToNv12(const webrtc::I420BufferInterface& source, DecodedFrame* frame) {
  const int width = source.width();
  const int height = source.height();
  const size_t y_size = static_cast<size_t>(width) * static_cast<size_t>(height);
  frame->width = width;
  frame->height = height;
  frame->nv12 = std::make_shared<std::vector<uint8_t>>(y_size + y_size / 2);
  uint8_t* destination = frame->nv12->data();
  for (int row = 0; row < height; ++row) {
    memcpy(destination + static_cast<size_t>(row) * width,
           source.DataY() + static_cast<size_t>(row) * source.StrideY(), static_cast<size_t>(width));
  }
  for (int row = 0; row < height / 2; ++row) {
    uint8_t* destination_uv = destination + y_size + static_cast<size_t>(row) * width;
    const uint8_t* source_u = source.DataU() + static_cast<size_t>(row) * source.StrideU();
    const uint8_t* source_v = source.DataV() + static_cast<size_t>(row) * source.StrideV();
    for (int column = 0; column < width / 2; ++column) {
      destination_uv[column * 2] = source_u[column];
      destination_uv[column * 2 + 1] = source_v[column];
    }
  }
}

#if CG_WEBRTC_USE_NV12
void CopyNv12(const webrtc::NV12BufferInterface& source, DecodedFrame* frame) {
  const int width = source.width();
  const int height = source.height();
  const size_t y_size = static_cast<size_t>(width) * static_cast<size_t>(height);
  frame->width = width;
  frame->height = height;
  frame->nv12 = std::make_shared<std::vector<uint8_t>>(y_size + y_size / 2);
  uint8_t* destination = frame->nv12->data();
  for (int row = 0; row < height; ++row) {
    memcpy(destination + static_cast<size_t>(row) * width,
           source.DataY() + static_cast<size_t>(row) * source.StrideY(), static_cast<size_t>(width));
  }
  for (int row = 0; row < height / 2; ++row) {
    memcpy(destination + y_size + static_cast<size_t>(row) * width,
           source.DataUV() + static_cast<size_t>(row) * source.StrideUV(),
           static_cast<size_t>(width));
  }
}
#endif

// ---------------------------------------------------------------------------
// 自定义 H.264 解码器：FFmpeg + D3D11VA，输出 NV12 帧
// ---------------------------------------------------------------------------

class H264DecoderAdapter : public webrtc::VideoDecoder {
 public:
  H264DecoderAdapter(std::function<void(const std::string&)> on_decoder,
                     std::shared_ptr<std::atomic<double>> decode_ms_source,
                     std::function<void()> on_decode_error)
      : on_decoder_(std::move(on_decoder)),
        decode_ms_source_(std::move(decode_ms_source)),
        on_decode_error_(std::move(on_decode_error)) {}

  bool Configure(const Settings& settings) override {
    (void)settings;  // 分辨率从 SPS 得到，这里不需要外部提示
    std::string error;
    if (!decoder_.Init(0, 0, &error)) {
      CG_LOG_ERROR("WebRTC H.264 解码器初始化失败：%s", error.c_str());
      configured_ = false;
      return false;
    }
    configured_ = true;
    CG_LOG_INFO("WebRTC 使用解码器：%s", decoder_.name().c_str());
    if (on_decoder_) on_decoder_(decoder_.name());
    return true;
  }

  int32_t Decode(const webrtc::EncodedImage& input, bool missing_frames,
                 int64_t render_time_ms) override {
    (void)render_time_ms;
    if (!configured_) {
      Settings settings;
      if (!Configure(settings)) return -1;
    }
    if (input.data() == nullptr || input.size() == 0) return 0;
    if (missing_frames) {
      // libwebrtc 在 RTP 丢包造成参考帧链断裂时会置 missing_frames。
      // 不清空参考帧的话，后续 P 帧会半基于错帧继续解，画面花屏直到下一个 IDR；
      // 这里 flush 解码器并请求 IDR（App 侧 1 秒节流）。
      decoder_.Reset();
      if (on_decode_error_) on_decode_error_();
    }

    // libwebrtc 的 H.264 depacketizer 输出 Annex-B，可直接交给 FFmpeg。
    std::vector<DecodedFrame> frames;
    std::string error;
    const int64_t timestamp_us = static_cast<int64_t>(input.RtpTimestamp()) * 1000000LL / 90000LL;
    if (!decoder_.Decode(input.data(), input.size(), NowUs(), false, &frames, &error)) {
      const int64_t now = NowUs();
      if (now - last_error_log_us_ > 1000000) {
        last_error_log_us_ = now;
        CG_LOG_WARN("WebRTC 解码失败：%s", error.c_str());
      }
      if (on_decode_error_) on_decode_error_();
      return -1;
    }
    if (callback_ == nullptr) return 0;

    for (const DecodedFrame& decoded : frames) {
      if (decode_ms_source_) decode_ms_source_->store(decoded.decode_ms);
      rtc::scoped_refptr<webrtc::VideoFrameBuffer> buffer = MakeWebRtcBuffer(decoded);
      if (!buffer) continue;
      webrtc::VideoFrame video_frame =
          webrtc::VideoFrame::Builder()
              .set_video_frame_buffer(buffer)
              .set_timestamp_us(timestamp_us)
              .set_rotation(webrtc::kVideoRotation_0)
              .build();
      callback_->Decoded(video_frame);
    }
    return 0;
  }

  int32_t RegisterDecodeCompleteCallback(
      webrtc::VideoDecoder::DecodedImageCallback* callback) override {
    callback_ = callback;
    return 0;
  }

  int32_t Release() override {
    decoder_.Close();
    callback_ = nullptr;
    configured_ = false;
    return 0;
  }

  const char* ImplementationName() const override { return "cg-h264(d3d11va)"; }

 private:
  H264Decoder decoder_;
  webrtc::VideoDecoder::DecodedImageCallback* callback_ = nullptr;
  bool configured_ = false;
  int64_t last_error_log_us_ = 0;
  std::function<void(const std::string&)> on_decoder_;
  std::shared_ptr<std::atomic<double>> decode_ms_source_;
  std::function<void()> on_decode_error_;
};

class H264DecoderFactory : public webrtc::VideoDecoderFactory {
 public:
  H264DecoderFactory(std::function<void(const std::string&)> on_decoder,
                     std::shared_ptr<std::atomic<double>> decode_ms_source,
                     std::function<void()> on_decode_error)
      : on_decoder_(std::move(on_decoder)),
        decode_ms_source_(std::move(decode_ms_source)),
        on_decode_error_(std::move(on_decode_error)) {}

  std::vector<webrtc::SdpVideoFormat> GetSupportedFormats() const override {
    // answer 的 H264 PT/fmtp 由这里声明的能力决定。只回一个不带参数的 "H264" 时，
    // libwebrtc 生成的 answer 可能与 agent（NVENC，packetization-mode=1）offer 里的
    // fmtp 对不上：profile 不匹配会让该 PT 被过滤、packetization-mode 缺失会让对端
    // 误按单 NAL 组包。这里显式声明 4 个常用 profile + packetization-mode=1，
    // 保证 agent offer 的任一 H264 PT 都能在 answer 里被接受（本端 FFmpeg 解码器
    // 支持全部这些 profile，声明不会缩小实际可解码范围）。
    static const char* const kProfiles[] = {"42001f", "42e01f", "4d001f", "64001f"};
    std::vector<webrtc::SdpVideoFormat> formats;
    formats.reserve(sizeof(kProfiles) / sizeof(kProfiles[0]));
    for (const char* profile : kProfiles) {
      formats.emplace_back("H264", std::map<std::string, std::string>{
                                       {"profile-level-id", profile},
                                       {"level-asymmetry-allowed", "1"},
                                       {"packetization-mode", "1"}});
    }
    return formats;
  }

  std::unique_ptr<webrtc::VideoDecoder> CreateVideoDecoder(
      const webrtc::SdpVideoFormat& format) override {
    (void)format;
    return std::unique_ptr<webrtc::VideoDecoder>(
        new H264DecoderAdapter(on_decoder_, decode_ms_source_, on_decode_error_));
  }

 private:
  std::function<void(const std::string&)> on_decoder_;
  std::shared_ptr<std::atomic<double>> decode_ms_source_;
  std::function<void()> on_decode_error_;
};

// ---------------------------------------------------------------------------
// 视频 Sink：把 WebRTC 帧转成 cg::DecodedFrame（NV12），必要时回退 I420 转换。
// ---------------------------------------------------------------------------

class WebRtcVideoSink : public rtc::VideoSinkInterface<webrtc::VideoFrame> {
 public:
  using FrameCallback = std::function<void(DecodedFrame&&)>;

  void SetCallback(FrameCallback callback) { callback_ = std::move(callback); }
  void SetDecodeTimeSource(std::shared_ptr<std::atomic<double>> source) {
    decode_ms_source_ = std::move(source);
  }

  void OnFrame(const webrtc::VideoFrame& frame) override {
    if (!callback_) return;
    rtc::scoped_refptr<webrtc::VideoFrameBuffer> buffer = frame.video_frame_buffer();
    if (!buffer) return;

    DecodedFrame decoded;
    decoded.recv_us = NowUs();
    if (decode_ms_source_) decoded.decode_ms = decode_ms_source_->load();
#if CG_WEBRTC_USE_NV12
    if (buffer->type() == webrtc::VideoFrameBuffer::Type::kNV12) {
      CopyNv12(*static_cast<webrtc::NV12BufferInterface*>(buffer.get()), &decoded);
    } else
#endif
    {
      rtc::scoped_refptr<webrtc::I420BufferInterface> i420 = buffer->ToI420();
      if (!i420) return;
      ConvertI420ToNv12(*i420, &decoded);
    }
    if (!decoded.nv12) return;
    callback_(std::move(decoded));
  }

 private:
  FrameCallback callback_;
  std::shared_ptr<std::atomic<double>> decode_ms_source_;
};

}  // namespace

// ---------------------------------------------------------------------------
// Impl
// ---------------------------------------------------------------------------

class WebRtcReceiver::Impl : public webrtc::PeerConnectionObserver,
                             public webrtc::DataChannelObserver {
 public:
  explicit Impl(std::string session_id) : session_id_(std::move(session_id)) {}
  ~Impl() override { Stop(); }

  bool Start(const std::vector<IceServerConfig>& ice_servers, bool enable_audio,
             WebRtcCallbacks callbacks, std::string* error);
  void Stop();

  void HandleOffer(const std::string& sdp);
  void HandleAnswer(const std::string& sdp);
  void HandleRemoteIce(const std::string& candidate, const std::string& mid, int mline_index);
  void SetIceServers(const std::vector<IceServerConfig>& servers) {
    std::lock_guard<std::mutex> lock(ice_mutex_);
    ice_server_configs_ = servers;
  }

  bool SendInput(const void* data, size_t length, bool reliable);
  void PollStats();
  WebRtcStatsSnapshot Snapshot() const;

  // PeerConnectionObserver
  void OnSignalingChange(webrtc::PeerConnectionInterface::SignalingState new_state) override {
    (void)new_state;
  }
  void OnDataChannel(rtc::scoped_refptr<webrtc::DataChannelInterface> data_channel) override;
  void OnRenegotiationNeeded() override {}
  void OnIceConnectionChange(
      webrtc::PeerConnectionInterface::IceConnectionState new_state) override;
  void OnIceGatheringChange(
      webrtc::PeerConnectionInterface::IceGatheringState new_state) override {
    (void)new_state;
  }
  void OnIceCandidate(const webrtc::IceCandidateInterface* candidate) override;
  void OnAddTrack(
      rtc::scoped_refptr<webrtc::RtpReceiverInterface> receiver,
      const std::vector<rtc::scoped_refptr<webrtc::MediaStreamInterface>>& streams) override;
  void OnTrack(rtc::scoped_refptr<webrtc::RtpTransceiverInterface> transceiver) override;

  // DataChannelObserver
  void OnStateChange() override;
  void OnMessage(const webrtc::DataBuffer& buffer) override { (void)buffer; }
  void OnBufferedAmountChange(uint64_t previous_amount) override { (void)previous_amount; }

 private:
  void CreateAnswer();
  void ApplyRemoteDescription(std::unique_ptr<webrtc::SessionDescriptionInterface> description,
                              std::function<void()> on_success);
  void AddRemoteIceNow(const std::string& candidate, const std::string& mid, int mline_index);
  void FlushPendingIce();
  void AttachRemoteTrack(rtc::scoped_refptr<webrtc::MediaStreamTrackInterface> track);
  void SendSignal(const std::string& json);
  void OnStats(const webrtc::RTCStatsReport& report);

  const std::string session_id_;
  bool audio_enabled_ = true;
  WebRtcCallbacks callbacks_;

  std::unique_ptr<rtc::Thread> network_thread_;
  std::unique_ptr<rtc::Thread> worker_thread_;
  std::unique_ptr<rtc::Thread> signaling_thread_;
  bool threads_started_ = false;
  std::vector<rtc::scoped_refptr<webrtc::DataChannelInterface>> other_channels_;

  rtc::scoped_refptr<webrtc::PeerConnectionFactoryInterface> peer_connection_factory_;
  rtc::scoped_refptr<webrtc::PeerConnectionInterface> peer_connection_;
  rtc::scoped_refptr<webrtc::RTCStatsCollectorCallback> stats_callback_;

  WebRtcVideoSink video_sink_;
  rtc::scoped_refptr<webrtc::VideoTrackInterface> video_track_;
  rtc::scoped_refptr<webrtc::AudioTrackInterface> audio_track_;

  mutable std::mutex channel_mutex_;
  rtc::scoped_refptr<webrtc::DataChannelInterface> reliable_channel_;
  rtc::scoped_refptr<webrtc::DataChannelInterface> fast_channel_;
  std::atomic<bool> input_channel_ready_{false};

  std::mutex ice_mutex_;
  std::vector<IceServerConfig> ice_server_configs_;

  mutable std::mutex stats_mutex_;
  WebRtcStatsSnapshot stats_snapshot_;

  // 仅 getStats 回调线程使用
  int64_t last_stats_us_ = 0;
  uint64_t last_bytes_received_ = 0;
  uint64_t last_packets_lost_ = 0;
  int64_t last_keyframe_request_us_ = 0;

  std::atomic<int> last_video_width_{0};
  std::atomic<int> last_video_height_{0};
  std::shared_ptr<std::atomic<double>> decode_ms_source_ =
      std::make_shared<std::atomic<double>>(0.0);

  // offer 之前到达的 ICE 候选（pending_ice_mutex_ 保护）。
  struct PendingIceCandidate {
    std::string candidate;
    std::string mid;
    int mline_index = 0;
  };
  std::mutex pending_ice_mutex_;
  std::vector<PendingIceCandidate> pending_ice_;
  std::atomic<bool> remote_description_ready_{false};
};

bool WebRtcReceiver::Impl::Start(const std::vector<IceServerConfig>& ice_servers, bool enable_audio,
                                 WebRtcCallbacks callbacks, std::string* error) {
  callbacks_ = std::move(callbacks);
  audio_enabled_ = enable_audio;
  video_sink_.SetDecodeTimeSource(decode_ms_source_);
  {
    // 必须在创建 PeerConnection 之前写入，配置里的 ICE servers 只在建链时生效。
    std::lock_guard<std::mutex> lock(ice_mutex_);
    ice_server_configs_ = ice_servers;
  }
  video_sink_.SetCallback([this](DecodedFrame&& frame) {
    last_video_width_.store(frame.width);
    last_video_height_.store(frame.height);
    if (callbacks_.on_frame) callbacks_.on_frame(std::move(frame));
  });

  // 与 agent 侧一致：显式创建并启动 network/worker/signaling 线程，工厂不接管线程生命周期。
  network_thread_ = rtc::Thread::CreateWithSocketServer();
  worker_thread_ = rtc::Thread::Create();
  signaling_thread_ = rtc::Thread::Create();
  if (!network_thread_ || !worker_thread_ || !signaling_thread_) {
    if (error) *error = "创建 WebRTC 线程失败（内存不足）";
    Stop();
    return false;
  }
  // 先标记，后面任一步失败都由 Stop 统一回收（Stop 对未启动的线程是安全的）。
  threads_started_ = true;
  if (!network_thread_->Start() || !worker_thread_->Start() || !signaling_thread_->Start()) {
    if (error) *error = "启动 WebRTC 线程失败";
    Stop();
    return false;
  }

  auto decoder_factory = std::unique_ptr<webrtc::VideoDecoderFactory>(
      new H264DecoderFactory([this](const std::string& name) {
        if (callbacks_.on_decoder) callbacks_.on_decoder(name);
      }, decode_ms_source_, [this]() {
        if (callbacks_.on_keyframe_needed) callbacks_.on_keyframe_needed();
      }));
  auto encoder_factory = webrtc::CreateBuiltinVideoEncoderFactory();
  // default_adm 传 nullptr：由 libwebrtc 创建默认 WASAPI 音频设备（接收端远端音轨自动播放）。
  peer_connection_factory_ = webrtc::CreatePeerConnectionFactory(
      network_thread_.get(), worker_thread_.get(), signaling_thread_.get(),
      /*default_adm=*/nullptr, webrtc::CreateBuiltinAudioEncoderFactory(),
      webrtc::CreateBuiltinAudioDecoderFactory(), std::move(encoder_factory),
      std::move(decoder_factory), /*audio_mixer=*/nullptr, /*audio_processing=*/nullptr);
  if (!peer_connection_factory_) {
    if (error) *error = "CreatePeerConnectionFactory 失败";
    Stop();
    return false;
  }

  webrtc::PeerConnectionInterface::RTCConfiguration configuration;
  configuration.sdp_semantics = webrtc::SdpSemantics::kUnifiedPlan;
  configuration.continual_gathering_policy =
      webrtc::PeerConnectionInterface::GATHER_CONTINUALLY;
  {
    std::lock_guard<std::mutex> lock(ice_mutex_);
    for (const IceServerConfig& server_config : ice_server_configs_) {
      webrtc::PeerConnectionInterface::IceServer server;
      server.urls = server_config.urls;
      if (!server_config.username.empty()) server.username = server_config.username;
      if (!server_config.credential.empty()) server.password = server_config.credential;
      configuration.servers.push_back(server);
    }
  }

  // PeerConnection 在 signaling 线程创建，避免工厂内部的线程断言（与 agent 侧一致）。
  bool created = false;
  std::string pc_error;
  signaling_thread_->Invoke<void>(RTC_FROM_HERE, [&]() {
    webrtc::PeerConnectionDependencies dependencies(this);
    auto result = peer_connection_factory_->CreatePeerConnectionOrError(
        configuration, std::move(dependencies));
    if (!result.ok()) {
      pc_error = result.error().message();
      return;
    }
    peer_connection_ = result.value();
    if (!peer_connection_) {
      pc_error = "CreatePeerConnectionOrError 返回空指针";
      return;
    }
    created = true;
  });
  if (!created) {
    if (error) *error = "CreatePeerConnection 失败：" + pc_error;
    Stop();
    return false;
  }

  stats_callback_ = rtc::make_ref_counted<StatsCollector>(
      [this](const webrtc::RTCStatsReport& report) { OnStats(report); });

  CG_LOG_INFO("WebRTC PeerConnection 已创建（session=%s，Unified Plan）", session_id_.c_str());
  if (callbacks_.on_state) callbacks_.on_state("WebRTC 等待 offer");
  return true;
}

void WebRtcReceiver::Impl::Stop() {
  {
    std::lock_guard<std::mutex> lock(pending_ice_mutex_);
    pending_ice_.clear();
    remote_description_ready_.store(false);
  }
  {
    std::lock_guard<std::mutex> lock(channel_mutex_);
    if (reliable_channel_) {
      reliable_channel_->UnregisterObserver();
      reliable_channel_ = nullptr;
    }
    if (fast_channel_) {
      fast_channel_->UnregisterObserver();
      fast_channel_ = nullptr;
    }
    other_channels_.clear();
  }
  input_channel_ready_.store(false);

  if (video_track_) {
    video_track_->RemoveSink(&video_sink_);
    video_track_ = nullptr;
  }
  if (audio_track_) {
    audio_track_->set_enabled(false);
    audio_track_ = nullptr;
  }

  // 关闭 PeerConnection、停止线程都必须在 signaling 线程上做，否则会触发线程断言。
  if (threads_started_ && signaling_thread_ && peer_connection_) {
    signaling_thread_->Invoke<void>(RTC_FROM_HERE, [this]() {
      if (peer_connection_) {
        peer_connection_->Close();
        peer_connection_ = nullptr;
      }
    });
  } else {
    peer_connection_ = nullptr;
  }
  stats_callback_ = nullptr;
  peer_connection_factory_ = nullptr;

  if (threads_started_) {
    if (signaling_thread_) signaling_thread_->Stop();
    if (worker_thread_) worker_thread_->Stop();
    if (network_thread_) network_thread_->Stop();
    threads_started_ = false;
  }
  signaling_thread_.reset();
  worker_thread_.reset();
  network_thread_.reset();
}

void WebRtcReceiver::Impl::SendSignal(const std::string& json) {
  if (callbacks_.send_signal) callbacks_.send_signal(json);
}

void WebRtcReceiver::Impl::OnDataChannel(
    rtc::scoped_refptr<webrtc::DataChannelInterface> data_channel) {
  if (!data_channel) return;
  const std::string label = data_channel->label();
  CG_LOG_INFO("收到 agent DataChannel：%s", label.c_str());
  // 约定：DataChannel 由 agent 创建（input 可靠 / input-fast 不可靠），
  // 播放端只在 ondatachannel 里接收，不主动 createDataChannel。
  // 未知 label：保留通道（不关闭、不丢），只记日志，避免 agent 扩展通道时被误关。
  rtc::scoped_refptr<webrtc::DataChannelInterface> replaced;
  bool adopted = false;
  if (label == "input" || label == "input-fast") {
    std::lock_guard<std::mutex> lock(channel_mutex_);
    if (label == "input") {
      replaced = reliable_channel_;
      reliable_channel_ = data_channel;
    } else {
      replaced = fast_channel_;
      fast_channel_ = data_channel;
    }
    adopted = true;
  } else {
    std::lock_guard<std::mutex> lock(channel_mutex_);
    other_channels_.push_back(data_channel);
  }
  if (adopted) {
    if (replaced && replaced.get() != data_channel.get()) {
      replaced->UnregisterObserver();
    }
    // RegisterObserver 可能同步触发 OnStateChange，不能在持锁时调用。
    data_channel->RegisterObserver(this);
  } else {
    CG_LOG_WARN("收到未知 label 的 DataChannel：%s（保留但不用于输入）", label.c_str());
  }
}

void WebRtcReceiver::Impl::OnStateChange() {
  rtc::scoped_refptr<webrtc::DataChannelInterface> reliable;
  rtc::scoped_refptr<webrtc::DataChannelInterface> fast;
  {
    std::lock_guard<std::mutex> lock(channel_mutex_);
    reliable = reliable_channel_;
    fast = fast_channel_;
  }
  const bool reliable_open =
      reliable && reliable->state() == webrtc::DataChannelInterface::kOpen;
  const bool fast_open = fast && fast->state() == webrtc::DataChannelInterface::kOpen;
  const bool ready = reliable_open || fast_open;
  if (ready && !input_channel_ready_.exchange(true)) {
    CG_LOG_INFO("输入 DataChannel 已就绪（input=%s，input-fast=%s）",
                reliable_open ? "open" : "未打开", fast_open ? "open" : "未打开");
  } else if (!ready) {
    input_channel_ready_.store(false);
  }
}

void WebRtcReceiver::Impl::OnIceConnectionChange(
    webrtc::PeerConnectionInterface::IceConnectionState new_state) {
  // 用数值映射，避免不同 milestone 的枚举命名差异（kNew/kIceConnectionNew）。
  const int state = static_cast<int>(new_state);
  const char* text = "ICE 未知状态";
  switch (state) {
    case 0: text = "ICE 新建"; break;
    case 1: text = "ICE 检查中"; break;
    case 2: text = "ICE 已连接"; break;
    case 3: text = "ICE 完成"; break;
    case 4: text = "ICE 失败"; break;
    case 5: text = "ICE 断开"; break;
    case 6: text = "ICE 关闭"; break;
    default: break;
  }
  CG_LOG_INFO("ICE 连接状态：%s（%d）", text, state);
  const bool connected = state == 2 || state == 3;  // connected / completed
  if (callbacks_.on_ice_connected) callbacks_.on_ice_connected(connected);
  if (callbacks_.on_state) callbacks_.on_state(text);
  // failed（4）表示 ICE 已不可能自行恢复：通知 App 清理 PeerConnection、等 agent 的新 offer。
  // disconnected（5）常是短暂抖动，libwebrtc 会自行恢复，不当作致命错误。
  if (state == 4 && callbacks_.on_ice_failed) callbacks_.on_ice_failed();
}

void WebRtcReceiver::Impl::OnIceCandidate(const webrtc::IceCandidateInterface* candidate) {
  if (candidate == nullptr) return;
  std::string sdp;
  if (!candidate->ToString(&sdp)) return;
  const std::string mid = candidate->sdp_mid();
  char index_buffer[32] = {};
  snprintf(index_buffer, sizeof(index_buffer), "%d", candidate->sdp_mline_index());
  SendSignal(std::string("{\"type\":\"ice\",\"candidate\":") + json::Quote(sdp) +
             ",\"sdpMid\":" + json::Quote(mid) + ",\"sdpMLineIndex\":" + index_buffer + "}");
}

void WebRtcReceiver::Impl::OnAddTrack(
    rtc::scoped_refptr<webrtc::RtpReceiverInterface> receiver,
    const std::vector<rtc::scoped_refptr<webrtc::MediaStreamInterface>>& streams) {
  (void)streams;
  if (!receiver) return;
  AttachRemoteTrack(receiver->track());
}

void WebRtcReceiver::Impl::OnTrack(
    rtc::scoped_refptr<webrtc::RtpTransceiverInterface> transceiver) {
  if (!transceiver) return;
  auto receiver = transceiver->receiver();
  if (!receiver) return;
  AttachRemoteTrack(receiver->track());
}

void WebRtcReceiver::Impl::AttachRemoteTrack(
    rtc::scoped_refptr<webrtc::MediaStreamTrackInterface> track) {
  if (!track) return;
  if (track->kind() == webrtc::MediaStreamTrackInterface::kVideoKind) {
    auto video_track = rtc::scoped_refptr<webrtc::VideoTrackInterface>(
        static_cast<webrtc::VideoTrackInterface*>(track.get()));
    video_track_ = video_track;
    video_track_->AddOrUpdateSink(&video_sink_, rtc::VideoSinkWants());
    CG_LOG_INFO("已挂载远端视频轨：%s", track->id().c_str());
    if (callbacks_.on_state) callbacks_.on_state("WebRTC 已连接，等待首帧");
  } else if (track->kind() == webrtc::MediaStreamTrackInterface::kAudioKind) {
    auto audio_track = rtc::scoped_refptr<webrtc::AudioTrackInterface>(
        static_cast<webrtc::AudioTrackInterface*>(track.get()));
    audio_track->set_enabled(audio_enabled_);
    audio_track_ = audio_track;
    if (audio_enabled_) {
      CG_LOG_INFO("已挂载远端音频轨：%s（由 libwebrtc 内置 ADM 播放）", track->id().c_str());
    } else {
      CG_LOG_INFO("已挂载远端音频轨：%s（--no-audio，已静音）", track->id().c_str());
    }
  }
}

void WebRtcReceiver::Impl::ApplyRemoteDescription(
    std::unique_ptr<webrtc::SessionDescriptionInterface> description,
    std::function<void()> on_success) {
  if (!peer_connection_) return;
  auto observer = rtc::make_ref_counted<SetSdpObserver>(
      [this, on_success]() {
        // 远端描述已生效：offer 之前到达的 ICE 候选现在可以 AddIceCandidate 了，统一补交。
        remote_description_ready_.store(true);
        FlushPendingIce();
        if (on_success) on_success();
      },
      [this](const std::string& message) {
        CG_LOG_ERROR("SetRemoteDescription 失败：%s", message.c_str());
        // 协商失败不能只写日志：否则界面一直停在“等待 offer”，用户误以为对端没发。
        if (callbacks_.on_state) callbacks_.on_state("WebRTC 协商失败：" + message);
      });
  peer_connection_->SetRemoteDescription(observer.get(), description.release());
}

void WebRtcReceiver::Impl::HandleOffer(const std::string& sdp) {
  if (!signaling_thread_ || !peer_connection_) {
    CG_LOG_WARN("收到 offer，但 PeerConnection 尚未创建");
    return;
  }
  std::string parse_error_text;
  bool parsed = false;
  // SDP 操作统一在 signaling 线程执行（与 agent 侧一致，避免工厂线程断言）。
  signaling_thread_->Invoke<void>(RTC_FROM_HERE, [&]() {
    webrtc::SdpParseError parse_error;
    std::unique_ptr<webrtc::SessionDescriptionInterface> description(
        webrtc::CreateSessionDescription(webrtc::SdpType::kOffer, sdp, &parse_error));
    if (!description) {
      parse_error_text = parse_error.description + "（行：" + parse_error.line + "）";
      return;
    }
    parsed = true;
    // 新 offer 落地前，后续 trickle 的候选要重新入队，等 SetRemoteDescription 成功后再补交。
    remote_description_ready_.store(false);
    CG_LOG_INFO("收到 agent offer，创建 answer");
    ApplyRemoteDescription(std::move(description), [this]() { CreateAnswer(); });
  });
  if (!parsed) CG_LOG_ERROR("解析 offer 失败：%s", parse_error_text.c_str());
}

void WebRtcReceiver::Impl::HandleAnswer(const std::string& sdp) {
  if (!signaling_thread_ || !peer_connection_) return;
  std::string parse_error_text;
  bool parsed = false;
  signaling_thread_->Invoke<void>(RTC_FROM_HERE, [&]() {
    webrtc::SdpParseError parse_error;
    std::unique_ptr<webrtc::SessionDescriptionInterface> description(
        webrtc::CreateSessionDescription(webrtc::SdpType::kAnswer, sdp, &parse_error));
    if (!description) {
      parse_error_text = parse_error.description;
      return;
    }
    parsed = true;
    remote_description_ready_.store(false);
    ApplyRemoteDescription(std::move(description), []() {
      CG_LOG_INFO("已应用远端 answer");
    });
  });
  if (!parsed) CG_LOG_ERROR("解析 answer 失败：%s", parse_error_text.c_str());
}

void WebRtcReceiver::Impl::CreateAnswer() {
  if (!peer_connection_) return;
  auto observer = rtc::make_ref_counted<CreateSdpObserver>(
      [this](webrtc::SessionDescriptionInterface* description) {
        if (description == nullptr) return;
        std::string sdp;
        description->ToString(&sdp);
        auto set_observer = rtc::make_ref_counted<SetSdpObserver>(
            [this, sdp]() {
              SendSignal(std::string("{\"type\":\"answer\",\"sdp\":") + json::Quote(sdp) +
                         "}");
              CG_LOG_INFO("已发送 WebRTC answer（%zu 字节）", sdp.size());
            },
            [](const std::string& message) {
              CG_LOG_ERROR("SetLocalDescription 失败：%s", message.c_str());
            });
        peer_connection_->SetLocalDescription(set_observer.get(), description);
      },
      [this](const std::string& message) {
        CG_LOG_ERROR("CreateAnswer 失败：%s", message.c_str());
        if (callbacks_.on_state) callbacks_.on_state("WebRTC answer 生成失败：" + message);
      });
  webrtc::PeerConnectionInterface::RTCOfferAnswerOptions options;
  peer_connection_->CreateAnswer(observer.get(), options);
}

void WebRtcReceiver::Impl::HandleRemoteIce(const std::string& candidate,
                                           const std::string& mid, int mline_index) {
  if (!signaling_thread_ || !peer_connection_ || candidate.empty()) return;
  {
    std::lock_guard<std::mutex> lock(pending_ice_mutex_);
    if (!remote_description_ready_.load()) {
      // P1：agent 的 trickle ICE 可能早于 offer 到达，此时 AddIceCandidate 必然失败。
      // 先入队，等 SetRemoteDescription 成功后由 FlushPendingIce 统一补交。
      if (pending_ice_.size() >= kMaxPendingIceCandidates) {
        pending_ice_.erase(pending_ice_.begin());
        CG_LOG_WARN("待补交的 ICE 候选超过 %zu 条，丢弃最早的一条", kMaxPendingIceCandidates);
      }
      pending_ice_.push_back(PendingIceCandidate{candidate, mid, mline_index});
      CG_LOG_INFO("远端 ICE 早于 offer 到达，先入队（当前 %zu 条）", pending_ice_.size());
      return;
    }
  }
  AddRemoteIceNow(candidate, mid, mline_index);
}

void WebRtcReceiver::Impl::AddRemoteIceNow(const std::string& candidate, const std::string& mid,
                                           int mline_index) {
  std::string parse_error_text;
  bool added = false;
  signaling_thread_->Invoke<void>(RTC_FROM_HERE, [&]() {
    if (!peer_connection_) return;
    webrtc::SdpParseError parse_error;
    std::unique_ptr<webrtc::IceCandidateInterface> ice(
        webrtc::CreateIceCandidate(mid, mline_index, candidate, &parse_error));
    if (!ice) {
      parse_error_text = parse_error.description;
      return;
    }
    added = peer_connection_->AddIceCandidate(ice.get());
  });
  if (!parse_error_text.empty()) {
    CG_LOG_WARN("解析远端 ICE 失败：%s", parse_error_text.c_str());
  } else if (!added) {
    CG_LOG_WARN("AddIceCandidate 失败（候选：%s）", candidate.c_str());
  }
}

void WebRtcReceiver::Impl::FlushPendingIce() {
  std::vector<PendingIceCandidate> pending;
  {
    std::lock_guard<std::mutex> lock(pending_ice_mutex_);
    remote_description_ready_.store(true);
    pending.swap(pending_ice_);
  }
  if (pending.empty()) return;
  CG_LOG_INFO("远端描述已就绪，补交 %zu 条早到的 ICE 候选", pending.size());
  for (const PendingIceCandidate& item : pending) {
    AddRemoteIceNow(item.candidate, item.mid, item.mline_index);
  }
}

bool WebRtcReceiver::Impl::SendInput(const void* data, size_t length, bool reliable) {
  if (data == nullptr || length == 0) return false;
  rtc::scoped_refptr<webrtc::DataChannelInterface> channel;
  {
    std::lock_guard<std::mutex> lock(channel_mutex_);
    channel = reliable ? reliable_channel_ : fast_channel_;
  }
  if (!channel || channel->state() != webrtc::DataChannelInterface::kOpen) return false;
  webrtc::DataBuffer buffer(rtc::CopyOnWriteBuffer(static_cast<const uint8_t*>(data), length), true);
  return channel->Send(buffer);
}

void WebRtcReceiver::Impl::PollStats() {
  if (!signaling_thread_ || !peer_connection_ || !stats_callback_) return;
  signaling_thread_->Invoke<void>(RTC_FROM_HERE, [this]() {
    if (peer_connection_) peer_connection_->GetStats(stats_callback_.get());
  });
}

WebRtcStatsSnapshot WebRtcReceiver::Impl::Snapshot() const {
  std::lock_guard<std::mutex> lock(stats_mutex_);
  return stats_snapshot_;
}

void WebRtcReceiver::Impl::OnStats(const webrtc::RTCStatsReport& report) {
  WebRtcStatsSnapshot snapshot = Snapshot();
  const int64_t now_us = NowUs();
  bool have_video_inbound = false;

  report.ForEach([&](const webrtc::RTCStats& stats) {
    if (std::strcmp(stats.type(), webrtc::RTCInboundRtpStreamStats::kType) == 0) {
      const auto& inbound = stats.cast_to<webrtc::RTCInboundRtpStreamStats>();
      if (!inbound.kind.is_defined() || inbound.kind.Value() != "video") return;
      have_video_inbound = true;
      if (inbound.packets_received.is_defined()) {
        snapshot.packets_received = inbound.packets_received.Value();
      }
      if (inbound.packets_lost.is_defined()) {
        const int64_t lost = static_cast<int64_t>(inbound.packets_lost.Value());
        snapshot.packets_lost = static_cast<uint64_t>(std::max<int64_t>(lost, 0));
      }
      if (inbound.jitter.is_defined()) {
        snapshot.jitter_ms = inbound.jitter.Value() * 1000.0;
      }
      if (inbound.bytes_received.is_defined()) {
        snapshot.bytes_received = inbound.bytes_received.Value();
      }
      if (inbound.frames_decoded.is_defined()) {
        snapshot.frames_decoded = inbound.frames_decoded.Value();
      }
      if (inbound.frames_dropped.is_defined()) {
        snapshot.frames_dropped = inbound.frames_dropped.Value();
      }
      if (inbound.frame_width.is_defined() && inbound.frame_width.Value() > 0) {
        snapshot.width = static_cast<int>(inbound.frame_width.Value());
      }
      if (inbound.frame_height.is_defined() && inbound.frame_height.Value() > 0) {
        snapshot.height = static_cast<int>(inbound.frame_height.Value());
      }
      return;
    }

    if (std::strcmp(stats.type(), webrtc::RTCIceCandidatePairStats::kType) == 0) {
      const auto& pair = stats.cast_to<webrtc::RTCIceCandidatePairStats>();
      const bool nominated = pair.nominated.is_defined() && pair.nominated.Value();
      if (!nominated) return;
      if (pair.current_round_trip_time.is_defined() &&
          pair.current_round_trip_time.Value() >= 0.0) {
        snapshot.rtt_ms = pair.current_round_trip_time.Value() * 1000.0;
      }
    }
  });

  const double seconds =
      last_stats_us_ == 0 ? 1.0 : static_cast<double>(now_us - last_stats_us_) / 1000000.0;
  if (have_video_inbound && seconds > 0.1) {
    if (last_bytes_received_ != 0 && snapshot.bytes_received >= last_bytes_received_) {
      snapshot.bitrate_kbps =
          static_cast<double>(snapshot.bytes_received - last_bytes_received_) * 8.0 / 1000.0 /
          seconds;
    }
    last_bytes_received_ = snapshot.bytes_received;
  }

  const uint64_t total_packets = snapshot.packets_received + snapshot.packets_lost;
  snapshot.fraction_lost =
      total_packets == 0 ? 0.0
                         : static_cast<double>(snapshot.packets_lost) /
                               static_cast<double>(total_packets);
  snapshot.valid = have_video_inbound;
  snapshot.codec = "H264";
  if (snapshot.width == 0) snapshot.width = last_video_width_.load();
  if (snapshot.height == 0) snapshot.height = last_video_height_.load();

  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    stats_snapshot_ = snapshot;
  }

  // 丢包增长：libwebrtc 接收端会自动发 PLI/NACK；这里再通过信令请求一次 IDR，
  // 兼容 agent 侧显式处理 request-keyframe，且 1 秒节流避免拥塞时雪崩。
  if (snapshot.packets_lost > last_packets_lost_) {
    if (now_us - last_keyframe_request_us_ > 1000000) {
      last_keyframe_request_us_ = now_us;
      CG_LOG_WARN("WebRTC 检测到丢包（累计 %llu，丢包率 %.2f%%），请求关键帧/PLI",
                  static_cast<unsigned long long>(snapshot.packets_lost),
                  snapshot.fraction_lost * 100.0);
      if (callbacks_.on_keyframe_needed) callbacks_.on_keyframe_needed();
    }
  }
  last_packets_lost_ = snapshot.packets_lost;
  last_stats_us_ = now_us;
}

// ---------------------------------------------------------------------------
// WebRtcReceiver 转发
// ---------------------------------------------------------------------------

WebRtcReceiver::WebRtcReceiver() = default;
WebRtcReceiver::~WebRtcReceiver() = default;

bool WebRtcReceiver::Start(const std::string& session_id,
                           const std::vector<IceServerConfig>& ice_servers,
                           bool enable_audio, WebRtcCallbacks callbacks, std::string* error) {
  impl_.reset(new Impl(session_id));
  if (!impl_->Start(ice_servers, enable_audio, std::move(callbacks), error)) {
    impl_.reset();
    return false;
  }
  return true;
}

void WebRtcReceiver::Stop() {
  if (impl_) {
    impl_->Stop();
    impl_.reset();
  }
}

void WebRtcReceiver::HandleOffer(const std::string& sdp) {
  if (impl_) impl_->HandleOffer(sdp);
}

void WebRtcReceiver::HandleAnswer(const std::string& sdp) {
  if (impl_) impl_->HandleAnswer(sdp);
}

void WebRtcReceiver::HandleRemoteIce(const std::string& candidate, const std::string& mid,
                                     int mline_index) {
  if (impl_) impl_->HandleRemoteIce(candidate, mid, mline_index);
}

void WebRtcReceiver::SetIceServers(const std::vector<IceServerConfig>& servers) {
  if (impl_) impl_->SetIceServers(servers);
}

bool WebRtcReceiver::SendInput(const void* data, size_t length, bool reliable) {
  return impl_ ? impl_->SendInput(data, length, reliable) : false;
}

void WebRtcReceiver::PollStats() {
  if (impl_) impl_->PollStats();
}

WebRtcStatsSnapshot WebRtcReceiver::Snapshot() const {
  return impl_ ? impl_->Snapshot() : WebRtcStatsSnapshot{};
}

}  // namespace cg

#else  // CG_ENABLE_WEBRTC

// 未启用 WebRTC 时不会编译本文件（CMake 条件编译）；这里保留空实现，
// 便于手动把本文件加进工程但关掉开关时仍能链接。
#include <string>

namespace cg {

class WebRtcReceiver::Impl {};

WebRtcReceiver::WebRtcReceiver() = default;
WebRtcReceiver::~WebRtcReceiver() = default;

bool WebRtcReceiver::Start(const std::string&, const std::vector<IceServerConfig>&, bool,
                           WebRtcCallbacks, std::string* error) {
  if (error) *error = "构建时未启用 libwebrtc（-DCG_ENABLE_WEBRTC=OFF 或未找到库）";
  return false;
}
void WebRtcReceiver::Stop() {}
void WebRtcReceiver::HandleOffer(const std::string&) {}
void WebRtcReceiver::HandleAnswer(const std::string&) {}
void WebRtcReceiver::HandleRemoteIce(const std::string&, const std::string&, int) {}
void WebRtcReceiver::SetIceServers(const std::vector<IceServerConfig>&) {}
bool WebRtcReceiver::SendInput(const void*, size_t, bool) { return false; }
void WebRtcReceiver::PollStats() {}
WebRtcStatsSnapshot WebRtcReceiver::Snapshot() const { return WebRtcStatsSnapshot{}; }

}  // namespace cg

#endif  // CG_ENABLE_WEBRTC
