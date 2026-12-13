// webrtc::VideoEncoder 适配器：内部仍是 NvencCore（FFmpeg h264_nvenc）。
// - InitEncode：按 WebRTC 下发的分辨率/帧率/码率创建 NVENC；分辨率变化时重建
// - SetRates：改码率/帧率（FFmpeg 封装不支持热改码率，内部标记重建）
// - Encode：从帧缓冲取 NV12（D3D11 纹理回读 / CPU NV12 / I420 转换），输出 Annex-B
// - PLI/FIR：WebRTC 通过 frame_types=key 触发，内部置 ForceKeyframe
#pragma once

#include <atomic>
#include <cstdint>
#include <memory>
#include <mutex>
#include <string>
#include <vector>

#include "api/video_codecs/video_codec.h"
#include "api/video_codecs/video_encoder.h"
#include "api/video_codecs/video_encoder_factory.h"
#include "encode/nvenc_core.h"

namespace cg {

// 编码器统计（跨线程读取，供 transport 组 stats）
struct EncoderCounters {
  std::atomic<uint64_t> frames{0};
  std::atomic<uint64_t> bytes{0};
  std::atomic<uint64_t> keyframes{0};
  std::atomic<uint64_t> encode_us{0};
  std::atomic<uint64_t> samples{0};
};

class NvencVideoEncoder;

// 活动编码器登记表：transport 用它触发 IDR 或直接下达目标码率/帧率。
// 说明：正式的自适应应通过 RtpSender/transport-cc 完成，这里只是先留接口（见 README TODO）。
struct EncoderRegistry {
  std::mutex mutex;
  std::vector<NvencVideoEncoder*> encoders;
  void Add(NvencVideoEncoder* encoder);
  void Remove(NvencVideoEncoder* encoder);
  void ForceKeyframe();
  bool SetTargetRates(int bitrate_kbps, int fps);
  size_t size();
};

class NvencVideoEncoder : public webrtc::VideoEncoder {
 public:
  NvencVideoEncoder(std::shared_ptr<EncoderCounters> counters, std::shared_ptr<EncoderRegistry> registry);
  ~NvencVideoEncoder() override;

  int InitEncode(const webrtc::VideoCodec* codec_settings, const webrtc::VideoEncoder::Settings& settings) override;
  int32_t RegisterEncodeCompleteCallback(webrtc::EncodedImageCallback* callback) override;
  int32_t Release() override;
  int32_t Encode(const webrtc::VideoFrame& frame,
                 const std::vector<webrtc::VideoFrameType>* frame_types) override;
  void SetRates(const RateControlParameters& parameters) override;
  EncoderInfo GetEncoderInfo() const override;

  // transport 直接下达目标参数/请求 IDR（已加锁，可从任意线程调用）
  void ApplyTargetRates(int bitrate_kbps, int fps);
  void ForceKeyframe();

 private:
  bool EnsureEncoder(int width, int height, int fps, int bitrate_kbps, std::string* err);
  void EmitPacket(const webrtc::VideoFrame& frame, const EncodedPacket& packet);

  std::mutex mutex_;
  NvencCore core_;
  std::vector<uint8_t> nv12_;
  webrtc::EncodedImageCallback* callback_ = nullptr;
  std::shared_ptr<EncoderCounters> counters_;
  std::shared_ptr<EncoderRegistry> registry_;

  int width_ = 0;
  int height_ = 0;
  int fps_ = 60;
  int bitrate_kbps_ = 8000;
  bool logged_reopen_ = false;
};

class NvencVideoEncoderFactory : public webrtc::VideoEncoderFactory {
 public:
  NvencVideoEncoderFactory(std::shared_ptr<EncoderCounters> counters, std::shared_ptr<EncoderRegistry> registry);
  std::vector<webrtc::SdpVideoFormat> GetSupportedFormats() const override;
  std::unique_ptr<webrtc::VideoEncoder> CreateVideoEncoder(const webrtc::SdpVideoFormat& format) override;

 private:
  std::shared_ptr<EncoderCounters> counters_;
  std::shared_ptr<EncoderRegistry> registry_;
};

}  // namespace cg