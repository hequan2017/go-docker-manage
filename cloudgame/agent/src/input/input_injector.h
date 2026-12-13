// 输入注入：把 player 通过 WS/DataChannel 发来的 InputEvent 转成 SendInput。
// 键盘用扫描码（MapVirtualKey + KEYEVENTF_SCANCODE），鼠标用绝对虚拟桌面坐标。
// 注入失败只记日志，不影响串流主链路。
#pragma once

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <map>
#include <mutex>

#include "wire.h"

namespace cg {

class InputInjector {
 public:
  InputInjector();
  ~InputInjector();

  void SetEnabled(bool enabled) { enabled_.store(enabled); }
  bool enabled() const { return enabled_.load(); }

  // 解析二进制帧（一个帧可以包含多个连续的 InputEvent），返回成功注入的事件数
  // 线程安全：WebRTC DataChannel 回调（注入）与信令回调（peer-left -> ReleaseAll）
  // 通常不在同一线程，这里用 mutex_ 串行化，避免 pressed_keys_/pressed_buttons_ 竞争。
  size_t Inject(const uint8_t* data, size_t len);

  uint64_t injected_events() const { return injected_events_.load(); }
  uint64_t failed_events() const { return failed_events_.load(); }
  // 释放所有按下的键与鼠标键（对端离开/焦点丢失时调用，防止粘键）
  void ReleaseAll();

 private:
  // 以下 InjectXxx 均要求调用方已持有 mutex_（由 Inject/ReleaseAll 串行化）
  bool InjectOne(const InputEvent& event);
  bool InjectKey(const InputEvent& event);
  bool InjectMouseMove(const InputEvent& event);
  bool InjectMouseButton(const InputEvent& event);
  bool InjectMouseWheel(const InputEvent& event);
  // 已持有 mutex_ 时调用；ReleaseAll() 的加锁版本见上。
  void ReleaseAllLocked();

  std::atomic<bool> enabled_{true};
  std::atomic<uint64_t> injected_events_{0};
  std::atomic<uint64_t> failed_events_{0};
  mutable std::mutex mutex_;
  uint32_t last_seq_ = 0;                // 仅受 mutex_ 保护
  std::map<unsigned, unsigned> pressed_keys_;  // 已按下的 VK → 实际注入的扫描码（释放时原样回放）
  unsigned pressed_buttons_ = 0;         // bit0 左 bit1 右 bit2 中 bit3 X1 bit4 X2
};

}  // namespace cg
