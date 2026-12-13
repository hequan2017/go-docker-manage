#include "quality.h"

namespace cg {
namespace {

// 顺序即弹窗中的排列顺序（两列，从左到右、从上到下）。
const std::vector<QualitySpec> kSpecs = {
    {L"720p60", L"720p60 · 流畅", L"1280×720 · 适合带宽有限的网络", L"720p60", false},
    {L"1080p60", L"1080p60 · 推荐", L"1920×1080 · 多数场景的首选画质", L"1080p60", true},
    {L"2k60", L"2K60 · 高清", L"2560×1440 · 需要稳定高带宽", L"2K60", false},
    {L"2k144", L"2K144 · 高刷", L"2560×1440 · 高帧率，带宽要求较高", L"2K144", false},
    {L"4k60", L"4K60 · 超清", L"3840×2160 · 需要高带宽", L"4K60", false},
    {L"4k144", L"4K144 · 极致", L"3840×2160 · 需要万兆/高带宽", L"4K144", false},
};

}  // namespace

const std::vector<QualitySpec>& SupportedQualities() {
  return kSpecs;
}

const QualitySpec* FindQuality(const std::wstring& value) {
  for (const auto& spec : kSpecs) {
    if (value == spec.value) return &spec;
  }
  return nullptr;
}

bool IsSupportedQuality(const std::wstring& value) {
  return FindQuality(value) != nullptr;
}

std::wstring QualityDisplayLabel(const std::wstring& value) {
  if (const QualitySpec* spec = FindQuality(value)) return spec->display;
  return value.empty() ? L"--" : value;
}

}  // namespace cg
