// NVENC 编码核心：FFmpeg h264_nvenc 封装，输入 NV12，输出 Annex-B。
// 参数基线（docs/protocol.md §7）：CBR、无 B 帧、GOP=2×fps、preset p1、tune ull、
// zerolatency、delay=0、rc-lookahead=0、High profile。
// 注意：FFmpeg 的 nvenc 封装不支持运行中改码率，SetRates 通过“标记重建 + 下一帧重开”实现；
//      若要零重建需直接接 NVENC SDK（NV_ENC_RECONFIGURE_PARAMS），见 README 的 TODO。
#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <functional>
#include <string>

struct AVCodecContext;
struct AVCodec;
struct AVFrame;
struct AVPacket;

namespace cg {

struct NvencParams {
  int width = 1920;
  int height = 1080;
  int fps = 60;
  int bitrate_kbps = 15000;
  int gop_frames = 0;  // 0 表示取 2×fps
};

struct EncodedPacket {
  const uint8_t* data = nullptr;
  size_t size = 0;
  bool keyframe = false;
  int64_t pts_us = 0;
};

class NvencCore {
 public:
  using PacketCallback = std::function<void(const EncodedPacket&)>;

  NvencCore();
  ~NvencCore();

  NvencCore(const NvencCore&) = delete;
  NvencCore& operator=(const NvencCore&) = delete;

  bool Open(const NvencParams& params, std::string* err);
  void Close();
  bool opened() const { return ctx_ != nullptr; }

  // 运行中调整码率/帧率：码率变化会置重建标记，由下一次 Encode 自动重开
  bool SetRates(int bitrate_kbps, int fps);
  bool NeedsReopen() const { return reopen_needed_.load(); }

  // 编码一帧 NV12（大小必须为 width*height*3/2），每个输出包回调一次
  bool Encode(const uint8_t* nv12, size_t size, const PacketCallback& on_packet, std::string* err);
  // 冲刷编码器（停止时调用），输出剩余包
  bool Flush(const PacketCallback& on_packet, std::string* err);

  // 请求下一帧为 IDR（PLI/FIR、丢包恢复、队列丢帧时调用）
  void ForceKeyframe() { pending_idr_.store(true); }
  bool keyframe_pending() const { return pending_idr_.load(); }

  int width() const { return params_.width; }
  int height() const { return params_.height; }
  int fps() const { return params_.fps; }
  int bitrate_kbps() const { return params_.bitrate_kbps; }
  int gop_frames() const { return gop_frames_; }
  const std::string& encoder_name() const { return encoder_name_; }

  int64_t last_encode_us() const { return last_encode_us_; }
  uint64_t frames_encoded() const { return frames_encoded_; }
  uint64_t packets_encoded() const { return packets_encoded_; }
  uint64_t bytes_encoded() const { return bytes_encoded_; }

 private:
  bool OpenInternal(std::string* err);
  bool DrainPackets(const PacketCallback& on_packet, std::string* err);

  AVCodecContext* ctx_ = nullptr;
  const AVCodec* codec_ = nullptr;
  AVFrame* frame_ = nullptr;
  AVPacket* packet_ = nullptr;

  NvencParams params_;
  int gop_frames_ = 0;
  int64_t pts_us_ = 0;
  int64_t last_encode_us_ = 0;
  uint64_t frames_encoded_ = 0;
  uint64_t packets_encoded_ = 0;
  uint64_t bytes_encoded_ = 0;
  bool logged_no_startcode_ = false;
  std::string encoder_name_;

  std::atomic<bool> pending_idr_{false};
  std::atomic<bool> reopen_needed_{false};
};

}  // namespace cg
