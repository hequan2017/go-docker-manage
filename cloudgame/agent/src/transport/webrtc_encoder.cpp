#include "transport/webrtc_encoder.h"

#include "api/video/encoded_image.h"
#if __has_include("api/video/encoded_image_buffer.h")
#include "api/video/encoded_image_buffer.h"
#endif
#include "api/video/i420_buffer.h"

#include <algorithm>
#include <cstring>
#include <map>

#include "transport/d3d11_video_frame_buffer.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

// WebRTC 约定：0 表示成功，负数表示失败
constexpr int kCodecOk = 0;
constexpr int kCodecError = -1;

std::vector<webrtc::SdpVideoFormat> H264Formats() {
  std::vector<webrtc::SdpVideoFormat> formats;
  // 首选 High 4.2（1080p60 需要 level 4.2）；再补一个 constrained baseline 3.1 提高互操作
  formats.emplace_back("H264", std::map<std::string, std::string>{{"profile-level-id", "64002a"},
                                                                  {"level-asymmetry-allowed", "1"},
                                                                  {"packetization-mode", "1"}});
  formats.emplace_back("H264", std::map<std::string, std::string>{{"profile-level-id", "42e01f"},
                                                                  {"level-asymmetry-allowed", "1"},
                                                                  {"packetization-mode", "1"}});
  return formats;
}

}  // namespace

void EncoderRegistry::Add(NvencVideoEncoder* encoder) {
  if (!encoder) return;
  std::lock_guard<std::mutex> lock(mutex);
  encoders.push_back(encoder);
}

void EncoderRegistry::Remove(NvencVideoEncoder* encoder) {
  std::lock_guard<std::mutex> lock(mutex);
  encoders.erase(std::remove(encoders.begin(), encoders.end(), encoder), encoders.end());
}

void EncoderRegistry::ForceKeyframe() {
  std::lock_guard<std::mutex> lock(mutex);
  for (NvencVideoEncoder* encoder : encoders) {
    if (encoder) encoder->ForceKeyframe();
  }
}

bool EncoderRegistry::SetTargetRates(int bitrate_kbps, int fps) {
  std::lock_guard<std::mutex> lock(mutex);
  if (encoders.empty()) return false;
  for (NvencVideoEncoder* encoder : encoders) {
    if (encoder) encoder->ApplyTargetRates(bitrate_kbps, fps);
  }
  return true;
}

size_t EncoderRegistry::size() {
  std::lock_guard<std::mutex> lock(mutex);
  return encoders.size();
}

NvencVideoEncoder::NvencVideoEncoder(std::shared_ptr<EncoderCounters> counters,
                                     std::shared_ptr<EncoderRegistry> registry)
    : counters_(std::move(counters)), registry_(std::move(registry)) {
  if (registry_) registry_->Add(this);
}

NvencVideoEncoder::~NvencVideoEncoder() {
  if (registry_) registry_->Remove(this);
  Release();
}

void NvencVideoEncoder::ApplyTargetRates(int bitrate_kbps, int fps) {
  std::lock_guard<std::mutex> lock(mutex_);
  if (bitrate_kbps > 0) bitrate_kbps_ = bitrate_kbps;
  if (fps > 0) fps_ = fps;
  if (core_.opened()) core_.SetRates(bitrate_kbps_, fps_);
}

void NvencVideoEncoder::ForceKeyframe() {
  std::lock_guard<std::mutex> lock(mutex_);
  core_.ForceKeyframe();
}

bool NvencVideoEncoder::EnsureEncoder(int width, int height, int fps, int bitrate_kbps, std::string* err) {
  if (core_.opened() && width == width_ && height == height_) return true;

  if (core_.opened()) {
    CG_LOG_INFO("分辨率变化 %dx%d -> %dx%d，重建 NVENC", width_, height_, width, height);
    core_.Close();
  }
  NvencParams params;
  params.width = width;
  params.height = height;
  params.fps = fps > 0 ? fps : 60;
  params.bitrate_kbps = bitrate_kbps > 0 ? bitrate_kbps : 8000;
  if (!core_.Open(params, err)) return false;
  width_ = width;
  height_ = height;
  fps_ = params.fps;
  bitrate_kbps_ = params.bitrate_kbps;
  return true;
}

