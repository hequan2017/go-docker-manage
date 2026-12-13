// H.264 解码封装（FFmpeg avcodec）。
//
// 策略：
//   - 优先 D3D11VA 硬解（硬解帧回读到 NV12 后再交给渲染器，避免 D3D11 设备共享问题）；
//   - 硬解不可用 / 连续失败时自动回退 FFmpeg 软解；
//   - 输出统一为紧密排列的 NV12（Y 平面 + 交错 UV），渲染器只认这一种格式；
//   - 记录 decode_ms（avcodec send/receive + 格式转换），供统计叠层和 stats 上报。
//
// 输入：完整 H.264 Annex-B 访问单元（UDP 回退由分片重组得到；WebRTC 由 libwebrtc 的
// H.264 depacketizer 输出 Annex-B），不在这里做 RTP/分片解析。
#pragma once

#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>
#include <vector>

struct AVCodecContext;
struct AVFrame;
struct AVPacket;
struct SwsContext;

namespace cg {

struct DecodedFrame {
  int width = 0;
  int height = 0;
  std::shared_ptr<std::vector<uint8_t>> nv12;  // Y 平面后接 UV，行宽 = width
  bool keyframe = false;
  int64_t recv_us = 0;      // 收到压缩帧的时间（用于队列过期判断）
  double decode_ms = 0.0;   // 本次解码耗时（含格式转换）
};

class H264Decoder {
 public:
  H264Decoder();
  ~H264Decoder();

  H264Decoder(const H264Decoder&) = delete;
  H264Decoder& operator=(const H264Decoder&) = delete;

  // width/height 只是提示（SPS 里会给出真实值），可为 0。
  bool Init(int width, int height, std::string* error);

  // 输入一个完整访问单元，输出 0..N 帧（无 B 帧时通常 1 帧）。
  bool Decode(const uint8_t* data, size_t length, int64_t recv_us, bool keyframe,
              std::vector<DecodedFrame>* frames, std::string* error);

  void Reset();  // 清空解码器内部参考帧（重连/重建编码器后调用）
  void Close();

  const std::string& name() const { return name_; }
  bool hardware() const { return hardware_; }

 private:
  bool OpenCodec(bool prefer_hardware, std::string* error);
  void CloseCodec();
  // 连续失败达到阈值时切换到 FFmpeg 软解，并用软解重解当前压缩包（硬解失败的那一包）。
  // 返回 -1：未触发回退；0：已切软解但重解失败；1：已切软解且重解成功。
  int FallbackToSoftware(const uint8_t* data, size_t length, int64_t recv_us, bool keyframe,
                         std::vector<DecodedFrame>* frames, std::string* error);
  bool DrainFrames(int64_t recv_us, std::vector<DecodedFrame>* frames, std::string* error);
  bool ConvertFrame(AVFrame* frame, int64_t recv_us, DecodedFrame* out, std::string* error);
  bool EnsureScaler(int width, int height, int source_format, std::string* error);

  AVCodecContext* context_ = nullptr;
  AVPacket* packet_ = nullptr;
  AVFrame* frame_ = nullptr;           // 解码输出（可能是 D3D11 硬件帧）
  AVFrame* software_frame_ = nullptr;  // 硬解回读目标
  SwsContext* scaler_ = nullptr;
  int scaler_width_ = 0;
  int scaler_height_ = 0;
  int scaler_format_ = -1;
  int hint_width_ = 0;
  int hint_height_ = 0;
  int64_t pts_ = 0;
  bool hardware_ = false;
  int consecutive_errors_ = 0;
  std::string name_ = "h264(未初始化)";
};

}  // namespace cg
