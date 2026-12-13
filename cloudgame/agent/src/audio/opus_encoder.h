// Opus 编码：48kHz 立体声、20ms 一帧、64kbps（bring-up UDP 链路使用）。
// WebRTC 传输下 Opus 由 libwebrtc 内部完成，本类只给裸 UDP 回退使用。
#pragma once

#include <cstdint>
#include <string>
#include <vector>

struct OpusEncoder;  // opus.h 的 C 类型

namespace cg {

class OpusAudioEncoder {
 public:
  OpusAudioEncoder();
  ~OpusAudioEncoder();

  OpusAudioEncoder(const OpusAudioEncoder&) = delete;
  OpusAudioEncoder& operator=(const OpusAudioEncoder&) = delete;

  bool Open(int sample_rate, int channels, int bitrate_kbps, std::string* err);
  void Close();
  bool IsOpen() const { return encoder_ != nullptr; }

  // frame_size 必须是 2.5/5/10/20/40/60ms 对应的采样数（20ms@48k = 960）
  int frame_size() const { return frame_size_; }

  bool Encode(const int16_t* pcm, int frame_size, std::vector<uint8_t>* out, std::string* err);

 private:
  ::OpusEncoder* encoder_ = nullptr;
  int sample_rate_ = 48000;
  int channels_ = 2;
  int frame_size_ = 960;
  int bitrate_kbps_ = 64;
};

}  // namespace cg
