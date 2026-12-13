// 输入注入：把 player 通过 WS/DataChannel 发来的 InputEvent 转成 SendInput。
// 键盘用扫描码（MapVirtualKey + KEYEVENTF_SCANCODE），鼠标用绝对虚拟桌面坐标。
// 注入失败只记日志，不影响串流主链路。
#pragma once

#include <cstddef>
#include <cstdint>
#include <set>

#include "wire.h"

namespace cg {

class InputInjector {
 public:
  InputInjector();
  ~InputInjector();

  void SetEnabled(bool enabled) { enabled_ = enabled; }
  bool enabled() const { return enabled_; }

  // 解析二进制帧（一个帧可以包含多个连续的 InputEvent），返回成功注入的事件数
  size_t Inject(const uint8_t* data, size_t len);

  uint64_t injected_events() const { return injected_events_; }
  uint64_t failed_events() const { return failed_events_; }
  // 释放所有按下的键与鼠标键（对端离开/焦点丢失时调用，防止粘键）
  void ReleaseAll();

 private:
  bool InjectOne(const InputEvent& event);
  bool InjectKey(const InputEvent& event);
  bool InjectMouseMove(const InputEvent& event);
  bool InjectMouseButton(const InputEvent& event);
  bool InjectMouseWheel(const InputEvent& event);

  bool enabled_ = true;
  uint32_t last_seq_ = 0;
  uint64_t injected_events_ = 0;
  uint64_t failed_events_ = 0;
  std::set<unsigned> pressed_keys_;      // 已按下的 VK，用于防粘键
  unsigned pressed_buttons_ = 0;         // bit0 左 bit1 右 bit2 中 bit3 X1 bit4 X2
};

}  // namespace cg
