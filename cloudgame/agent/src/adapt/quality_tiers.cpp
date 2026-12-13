#include "adapt/quality_tiers.h"

#include <cmath>
#include <cstdlib>

namespace cg {
namespace {

const QualityTier kTiers[] = {
    {"4K144", 3840, 2160, 144, 80000},
    {"2K144", 2560, 1440, 144, 40000},
    {"2K60", 2560, 1440, 60, 20000},
    {"1080p60", 1920, 1080, 60, 15000},
    {"720p60", 1280, 720, 60, 8000},
};
constexpr size_t kTierCount = sizeof(kTiers) / sizeof(kTiers[0]);

}  // namespace

const QualityTier* QualityTiers(size_t* count) {
  if (count) *count = kTierCount;
  return kTiers;
}

size_t TierCount() { return kTierCount; }

const QualityTier* TierAt(size_t index) { return index < kTierCount ? &kTiers[index] : nullptr; }

const QualityTier* NearestTier(int width, int height) {
  const QualityTier* best = &kTiers[0];
  long long best_score = -1;
  for (size_t i = 0; i < kTierCount; ++i) {
    const long long dw = static_cast<long long>(kTiers[i].width) - width;
    const long long dh = static_cast<long long>(kTiers[i].height) - height;
    const long long score = dw * dw + dh * dh;
    if (best_score < 0 || score < best_score) {
      best_score = score;
      best = &kTiers[i];
    }
  }
  return best;
}

void AdaptiveController::Configure(int width, int height, int fps, int bitrate_kbps) {
  target_width_ = width;
  target_height_ = height;
  target_fps_ = fps;
  target_bitrate_kbps_ = bitrate_kbps;
  low_since_ms_ = -1;
  loss_since_ms_ = -1;
  high_since_ms_ = -1;
}

AdaptiveTarget AdaptiveController::Decide(const AdaptiveInput& input, int64_t now_ms) {
  AdaptiveTarget target;
  target.bitrate_kbps = target_bitrate_kbps_;
  target.fps = target_fps_;
  target.width = target_width_;
  target.height = target_height_;
  if (!enabled_ || input.estimated_bandwidth_kbps <= 0) return target;

  const double bandwidth = input.estimated_bandwidth_kbps;

  // 1. 带宽长期不足：先降码率到估计值的 85%，仍不足再降帧率/分辨率
  const bool insufficient = bandwidth < target_bitrate_kbps_ * 0.9;
  if (insufficient) {
    if (low_since_ms_ < 0) low_since_ms_ = now_ms;
    if (now_ms - low_since_ms_ > 1000) {
      const int new_bitrate = static_cast<int>(bandwidth * 0.85);
      if (new_bitrate < target_bitrate_kbps_ - 500) {
        target_bitrate_kbps_ = new_bitrate > 1500 ? new_bitrate : 1500;
        target.bitrate_kbps = target_bitrate_kbps_;
        target.changed = true;
      }
      if (input.rtt_ms > 80.0 && target_fps_ > 30) {
        target_fps_ = 30;
        target.fps = target_fps_;
        target.changed = true;
      }
    }
  } else {
    low_since_ms_ = -1;
  }

  // 2. 丢包持续 2 秒：分辨率降一档
  if (input.packet_loss_ratio > 0.05) {
    if (loss_since_ms_ < 0) loss_since_ms_ = now_ms;
    if (now_ms - loss_since_ms_ > 2000) {
      for (size_t i = 0; i < kTierCount; ++i) {
        if (kTiers[i].width == target_width_ && kTiers[i].height == target_height_) {
          if (const QualityTier* next = TierAt(i + 1)) {
            target_width_ = next->width;
            target_height_ = next->height;
            target_bitrate_kbps_ = next->bitrate_kbps;
            target.bitrate_kbps = target_bitrate_kbps_;
            target.width = target_width_;
            target.height = target_height_;
            target.changed = true;
          }
          break;
        }
      }
      loss_since_ms_ = -1;  // 降档后重新计时，避免连续掉到底
    }
  } else {
    loss_since_ms_ = -1;
  }

  // 3. 带宽恢复到目标 1.3 倍且持续 3 秒：先升帧率，再升分辨率
  if (bandwidth > target_bitrate_kbps_ * 1.3 && input.packet_loss_ratio <= 0.02) {
    if (high_since_ms_ < 0) high_since_ms_ = now_ms;
    if (now_ms - high_since_ms_ > 3000) {
      if (target_fps_ < 60) {
        target_fps_ = 60;
        target.fps = target_fps_;
        target.changed = true;
      } else {
        for (size_t i = 0; i < kTierCount; ++i) {
          if (kTiers[i].width == target_width_ && kTiers[i].height == target_height_ && i > 0) {
            const QualityTier* prev = TierAt(i - 1);
            target_width_ = prev->width;
            target_height_ = prev->height;
            target_bitrate_kbps_ = prev->bitrate_kbps;
            target.bitrate_kbps = target_bitrate_kbps_;
            target.width = target_width_;
            target.height = target_height_;
            target.fps = target_fps_ = prev->fps;
            target.changed = true;
            break;
          }
        }
      }
      high_since_ms_ = -1;
    }
  } else {
    high_since_ms_ = -1;
  }

  return target;
}

}  // namespace cg