int NvencVideoEncoder::InitEncode(const webrtc::VideoCodec* codec_settings,
                                  const webrtc::VideoEncoder::Settings& settings) {
  std::lock_guard<std::mutex> lock(mutex_);
  if (!codec_settings) return kCodecError;

  const int width = static_cast<int>(codec_settings->width);
  const int height = static_cast<int>(codec_settings->height);
  const int fps = codec_settings->maxFramerate > 1.0 ? static_cast<int>(codec_settings->maxFramerate + 0.5) : 60;
  int bitrate_kbps = codec_settings->startBitrate > 0 ? codec_settings->startBitrate : 8000;
  // maxBitrate 是 uint32_t，和 int 直接 std::min 会推导失败（MSVC C2782 / clang 模板冲突）
  if (codec_settings->maxBitrate > 0) {
    bitrate_kbps = std::min(bitrate_kbps, static_cast<int>(codec_settings->maxBitrate));
  }

  std::string err;
  if (!EnsureEncoder(width, height, fps, bitrate_kbps, &err)) {
    CG_LOG_ERROR("WebRTC NVENC 初始化失败: %s", err.c_str());
    return kCodecError;
  }
  CG_LOG_INFO("WebRTC 编码器就绪: %s %dx%d@%d %dkbps（cores=%zu maxPayload=%d）", core_.encoder_name().c_str(), width,
              height, fps, bitrate_kbps, settings.number_of_cores, settings.max_payload_size);
  return kCodecOk;
}

int32_t NvencVideoEncoder::RegisterEncodeCompleteCallback(webrtc::EncodedImageCallback* callback) {
  std::lock_guard<std::mutex> lock(mutex_);
  callback_ = callback;
  return kCodecOk;
}

int32_t NvencVideoEncoder::Release() {
  std::lock_guard<std::mutex> lock(mutex_);
  core_.Close();
  callback_ = nullptr;
  return kCodecOk;
}

void NvencVideoEncoder::EmitPacket(const webrtc::VideoFrame& frame, const EncodedPacket& packet) {
  if (!callback_) return;

  rtc::scoped_refptr<webrtc::EncodedImageBuffer> buffer =
      webrtc::EncodedImageBuffer::Create(packet.data, packet.size);
  webrtc::EncodedImage image;
  image.SetEncodedData(buffer);
  image._encodedWidth = static_cast<uint32_t>(width_);
  image._encodedHeight = static_cast<uint32_t>(height_);
  image._frameType =
      packet.keyframe ? webrtc::VideoFrameType::kVideoFrameKey : webrtc::VideoFrameType::kVideoFrameDelta;
  image._completeFrame = true;
  image.SetRtpTimestamp(frame.rtp_timestamp());

  webrtc::CodecSpecificInfo info;
  info.codecType = webrtc::kVideoCodecH264;
  info.codecSpecific.H264.packetization_mode = webrtc::H264PacketizationMode::NonInterleaved;

  const webrtc::EncodedImageCallback::Result result = callback_->OnEncodedImage(image, &info);
  if (result.error != webrtc::EncodedImageCallback::Result::OK) {
    CG_LOG_WARN("WebRTC 编码回调返回错误: %d %s", static_cast<int>(result.error), result.detail.c_str());
  }

  if (counters_) {
    counters_->frames.fetch_add(1);
    counters_->bytes.fetch_add(packet.size);
    if (packet.keyframe) counters_->keyframes.fetch_add(1);
  }
}

