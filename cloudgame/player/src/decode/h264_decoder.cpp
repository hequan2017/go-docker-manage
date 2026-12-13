#include "decode/h264_decoder.h"

#include <algorithm>
#include <cerrno>
#include <cstdarg>
#include <cstring>
#include <string>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/frame.h>
#include <libavutil/hwcontext.h>
#include <libavutil/imgutils.h>
#include <libavutil/pixfmt.h>
#include <libavutil/version.h>
#include <libswscale/swscale.h>
}

#include "util/clock.h"
#include "util/log.h"

namespace cg {
namespace {

// 把 FFmpeg 内部日志接到 player.log，避免直接刷到控制台丢失。
void AvLogCallback(void* /*context*/, int level, const char* format, va_list args) {
  if (level > AV_LOG_WARNING) return;
  char buffer[1024] = {};
  vsnprintf(buffer, sizeof(buffer), format, args);
  size_t length = strlen(buffer);
  while (length > 0 && (buffer[length - 1] == '\n' || buffer[length - 1] == '\r')) {
    buffer[--length] = '\0';
  }
  LogWrite(level <= AV_LOG_ERROR ? "ERROR" : "WARN", "ffmpeg: %s", buffer);
}

// 连续失败多少次后放弃硬解、切软解。取 3 与 README 的“连续 3 次”一致。
constexpr int kConsecutiveErrorThreshold = 3;

// 硬解时从候选像素格式里挑 D3D11；其余情况交给 FFmpeg 默认选择。
AVPixelFormat SelectHardwareFormat(AVCodecContext* /*context*/, const AVPixelFormat* formats) {
  for (const AVPixelFormat* format = formats; *format != AV_PIX_FMT_NONE; ++format) {
    if (*format == AV_PIX_FMT_D3D11) return *format;
  }
  return formats[0];
}

}  // namespace

H264Decoder::H264Decoder() = default;

H264Decoder::~H264Decoder() { CloseCodec(); }

void H264Decoder::Close() { CloseCodec(); }

void H264Decoder::CloseCodec() {
  if (frame_ != nullptr) av_frame_free(&frame_);
  if (software_frame_ != nullptr) av_frame_free(&software_frame_);
  if (scaler_ != nullptr) {
    sws_freeContext(scaler_);
    scaler_ = nullptr;
  }
  if (packet_ != nullptr) av_packet_free(&packet_);
  if (context_ != nullptr) avcodec_free_context(&context_);
  scaler_width_ = 0;
  scaler_height_ = 0;
  scaler_format_ = -1;
  hardware_ = false;
  consecutive_errors_ = 0;
  pts_ = 0;
  name_ = "h264(未初始化)";
}

bool H264Decoder::Init(int width, int height, std::string* error) {
  static bool logging_initialized = false;
  if (!logging_initialized) {
    logging_initialized = true;
    av_log_set_level(AV_LOG_WARNING);
    av_log_set_callback(AvLogCallback);
  }

  hint_width_ = width;
  hint_height_ = height;
  if (error != nullptr) error->clear();

  if (OpenCodec(true, error)) {
    CG_LOG_INFO("H.264 解码器初始化：%s（提示分辨率 %dx%d）", name_.c_str(), width, height);
    return true;
  }

  if (!OpenCodec(false, error)) {
    if (error != nullptr) *error = "H.264 解码器初始化失败：硬解与软解均不可用";
    return false;
  }
  CG_LOG_WARN("D3D11VA 不可用，已回退 FFmpeg 软解");
  CG_LOG_INFO("H.264 解码器初始化：%s（提示分辨率 %dx%d）", name_.c_str(), width, height);
  return true;
}

bool H264Decoder::OpenCodec(bool prefer_hardware, std::string* error) {
  CloseCodec();

  const AVCodec* codec = avcodec_find_decoder(AV_CODEC_ID_H264);
  if (codec == nullptr) {
    if (error != nullptr) *error = "FFmpeg 未提供 H.264 解码器";
    return false;
  }

  context_ = avcodec_alloc_context3(codec);
  if (context_ == nullptr) {
    if (error != nullptr) *error = "avcodec_alloc_context3 失败";
    return false;
  }
  context_->thread_count = prefer_hardware ? 1 : 0;  // 硬解单线程更稳，软解自动多线程
  context_->flags |= AV_CODEC_FLAG_LOW_DELAY;
  context_->flags2 |= AV_CODEC_FLAG2_FAST;
  context_->pkt_timebase = AVRational{1, 1000000};

  if (prefer_hardware) {
    AVBufferRef* device = nullptr;
    const int result =
        av_hwdevice_ctx_create(&device, AV_HWDEVICE_TYPE_D3D11VA, nullptr, nullptr, 0);
    if (result < 0) {
      CG_LOG_WARN("创建 D3D11VA 解码设备失败（FFmpeg 错误码 %d），尝试软解", result);
      avcodec_free_context(&context_);
      return false;
    }
    context_->hw_device_ctx = device;  // 引用交给 context，释放由 avcodec_free_context 负责
    context_->get_format = SelectHardwareFormat;
  }

  const int opened = avcodec_open2(context_, codec, nullptr);
  if (opened < 0) {
    CG_LOG_WARN("打开 H.264 解码器失败（FFmpeg 错误码 %d，硬件=%s）", opened,
                prefer_hardware ? "是" : "否");
    CloseCodec();
    return false;
  }

  frame_ = av_frame_alloc();
  if (frame_ == nullptr) {
    CloseCodec();
    if (error != nullptr) *error = "av_frame_alloc 失败";
    return false;
  }

  hardware_ = prefer_hardware;
  name_ = prefer_hardware ? "h264(d3d11va)" : "h264(软解)";
  return true;
}

void H264Decoder::Reset() {
  if (context_ != nullptr) avcodec_flush_buffers(context_);
  consecutive_errors_ = 0;
}

bool H264Decoder::Decode(const uint8_t* data, size_t length, int64_t recv_us, bool keyframe,
                         std::vector<DecodedFrame>* frames, std::string* error) {
  if (context_ == nullptr) {
    if (error != nullptr) *error = "解码器未初始化";
    return false;
  }
  if (frames == nullptr) return false;
  if (data == nullptr || length == 0) return true;

  if (packet_ == nullptr) {
    packet_ = av_packet_alloc();
    if (packet_ == nullptr) {
      if (error != nullptr) *error = "av_packet_alloc 失败";
      return false;
    }
  }
  av_packet_unref(packet_);

  const int allocated = av_new_packet(packet_, static_cast<int>(length));
  if (allocated < 0) {
    if (error != nullptr) *error = "av_new_packet 失败：" + std::to_string(allocated);
    return false;
  }
  memcpy(packet_->data, data, length);
  packet_->pts = pts_++;
  packet_->dts = packet_->pts;
  packet_->flags = keyframe ? AV_PKT_FLAG_KEY : 0;

  const int64_t start_us = NowUs();
  int result = avcodec_send_packet(context_, packet_);
  if (result == AVERROR(EAGAIN)) {
    // 解码器还有输出没取完，先排空再重发当前包
    if (!DrainFrames(recv_us, frames, error)) {
      const int fallback = FallbackToSoftware(data, length, recv_us, keyframe, frames, error);
      if (fallback >= 0) return fallback == 1;
      return false;
    }
    result = avcodec_send_packet(context_, packet_);
  }

  if (result < 0 && result != AVERROR_EOF) {
    ++consecutive_errors_;
    const int fallback = FallbackToSoftware(data, length, recv_us, keyframe, frames, error);
    if (fallback >= 0) return fallback == 1;
    if (error != nullptr) *error = "avcodec_send_packet 失败：" + std::to_string(result);
    return false;
  }

  if (!DrainFrames(recv_us, frames, error)) {
    // D3D11VA 实际更常见的失败点是取帧（receive_frame / 回读），
    // 旧实现只在 send_packet 失败时累加并触发回退，导致“连续 3 次失败自动软解”永远不生效。
    const int fallback = FallbackToSoftware(data, length, recv_us, keyframe, frames, error);
    if (fallback >= 0) return fallback == 1;
    return false;
  }

  // 只有“送入 + 取出”整包都成功才清空计数：若在 send 成功后立刻清零，
  // 每帧一次的成功会把连续取帧失败打断，同样永远到不了回退阈值。
  consecutive_errors_ = 0;

  const double decode_ms = static_cast<double>(NowUs() - start_us) / 1000.0;
  for (DecodedFrame& frame : *frames) {
    if (frame.decode_ms <= 0.0) frame.decode_ms = decode_ms;
  }
  return true;
}

int H264Decoder::FallbackToSoftware(const uint8_t* data, size_t length, int64_t recv_us,
                                    bool keyframe, std::vector<DecodedFrame>* frames,
                                    std::string* error) {
  if (!hardware_ || consecutive_errors_ < kConsecutiveErrorThreshold) return -1;
  CG_LOG_WARN("D3D11VA 连续解码失败 %d 次，回退 FFmpeg 软解", consecutive_errors_);
  // 丢弃本次失败前已解出的帧：切软解后重解同一包，保留旧输出会造成重复/错序。
  frames->clear();
  std::string fallback_error;
  if (!OpenCodec(false, &fallback_error)) {
    if (error != nullptr) *error = "硬解连续失败，软解初始化也失败：" + fallback_error;
    return 0;
  }
  CG_LOG_INFO("已切换到软解：%s", name_.c_str());
  // OpenCodec 成功后 hardware_ 已为 false，递归最多一层，不会反复回退。
  return Decode(data, length, recv_us, keyframe, frames, error) ? 1 : 0;
}

bool H264Decoder::DrainFrames(int64_t recv_us, std::vector<DecodedFrame>* frames,
                              std::string* error) {
  while (true) {
    const int result = avcodec_receive_frame(context_, frame_);
    if (result == AVERROR(EAGAIN) || result == AVERROR_EOF) return true;
    if (result < 0) {
      ++consecutive_errors_;
      if (error != nullptr) *error = "avcodec_receive_frame 失败：" + std::to_string(result);
      return false;
    }

    DecodedFrame decoded;
    if (!ConvertFrame(frame_, recv_us, &decoded, error)) {
      // 回读/格式转换失败（D3D11VA 的常见失败点之一）也要计入连续失败，
      // 否则硬解回读一直失败时永远不会触发软解回退。
      ++consecutive_errors_;
      av_frame_unref(frame_);
      return false;
    }
    // FFmpeg 6.1 起 AVFrame.key_frame 已废弃，改用 AV_FRAME_FLAG_KEY；
    // README 要求 FFmpeg 7（libavutil 59），那里旧字段可能已被移除，直接访问会编不过。
#if LIBAVUTIL_VERSION_INT >= AV_VERSION_INT(58, 29, 100)
    decoded.keyframe = (frame_->flags & AV_FRAME_FLAG_KEY) != 0;
#else
    decoded.keyframe = frame_->key_frame != 0;
#endif
    decoded.recv_us = recv_us;
    frames->push_back(std::move(decoded));
    av_frame_unref(frame_);
  }
}

bool H264Decoder::ConvertFrame(AVFrame* frame, int64_t recv_us, DecodedFrame* out,
                               std::string* error) {
  AVFrame* source = frame;

  if (frame->format == AV_PIX_FMT_D3D11) {
    if (software_frame_ == nullptr) software_frame_ = av_frame_alloc();
    if (software_frame_ == nullptr) {
      if (error != nullptr) *error = "av_frame_alloc 失败（硬解回读）";
      return false;
    }
    av_frame_unref(software_frame_);
    const int transferred = av_hwframe_transfer_data(software_frame_, frame, 0);
    if (transferred < 0) {
      if (error != nullptr) *error = "D3D11 帧回读失败：" + std::to_string(transferred);
      return false;
    }
    source = software_frame_;
  }

  const int width = source->width;
  const int height = source->height;
  if (width <= 0 || height <= 0) {
    if (error != nullptr) *error = "解码帧尺寸非法";
    return false;
  }
  if ((width % 2) != 0 || (height % 2) != 0) {
    if (error != nullptr) *error = "4:2:0 解码帧宽高必须为偶数";
    return false;
  }

  const size_t y_size = static_cast<size_t>(width) * static_cast<size_t>(height);
  auto buffer = std::make_shared<std::vector<uint8_t>>(y_size + y_size / 2);
  const AVPixelFormat format = static_cast<AVPixelFormat>(source->format);

  if (format == AV_PIX_FMT_NV12) {
    // 已经是 NV12：只做行拷贝去掉 stride 对齐填充
    for (int row = 0; row < height; ++row) {
      memcpy(buffer->data() + static_cast<size_t>(row) * static_cast<size_t>(width),
             source->data[0] + static_cast<size_t>(row) * static_cast<size_t>(source->linesize[0]),
             static_cast<size_t>(width));
    }
    for (int row = 0; row < height / 2; ++row) {
      memcpy(buffer->data() + y_size + static_cast<size_t>(row) * static_cast<size_t>(width),
             source->data[1] + static_cast<size_t>(row) * static_cast<size_t>(source->linesize[1]),
             static_cast<size_t>(width));
    }
  } else {
    if (!EnsureScaler(width, height, static_cast<int>(format), error)) return false;
    uint8_t* destination[4] = {buffer->data(), buffer->data() + y_size, nullptr, nullptr};
    int destination_stride[4] = {width, width, 0, 0};
    const int scaled = sws_scale(scaler_, source->data, source->linesize, 0, height, destination,
                                 destination_stride);
    if (scaled <= 0) {
      if (error != nullptr) *error = "sws_scale 转 NV12 失败";
      return false;
    }
  }

  out->width = width;
  out->height = height;
  out->nv12 = std::move(buffer);
  out->recv_us = recv_us;
  return true;
}

bool H264Decoder::EnsureScaler(int width, int height, int source_format, std::string* error) {
  if (scaler_ != nullptr && scaler_width_ == width && scaler_height_ == height &&
      scaler_format_ == source_format) {
    return true;
  }
  if (scaler_ != nullptr) {
    sws_freeContext(scaler_);
    scaler_ = nullptr;
  }
  scaler_ = sws_getContext(width, height, static_cast<AVPixelFormat>(source_format), width, height,
                           AV_PIX_FMT_NV12, SWS_BILINEAR, nullptr, nullptr, nullptr);
  if (scaler_ == nullptr) {
    if (error != nullptr) *error = "sws_getContext 创建 NV12 转换器失败";
    return false;
  }
  scaler_width_ = width;
  scaler_height_ = height;
  scaler_format_ = source_format;
  return true;
}

}  // namespace cg
