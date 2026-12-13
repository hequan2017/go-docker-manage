#include "encode/nvenc_core.h"

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavutil/error.h>
#include <libavutil/frame.h>
#include <libavutil/opt.h>
#include <libavutil/pixfmt.h>
}

#include <algorithm>
#include <cstring>
#include <vector>

#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

std::string AvErrorString(int code) {
  char buf[AV_ERROR_MAX_STRING_SIZE] = {0};
  av_strerror(code, buf, sizeof(buf));
  return std::string(buf);
}

bool StartsWithStartCode(const uint8_t* data, size_t size) {
  if (size >= 4 && data[0] == 0 && data[1] == 0 && data[2] == 0 && data[3] == 1) return true;
  if (size >= 3 && data[0] == 0 && data[1] == 0 && data[2] == 1) return true;
  return false;
}

}  // namespace

NvencCore::NvencCore() = default;

NvencCore::~NvencCore() { Close(); }

void NvencCore::Close() {
  if (frame_) {
    av_frame_free(&frame_);
    frame_ = nullptr;
  }
  if (packet_) {
    av_packet_free(&packet_);
    packet_ = nullptr;
  }
  if (ctx_) {
    avcodec_free_context(&ctx_);
    ctx_ = nullptr;
  }
  codec_ = nullptr;
  pts_us_ = 0;
}

bool NvencCore::Open(const NvencParams& params, std::string* err) {
  Close();
  params_ = params;
  if (params_.width <= 0 || params_.height <= 0 || (params_.width % 2) != 0 || (params_.height % 2) != 0) {
    *err = "NVENC 分辨率必须是正偶数（NV12 要求），当前 " + std::to_string(params_.width) + "x" +
           std::to_string(params_.height);
    return false;
  }
  if (params_.fps <= 0 || params_.fps > 240) {
    *err = "NVENC 帧率非法: " + std::to_string(params_.fps);
    return false;
  }
  if (params_.bitrate_kbps <= 0) {
    *err = "NVENC 码率非法: " + std::to_string(params_.bitrate_kbps) + " kbps";
    return false;
  }
  gop_frames_ = params_.gop_frames > 0 ? params_.gop_frames : params_.fps * 2;
  reopen_needed_.store(false);
  return OpenInternal(err);
}

