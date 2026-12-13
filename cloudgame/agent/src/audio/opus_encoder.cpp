#include "audio/opus_encoder.h"

#if __has_include(<opus/opus.h>)
#include <opus/opus.h>
#else
#include <opus.h>
#endif

#include <algorithm>
#include <cstring>

#include "util/log.h"

namespace cg {

OpusAudioEncoder::OpusAudioEncoder() = default;

OpusAudioEncoder::~OpusAudioEncoder() { Close(); }

bool OpusAudioEncoder::Open(int sample_rate, int channels, int bitrate_kbps, std::string* err) {
  Close();
  if (sample_rate != 48000) {
    *err = "Opus 仅支持 48kHz 输入，当前 " + std::to_string(sample_rate);
    return false;
  }
  if (channels != 1 && channels != 2) {
    *err = "Opus 仅支持单声道/立体声，当前 " + std::to_string(channels) + " 声道";
    return false;
  }

  int opus_error = OPUS_OK;
  encoder_ = opus_encoder_create(sample_rate, channels, OPUS_APPLICATION_AUDIO, &opus_error);
  if (!encoder_ || opus_error != OPUS_OK) {
    *err = std::string("创建 Opus 编码器失败: ") + opus_strerror(opus_error);
    encoder_ = nullptr;
    return false;
  }

  sample_rate_ = sample_rate;
  channels_ = channels;
  bitrate_kbps_ = bitrate_kbps;
  frame_size_ = sample_rate / 50;  // 20ms

  opus_encoder_ctl(encoder_, OPUS_SET_BITRATE(bitrate_kbps * 1000));
  opus_encoder_ctl(encoder_, OPUS_SET_COMPLEXITY(10));
  opus_encoder_ctl(encoder_, OPUS_SET_SIGNAL(OPUS_SIGNAL_MUSIC));
  opus_encoder_ctl(encoder_, OPUS_SET_VBR(0));  // CBR，便于带宽统计
  opus_encoder_ctl(encoder_, OPUS_SET_INBAND_FEC(1));
  opus_encoder_ctl(encoder_, OPUS_SET_PACKET_LOSS_PERC(5));
  opus_encoder_ctl(encoder_, OPUS_SET_LSB_DEPTH(16));

  CG_LOG_INFO("Opus 就绪: %dHz %dch %dkbps（%d 帧/20ms）", sample_rate_, channels_, bitrate_kbps_, frame_size_);
  return true;
}

void OpusAudioEncoder::Close() {
  if (encoder_) {
    opus_encoder_destroy(encoder_);
    encoder_ = nullptr;
  }
}

bool OpusAudioEncoder::Encode(const int16_t* pcm, int frame_size, std::vector<uint8_t>* out, std::string* err) {
  if (!encoder_) {
    *err = "Opus 编码器未打开";
    return false;
  }
  if (!pcm || !out || frame_size != frame_size_) {
    *err = "Opus 输入帧大小不匹配：期望 " + std::to_string(frame_size_) + " 帧，实际 " + std::to_string(frame_size);
    return false;
  }

  // 最大包长 4000 字节足够（64kbps/20ms ≈ 160 字节）
  uint8_t buffer[4000];
  const int encoded = opus_encode(encoder_, pcm, frame_size, buffer, static_cast<opus_int32>(sizeof(buffer)));
  if (encoded < 0) {
    *err = std::string("Opus 编码失败: ") + opus_strerror(encoded);
    return false;
  }
  out->assign(buffer, buffer + encoded);
  return true;
}

}  // namespace cg