int32_t NvencVideoEncoder::Encode(const webrtc::VideoFrame& frame,
                                  const std::vector<webrtc::VideoFrameType>* frame_types) {
  std::lock_guard<std::mutex> lock(mutex_);
  if (!callback_) return kCodecOk;  // 尚未注册回调：静默丢弃

  const int width = frame.width();
  const int height = frame.height();
  if (width <= 0 || height <= 0) return kCodecError;

  std::string err;
  if (!EnsureEncoder(width, height, fps_, bitrate_kbps_, &err)) {
    CG_LOG_ERROR("编码器不可用: %s", err.c_str());
    return kCodecError;
  }
  if (frame_types && !frame_types->empty() &&
      (*frame_types)[0] == webrtc::VideoFrameType::kVideoFrameKey) {
    core_.ForceKeyframe();
  }

  const rtc::scoped_refptr<webrtc::VideoFrameBuffer> buffer = frame.video_frame_buffer();
  if (!buffer) {
    CG_LOG_WARN("WebRTC 帧缺少缓冲");
    return kCodecError;
  }

  if (D3D11VideoFrameBuffer::IsInstance(buffer.get())) {
    D3D11VideoFrameBuffer* d3d = static_cast<D3D11VideoFrameBuffer*>(buffer.get());
    if (!d3d->ReadbackNv12(&nv12_, &err)) {
      CG_LOG_ERROR("D3D11 帧回读失败: %s", err.c_str());
      return kCodecError;
    }
  } else if (Nv12VideoFrameBuffer::IsInstance(buffer.get())) {
    Nv12VideoFrameBuffer* nv12_buffer = static_cast<Nv12VideoFrameBuffer*>(buffer.get());
    nv12_ = nv12_buffer->nv12();
  } else {
    rtc::scoped_refptr<webrtc::I420BufferInterface> i420 = buffer->ToI420();
    if (!i420) {
      CG_LOG_WARN("帧缓冲无法转 I420");
      return kCodecError;
    }
    if (!I420ToNv12(*i420, &nv12_)) return kCodecError;
  }

  const size_t expected = static_cast<size_t>(width_) * height_ * 3 / 2;
  if (nv12_.size() < expected) nv12_.resize(expected);

  const int64_t begin_us = win::NowUs();
  const bool ok = core_.Encode(
      nv12_.data(), nv12_.size(),
      [this, &frame](const EncodedPacket& packet) { EmitPacket(frame, packet); }, &err);
  if (!ok) {
    CG_LOG_ERROR("NVENC 编码失败: %s", err.c_str());
    return kCodecError;
  }
  if (counters_) {
    counters_->encode_us.fetch_add(static_cast<uint64_t>(win::NowUs() - begin_us));
    counters_->samples.fetch_add(1);
  }
  return kCodecOk;
}

void NvencVideoEncoder::SetRates(const RateControlParameters& parameters) {
  std::lock_guard<std::mutex> lock(mutex_);
  const uint32_t bps = parameters.bitrate.GetBitrate(0, 0);
  const int bitrate_kbps = bps > 0 ? static_cast<int>(bps / 1000) : bitrate_kbps_;
  int fps = fps_;
  if (parameters.framerate_fps > 1.0) fps = static_cast<int>(parameters.framerate_fps + 0.5);
  if (bitrate_kbps == bitrate_kbps_ && fps == fps_) return;

  bitrate_kbps_ = bitrate_kbps;
  fps_ = fps;
  if (core_.opened()) {
    core_.SetRates(bitrate_kbps, fps);
    if (!logged_reopen_) {
      CG_LOG_INFO("WebRTC SetRates: %dkbps@%dfps", bitrate_kbps, fps);
      logged_reopen_ = true;
    }
  } else {
    CG_LOG_INFO("WebRTC SetRates（编码器未启动，仅记录）: %dkbps@%dfps", bitrate_kbps, fps);
  }
}

webrtc::VideoEncoder::EncoderInfo NvencVideoEncoder::GetEncoderInfo() const {
  webrtc::VideoEncoder::EncoderInfo info;
  info.implementation_name = "cg-nvenc";
  info.is_hardware_accelerated = true;
  info.supports_native_handle = true;
  info.requested_resolution_alignment = 2;
  info.apply_rotation = false;
  return info;
}

NvencVideoEncoderFactory::NvencVideoEncoderFactory(std::shared_ptr<EncoderCounters> counters,
                                                                   std::shared_ptr<EncoderRegistry> registry)
    : counters_(std::move(counters)), registry_(std::move(registry)) {}

std::vector<webrtc::SdpVideoFormat> NvencVideoEncoderFactory::GetSupportedFormats() const { return H264Formats(); }

std::unique_ptr<webrtc::VideoEncoder> NvencVideoEncoderFactory::CreateVideoEncoder(const webrtc::SdpVideoFormat& format) {
  if (format.name != "H264") {
    CG_LOG_WARN("请求了不支持的编码格式 %s，仍按 H264/NVENC 创建", format.name.c_str());
  }
  return std::make_unique<NvencVideoEncoder>(counters_, registry_);
}

}  // namespace cg