bool NvencCore::OpenInternal(std::string* err) {
  codec_ = avcodec_find_encoder_by_name("h264_nvenc");
  if (!codec_) {
    *err =
        "找不到 h264_nvenc 编码器。请检查：①FFmpeg 是否为带 NVENC 的构建（vcpkg 的 ffmpeg 默认开启，"
        "可用 ffmpeg -encoders | findstr nvenc 确认）；②PATH 里的 avcodec DLL 是否与头文件版本一致";
    return false;
  }
  encoder_name_ = "h264_nvenc";

  ctx_ = avcodec_alloc_context3(codec_);
  if (!ctx_) {
    *err = "avcodec_alloc_context3 失败（内存不足）";
    return false;
  }

  ctx_->width = params_.width;
  ctx_->height = params_.height;
  ctx_->time_base = AVRational{1, 1000000};  // 微秒
  ctx_->framerate = AVRational{params_.fps, 1};
  ctx_->pix_fmt = AV_PIX_FMT_NV12;
  ctx_->profile = AV_PROFILE_H264_HIGH;
  ctx_->gop_size = gop_frames_;
  ctx_->max_b_frames = 0;
  ctx_->bit_rate = static_cast<int64_t>(params_.bitrate_kbps) * 1000;
  ctx_->rc_max_rate = ctx_->bit_rate;
  ctx_->rc_min_rate = ctx_->bit_rate;
  ctx_->rc_buffer_size = static_cast<int>(std::min<int64_t>(ctx_->bit_rate, 32 * 1024 * 1024));
  ctx_->thread_count = 1;
  ctx_->flags |= AV_CODEC_FLAG_LOW_DELAY;
  // 不要全局头：SPS/PPS 随 IDR 一起走 Annex-B，播放端可直接解码
  ctx_->flags &= ~AV_CODEC_FLAG_GLOBAL_HEADER;
  ctx_->color_range = AVCOL_RANGE_MPEG;
  ctx_->colorspace = AVCOL_SPC_BT709;
  ctx_->color_primaries = AVCOL_PRI_BT709;
  ctx_->color_trc = AVCOL_TRC_BT709;

  // 确认编码器接受 NV12
  bool nv12_supported = false;
  if (codec_->pix_fmts) {
    for (int i = 0; codec_->pix_fmts[i] != AV_PIX_FMT_NONE; ++i) {
      if (codec_->pix_fmts[i] == AV_PIX_FMT_NV12) nv12_supported = true;
    }
  }
  if (!nv12_supported) {
    *err = "h264_nvenc 不接受 NV12 输入，FFmpeg 构建可能缺少对应格式";
    Close();
    return false;
  }

  AVDictionary* options = nullptr;
  av_dict_set(&options, "preset", "p1", 0);
  av_dict_set(&options, "tune", "ull", 0);
  av_dict_set(&options, "rc", "cbr", 0);
  av_dict_set(&options, "zerolatency", "1", 0);
  av_dict_set(&options, "delay", "0", 0);
  av_dict_set(&options, "rc-lookahead", "0", 0);
  av_dict_set(&options, "bf", "0", 0);
  av_dict_set(&options, "forced-idr", "1", 0);
  av_dict_set(&options, "no-scenecut", "1", 0);
  av_dict_set(&options, "surfaces", "4", 0);

  const int ret = avcodec_open2(ctx_, codec_, &options);
  if (ret < 0) {
    *err = "打开 h264_nvenc 失败: " + AvErrorString(ret) +
           "。常见原因：①NVIDIA 驱动过旧（建议 470+）；②无 NVIDIA GPU 或驱动未加载；"
           "③远程桌面/无显示器会话下 NVENC 不可用；④显卡已被其它进程占满编码会话";
    if (options) {
      AVDictionaryEntry* entry = nullptr;
      while ((entry = av_dict_get(options, "", entry, AV_DICT_IGNORE_SUFFIX)) != nullptr) {
        CG_LOG_WARN("h264_nvenc 未识别的选项: %s=%s（FFmpeg 版本可能不匹配）", entry->key, entry->value);
      }
      av_dict_free(&options);
    }
    Close();
    return false;
  }
  if (options) av_dict_free(&options);

  frame_ = av_frame_alloc();
  if (!frame_) {
    *err = "av_frame_alloc 失败（内存不足）";
    Close();
    return false;
  }
  frame_->format = AV_PIX_FMT_NV12;
  frame_->width = params_.width;
  frame_->height = params_.height;
  frame_->color_range = AVCOL_RANGE_MPEG;
  frame_->colorspace = AVCOL_SPC_BT709;
  const int frame_ret = av_frame_get_buffer(frame_, 0);
  if (frame_ret < 0) {
    *err = "为 NVENC 分配输入帧失败: " + AvErrorString(frame_ret);
    Close();
    return false;
  }

  packet_ = av_packet_alloc();
  if (!packet_) {
    *err = "av_packet_alloc 失败（内存不足）";
    Close();
    return false;
  }

  // 重开编码器后必须立刻出 IDR，避免播放端因缺参考帧花屏
  pending_idr_.store(true);
  pts_us_ = 0;
  reopen_needed_.store(false);

  CG_LOG_INFO("NVENC 就绪: %dx%d@%d %dkbps gop=%d profile=high preset=p1 tune=ull（%s）", params_.width,
              params_.height, params_.fps, params_.bitrate_kbps, gop_frames_, av_version_info());
  return true;
}

bool NvencCore::SetRates(int bitrate_kbps, int fps) {
  if (bitrate_kbps <= 0) return false;
  bool changed = false;
  if (fps > 0 && fps != params_.fps) {
    params_.fps = fps;
    // GOP 跟随帧率保持 2 秒
    const int new_gop = fps * 2;
    if (new_gop != gop_frames_) {
      gop_frames_ = new_gop;
      if (ctx_) ctx_->gop_size = new_gop;
    }
    changed = true;
  }
  if (bitrate_kbps != params_.bitrate_kbps) {
    params_.bitrate_kbps = bitrate_kbps;
    // FFmpeg 的 h264_nvenc 不能运行中改码率：标记重建，下次 Encode 重开（<10ms）
    reopen_needed_.store(true);
    changed = true;
  }
  if (changed) {
    CG_LOG_INFO("NVENC 目标参数更新: %dkbps@%dfps%s", params_.bitrate_kbps, params_.fps,
                reopen_needed_.load() ? "（码率变更，下一帧重建编码器）" : "");
  }
  return true;
}

