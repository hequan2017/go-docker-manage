// 画质档位定义：与控制面契约保持一致，弹窗卡片、配置校验、会话列表共用同一份数据。
#pragma once

#include <string>
#include <vector>

namespace cg {

struct QualitySpec {
  const wchar_t* value;      // 传给控制面的档位值（小写）
  const wchar_t* title;      // 弹窗卡片标题
  const wchar_t* detail;     // 弹窗卡片说明（含带宽提示）
  const wchar_t* display;    // 会话列表等短标签
  bool recommended;
};

// 当前支持的六个档位：720p60 / 1080p60 / 2k60 / 2k144 / 4k60 / 4k144。
const std::vector<QualitySpec>& SupportedQualities();

bool IsSupportedQuality(const std::wstring& value);
const QualitySpec* FindQuality(const std::wstring& value);
std::wstring QualityDisplayLabel(const std::wstring& value);

inline constexpr const wchar_t* kDefaultQuality = L"1080p60";

}  // namespace cg
