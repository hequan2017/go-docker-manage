// Raw Input 采集：键盘 VK/扫描码、鼠标绝对坐标（0..65535）或相对位移、按键、滚轮，
// 统一下发为 22 字节的 InputEvent（wire.h），由 App 通过 WebRTC DataChannel 或 WS 发出。
//
// 约定：
//   - 非捕获模式：鼠标移动上报**虚拟桌面**绝对坐标（0..65535）。agent 侧用
//     MOUSEEVENTF_ABSOLUTE|MOUSEEVENTF_VIRTUALDESK 注入，0..65535 映射的是整个虚拟桌面
//     （多显示器时左上角可能为负），所以这里必须先 ClientToScreen 再按虚拟桌面原点/尺寸
//     归一化，不能按窗口客户区归一化，否则多屏/窗口非全屏时远端指针与画面错位；
//   - 捕获模式（F9）：ClipCursor 限制在窗口内，鼠标移动上报像素位移（kInputRelative）；
//   - 本地热键 F1/F9/F11 不上报远端；
//   - 失焦时释放所有按下的键/鼠标键，并发送一次 kFocus（flags=kInputUp）。
#pragma once

#include <windows.h>

#include <cstddef>
#include <cstdint>
#include <functional>
#include <string>
#include <unordered_set>

namespace cg {

class RawInput {
 public:
  using Sender = std::function<void(const void* data, size_t length)>;

  bool Init(HWND hwnd, std::string* error);
  void Shutdown();

  void SetSender(Sender sender) { sender_ = std::move(sender); }

  // 处理 WM_INPUT。
  void HandleRawInput(LPARAM lparam);
  // 处理 WM_MOUSEMOVE（非捕获模式下的绝对坐标来源，内部换算到虚拟桌面 0..65535）。
  void HandleMouseMove(int client_x, int client_y);

  void OnFocusLost();
  void OnFocusGained();

  // 把合并后的鼠标移动发出去（App 每帧调用一次，避免高频 RAW 事件打爆通道）。
  void FlushPendingMove();

  void ToggleCapture();
  void SetCapture(bool enabled);
  bool captured() const { return captured_; }

  void SetReservedKeys(std::unordered_set<UINT> keys) { reserved_keys_ = std::move(keys); }

 private:
  void SendEvent(uint8_t type, uint16_t flags, uint16_t code, int32_t x, int32_t y, int32_t wheel);
  void SendKey(UINT virtual_key, UINT scan_code, bool down);
  void SendMouseButton(uint16_t code, bool down);
  void SendMouseWheel(int32_t delta);
  bool IsReserved(UINT virtual_key) const;

  HWND hwnd_ = nullptr;
  Sender sender_;
  bool captured_ = false;
  bool cursor_hidden_ = false;
  uint32_t sequence_ = 0;
  std::unordered_set<UINT> pressed_keys_;
  std::unordered_set<uint16_t> pressed_buttons_;
  std::unordered_set<UINT> reserved_keys_{VK_F1, VK_F9, VK_F11};

  bool has_pending_move_ = false;
  bool pending_relative_ = false;
  int32_t pending_x_ = 0;
  int32_t pending_y_ = 0;
};

}  // namespace cg