bool NvencCore::DrainPackets(const PacketCallback& on_packet, std::string* err) {
  for (;;) {
    const int ret = avcodec_receive_packet(ctx_, packet_);
    if (ret == AVERROR(EAGAIN) || ret == AVERROR_EOF) return true;
    if (ret < 0) {
      if (err) *err = "编码失败（avcodec_receive_packet）: " + AvErrorString(ret);
      return false;
    }

    if (!logged_no_startcode_ && !StartsWithStartCode(packet_->data, static_cast<size_t>(packet_->size))) {
      CG_LOG_WARN("编码输出不是 Annex-B（缺少起始码），请确认未启用 global header");
      logged_no_startcode_ = true;
    }

    EncodedPacket out;
    out.data = packet_->data;
    out.size = static_cast<size_t>(packet_->size);
    out.keyframe = (packet_->flags & AV_PKT_FLAG_KEY) != 0;
    out.pts_us = packet_->pts;
    if (on_packet) on_packet(out);

    ++packets_encoded_;
    bytes_encoded_ += out.size;
    av_packet_unref(packet_);
  }
}

bool NvencCore::Encode(const uint8_t* nv12, size_t size, const PacketCallback& on_packet, std::string* err) {
  if (!ctx_) {
    if (err) *err = "编码器未打开";
    return false;
  }
  const size_t expected = static_cast<size_t>(params_.width) * params_.height * 3 / 2;
  if (!nv12 || size < expected) {
    if (err) *err = "NV12 数据不足：期望 " + std::to_string(expected) + " 字节，实际 " + std::to_string(size);
    return false;
  }

  if (reopen_needed_.exchange(false)) {
    NvencParams new_params = params_;
    Close();
    if (!OpenInternal(err)) return false;
    // OpenInternal 会置 pending_idr_，这里无需额外处理
    (void)new_params;
  }

  const int64_t begin_us = win::NowUs();
  int ret = av_frame_make_writable(frame_);
  if (ret < 0) {
    if (err) *err = "输入帧不可写: " + AvErrorString(ret);
    return false;
  }

  const int width = params_.width;
  const int height = params_.height;
  const uint8_t* src_y = nv12;
  const uint8_t* src_uv = nv12 + static_cast<size_t>(width) * height;
  for (int y = 0; y < height; ++y) {
    std::memcpy(frame_->data[0] + static_cast<size_t>(y) * frame_->linesize[0], src_y + static_cast<size_t>(y) * width,
                width);
  }
  for (int y = 0; y < height / 2; ++y) {
    std::memcpy(frame_->data[1] + static_cast<size_t>(y) * frame_->linesize[1], src_uv + static_cast<size_t>(y) * width,
                width);
  }

  if (pending_idr_.exchange(false)) {
    frame_->pict_type = AV_PICTURE_TYPE_I;
  } else {
    frame_->pict_type = AV_PICTURE_TYPE_NONE;
  }
  frame_->pts = pts_us_;
  pts_us_ += 1000000 / std::max(1, params_.fps);

  ret = avcodec_send_frame(ctx_, frame_);
  if (ret < 0) {
    if (err) *err = "提交编码帧失败: " + AvErrorString(ret);
    return false;
  }
  ++frames_encoded_;

  const bool ok = DrainPackets(on_packet, err);
  last_encode_us_ = win::NowUs() - begin_us;
  return ok;
}

bool NvencCore::Flush(const PacketCallback& on_packet, std::string* err) {
  if (!ctx_) return true;
  const int ret = avcodec_send_frame(ctx_, nullptr);
  if (ret < 0 && ret != AVERROR_EOF) {
    if (err) *err = "冲刷编码器失败: " + AvErrorString(ret);
    return false;
  }
  return DrainPackets(on_packet, err);
}

}  // namespace cg
