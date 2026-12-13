// 画质档位与自适应接口（对应 docs/vrtc-design.md §3）。
// 当前只提供档位表与“带宽估计 -> 目标参数”的决策函数；带宽估计来自后续 WebRTC
// transport-cc / 对端 stats，接入后由 app 周期性调用 Decide()。
#pragma once

#include <cstddef>
#include <cstdint>

namespace cg {

struct QualityTier {
  const char* name;
  int width;
  int height;
  int fps;
  int bitrate_kbps;
};

// 档位表：4K144 / 2K144 / 2K60 / 1080p60 / 720p60（按码率降序）
const QualityTier* QualityTiers(size_t* count);
// 找到与分辨率最接近的档位（宽高完全匹配优先）
const QualityTier* NearestTier(int width, int height);
// 按序号取档位（0 最高），越界返回 nullptr
const QualityTier* TierAt(size_t index);
size_t TierCount();

struct AdaptiveInput {
  double estimated_bandwidth_kbps = 0;  // 带宽估计
  double packet_loss_ratio = 0;         // 0..1
  double rtt_ms = 0;
};

struct AdaptiveTarget {
  int bitrate_kbps = 0;
  int fps = 0;
  int width = 0;
  int height = 0;
  bool changed = false;  // true 表示档位变化，需要重建编码器并强制 IDR
};

// 带滞回的简单决策器：码率先行，其次帧率，最后分辨率（见设计文档表格）。
class AdaptiveController {
 public:
  void Configure(int width, int height, int fps, int bitrate_kbps);
  // 每 200ms 调用一次；内部做时间累积与滞回
  AdaptiveTarget Decide(const AdaptiveInput& input, int64_t now_ms);
  bool enabled() const { return enabled_; }
  void set_enabled(bool value) { enabled_ = value; }
  int target_bitrate_kbps() const { return target_bitrate_kbps_; }
  int target_fps() const { return target_fps_; }
  int target_width() const { return target_width_; }
  int target_height() const { return target_height_; }

 private:
  bool enabled_ = false;
  int target_width_ = 1920;
  int target_height_ = 1080;
  int target_fps_ = 60;
  int target_bitrate_kbps_ = 15000;
  int64_t low_since_ms_ = -1;   // -1 表示尚未进入该状态
  int64_t loss_since_ms_ = -1;
  int64_t high_since_ms_ = -1;
};

}  // namespace cg