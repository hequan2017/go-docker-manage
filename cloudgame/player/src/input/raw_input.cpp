#include "input/raw_input.h"

#include <windows.h>

#include <algorithm>
#include <cstdint>
#include <string>
#include <utility>
#include <vector>

#include "util/log.h"
#include "wire.h"

namespace cg {

bool RawInput::Init(HWND hwnd, std::string* error) {
  hwnd_ = hwnd;
  RAWINPUTDEVICE devices[2] = {};
  devices[0].usUsagePage = 0x01;  // Generic Desktop
  devices[0].usUsage = 0x06;      // Keyboard
  devices[0].dwFlags = 0;         // 只有窗口获得焦点时才收 input，避免把别处操作投给远端
  devices[0].hwndTarget = hwnd;
  devices[1].usUsagePage = 0x01;
  devices[1].usUsage = 0x02;      // Mouse
  devices[1].dwFlags = 0;
  devices[1].hwndTarget = hwnd;

  if (!RegisterRawInputDevices(devices, 2, sizeof(RAWINPUTDEVICE))) {
    if (error) *error = "RegisterRawInputDevices 失败：" + std::to_string(GetLastError());
    return false;
  }
  CG_LOG_INFO("Raw Input 已注册（键盘 + 鼠标，窗口焦点内生效）");
  return true;
}

void RawInput::Shutdown() {
  SetCapture(false);
  sender_ = nullptr;
  if (hwnd_ != nullptr) {
    RAWINPUTDEVICE devices[2] = {};
    devices[0].usUsagePage = 0x01;
    devices[0].usUsage = 0x06;
    devices[0].dwFlags = RIDEV_REMOVE;
    devices[0].hwndTarget = nullptr;
    devices[1].usUsagePage = 0x01;
    devices[1].usUsage = 0x02;
    devices[1].dwFlags = RIDEV_REMOVE;
    devices[1].hwndTarget = nullptr;
    RegisterRawInputDevices(devices, 2, sizeof(RAWINPUTDEVICE));
  }
  hwnd_ = nullptr;
}

bool RawInput::IsReserved(UINT virtual_key) const {
  return reserved_keys_.find(virtual_key) != reserved_keys_.end();
}

void RawInput::SendEvent(uint8_t type, uint16_t flags, uint16_t code, int32_t x, int32_t y,
                         int32_t wheel) {
  if (!sender_) return;
  InputEvent event{};
  event.type = type;
  event.reserved = 0;
  event.flags = flags;
  event.code = code;
  event.x = x;
  event.y = y;
  event.wheel = wheel;
  event.seq = sequence_++;
  sender_(&event, sizeof(event));
}

void RawInput::SendKey(UINT virtual_key, UINT scan_code, bool down) {
  if (virtual_key == 0 || virtual_key == 0xFF) return;  // 伪键（Pause 等）
  if (IsReserved(virtual_key)) return;

  if (down) {
    // Raw Input 会重复上报按住不放的键，这里只保留按下沿，避免远端按键风暴。
    if (!pressed_keys_.insert(virtual_key).second) return;
  } else {
    if (pressed_keys_.erase(virtual_key) == 0) return;
  }

  FlushPendingMove();
  // code 为 VK，x 扩展携带扫描码（协议未占用按键事件的 x；agent 可忽略后用 MapVirtualKey 重算）。
  SendEvent(static_cast<uint8_t>(InputType::kKey),
            down ? static_cast<uint16_t>(kInputDown) : static_cast<uint16_t>(kInputUp),
            static_cast<uint16_t>(virtual_key), static_cast<int32_t>(scan_code), 0, 0);
}

void RawInput::SendMouseButton(uint16_t code, bool down) {
  if (down) {
    if (!pressed_buttons_.insert(code).second) return;
  } else {
    if (pressed_buttons_.erase(code) == 0) return;
  }
  FlushPendingMove();
  SendEvent(static_cast<uint8_t>(InputType::kMouseButton),
            down ? static_cast<uint16_t>(kInputDown) : static_cast<uint16_t>(kInputUp), code, 0, 0, 0);
}

void RawInput::SendMouseWheel(int32_t delta) {
  FlushPendingMove();
  SendEvent(static_cast<uint8_t>(InputType::kMouseWheel), 0, 0, 0, 0, delta);
}

void RawInput::HandleRawInput(LPARAM lparam) {
  if (hwnd_ == nullptr) return;

  alignas(RAWINPUT) BYTE buffer[sizeof(RAWINPUT)] = {};
  UINT size = sizeof(buffer);
  const UINT read =
      GetRawInputData(reinterpret_cast<HRAWINPUT>(lparam), RID_INPUT, buffer, &size,
                      sizeof(RAWINPUTHEADER));
  if (read == static_cast<UINT>(-1) || read == 0) return;

  const RAWINPUT* input = reinterpret_cast<const RAWINPUT*>(buffer);

  if (input->header.dwType == RIM_TYPEKEYBOARD) {
    const RAWKEYBOARD& keyboard = input->data.keyboard;
    const bool down = (keyboard.Flags & RI_KEY_BREAK) == 0;
    SendKey(keyboard.VKey, keyboard.MakeCode, down);
    return;
  }

  if (input->header.dwType != RIM_TYPEMOUSE) return;

  const RAWMOUSE& mouse = input->data.mouse;

  // 移动：非捕获模式由 WM_MOUSEMOVE 提供绝对坐标；捕获模式用 RAW 的相对位移。
  if (captured_ && (mouse.usFlags & MOUSE_MOVE_ABSOLUTE) == 0) {
    if (mouse.lLastX != 0 || mouse.lLastY != 0) {
      pending_relative_ = true;
      pending_x_ += mouse.lLastX;
      pending_y_ += mouse.lLastY;
      has_pending_move_ = true;
    }
  }

  const USHORT flags = mouse.usButtonFlags;
  if (flags & RI_MOUSE_LEFT_BUTTON_DOWN) SendMouseButton(0, true);
  if (flags & RI_MOUSE_LEFT_BUTTON_UP) SendMouseButton(0, false);
  if (flags & RI_MOUSE_RIGHT_BUTTON_DOWN) SendMouseButton(1, true);
  if (flags & RI_MOUSE_RIGHT_BUTTON_UP) SendMouseButton(1, false);
  if (flags & RI_MOUSE_MIDDLE_BUTTON_DOWN) SendMouseButton(2, true);
  if (flags & RI_MOUSE_MIDDLE_BUTTON_UP) SendMouseButton(2, false);
  if (flags & RI_MOUSE_BUTTON_4_DOWN) SendMouseButton(3, true);
  if (flags & RI_MOUSE_BUTTON_4_UP) SendMouseButton(3, false);
  if (flags & RI_MOUSE_BUTTON_5_DOWN) SendMouseButton(4, true);
  if (flags & RI_MOUSE_BUTTON_5_UP) SendMouseButton(4, false);

  if (flags & RI_MOUSE_WHEEL) {
    // usButtonData 是有符号短整型，单位为 120 的倍数。
    SendMouseWheel(static_cast<int32_t>(static_cast<short>(mouse.usButtonData)));
  }
}

void RawInput::HandleMouseMove(int client_x, int client_y) {
  if (captured_ || hwnd_ == nullptr) return;

  RECT client{};
  if (!GetClientRect(hwnd_, &client)) return;
  const int width = client.right - client.left;
  const int height = client.bottom - client.top;
  if (width <= 0 || height <= 0) return;

  // agent 用 MOUSEEVENTF_ABSOLUTE|MOUSEEVENTF_VIRTUALDESK 注入，0..65535 映射的是**整个虚拟桌面**，
  // 不是窗口客户区。这里先把客户区坐标换算成屏幕坐标，再按虚拟桌面原点/尺寸归一化：
  // 多显示器（虚拟桌面左上角可能为负）或窗口没有铺满屏幕时，指针才能落到 agent 桌面的对应位置。
  POINT screen{client_x, client_y};
  if (!ClientToScreen(hwnd_, &screen)) return;

  const int desktop_left = GetSystemMetrics(SM_XVIRTUALSCREEN);
  const int desktop_top = GetSystemMetrics(SM_YVIRTUALSCREEN);
  const int desktop_width = GetSystemMetrics(SM_CXVIRTUALSCREEN);
  const int desktop_height = GetSystemMetrics(SM_CYVIRTUALSCREEN);

  pending_relative_ = false;
  // 虚拟桌面尺寸异常（远程桌面未就绪/显示器热插拔瞬间）时坐标退化为 (0,0)，而不是除零崩溃。
  if (desktop_width > 1 && desktop_height > 1) {
    // 窗口可以有一部分在虚拟桌面外（拖出屏幕边缘）：先钳位到桌面范围，越界部分贴边。
    const int clamped_x =
        std::clamp(static_cast<int>(screen.x) - desktop_left, 0, desktop_width - 1);
    const int clamped_y =
        std::clamp(static_cast<int>(screen.y) - desktop_top, 0, desktop_height - 1);
    const int span_x = std::max(desktop_width - 1, 1);
    const int span_y = std::max(desktop_height - 1, 1);
    pending_x_ = static_cast<int32_t>((static_cast<int64_t>(clamped_x) * 65535) / span_x);
    pending_y_ = static_cast<int32_t>((static_cast<int64_t>(clamped_y) * 65535) / span_y);
  } else {
    pending_x_ = 0;
    pending_y_ = 0;
  }
  has_pending_move_ = true;
}

void RawInput::FlushPendingMove() {
  if (!has_pending_move_) return;
  has_pending_move_ = false;
  SendEvent(static_cast<uint8_t>(InputType::kMouseMove),
            pending_relative_ ? static_cast<uint16_t>(kInputRelative) : 0, 0, pending_x_, pending_y_,
            0);
  pending_x_ = 0;
  pending_y_ = 0;
}

void RawInput::OnFocusLost() {
  FlushPendingMove();
  SetCapture(false);

  const std::vector<UINT> keys(pressed_keys_.begin(), pressed_keys_.end());
  for (const UINT key : keys) {
    SendKey(key, 0, false);
  }
  const std::vector<uint16_t> buttons(pressed_buttons_.begin(), pressed_buttons_.end());
  for (const uint16_t button : buttons) {
    SendMouseButton(button, false);
  }

  // 焦点事件：通知远端释放所有按键状态（agent 侧做兜底）。
  SendEvent(static_cast<uint8_t>(InputType::kFocus), static_cast<uint16_t>(kInputUp), 0, 0, 0, 0);
}

void RawInput::OnFocusGained() {
  SendEvent(static_cast<uint8_t>(InputType::kFocus), static_cast<uint16_t>(kInputDown), 0, 0, 0, 0);
}

void RawInput::ToggleCapture() { SetCapture(!captured_); }

void RawInput::SetCapture(bool enabled) {
  if (captured_ == enabled) return;
  captured_ = enabled;

  if (captured_) {
    RECT client{};
    GetClientRect(hwnd_, &client);
    POINT top_left{client.left, client.top};
    POINT bottom_right{client.right, client.bottom};
    ClientToScreen(hwnd_, &top_left);
    ClientToScreen(hwnd_, &bottom_right);
    RECT screen_rect{top_left.x, top_left.y, bottom_right.x, bottom_right.y};
    ClipCursor(&screen_rect);
    // 把系统光标放到窗口中心，避免相对位移在屏幕边缘被截断。
    const int center_x = (top_left.x + bottom_right.x) / 2;
    const int center_y = (top_left.y + bottom_right.y) / 2;
    SetCursorPos(center_x, center_y);
    if (!cursor_hidden_) {
      ShowCursor(FALSE);
      cursor_hidden_ = true;
    }
    CG_LOG_INFO("鼠标捕获：开启（相对位移，Esc 仍透传）");
  } else {
    ClipCursor(nullptr);
    if (cursor_hidden_) {
      ShowCursor(TRUE);
      cursor_hidden_ = false;
    }
    CG_LOG_INFO("鼠标捕获：关闭（绝对坐标）");
  }
}

}  // namespace cg
