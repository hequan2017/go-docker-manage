#include "input/input_injector.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>

#include <cstring>

#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

// 需要 KEYEVENTF_EXTENDEDKEY 的按键（右侧/导航/小键盘除号等）
bool IsExtendedKey(unsigned vk) {
  switch (vk) {
    case VK_RMENU:
    case VK_RCONTROL:
    case VK_INSERT:
    case VK_DELETE:
    case VK_HOME:
    case VK_END:
    case VK_PRIOR:
    case VK_NEXT:
    case VK_LEFT:
    case VK_RIGHT:
    case VK_UP:
    case VK_DOWN:
    case VK_NUMLOCK:
    case VK_DIVIDE:
    case VK_LWIN:
    case VK_RWIN:
    case VK_APPS:
    case VK_SNAPSHOT:
      return true;
    default:
      return false;
  }
}

bool SendOne(INPUT* input) {
  const UINT sent = SendInput(1, input, sizeof(INPUT));
  if (sent != 1) {
    CG_LOG_DEBUG("SendInput 失败: %s", win::LastErrorString().c_str());
    return false;
  }
  return true;
}

}  // namespace

InputInjector::InputInjector() = default;
InputInjector::~InputInjector() { ReleaseAll(); }

size_t InputInjector::Inject(const uint8_t* data, size_t len) {
  if (!enabled_.load() || !data || len == 0) return 0;

  const size_t count = len / sizeof(InputEvent);
  if (count == 0) {
    CG_LOG_WARN("输入帧长度 %zu 不足一个 InputEvent（%zu 字节），丢弃", len, sizeof(InputEvent));
    return 0;
  }
  if (len % sizeof(InputEvent) != 0) {
    CG_LOG_DEBUG("输入帧长度 %zu 不是 %zu 的整数倍，尾部 %zu 字节被忽略", len, sizeof(InputEvent),
                 len % sizeof(InputEvent));
  }

  // 整批事件持锁注入：SendInput 本身是微秒级，锁竞争可以忽略；
  // 同时保证 focus 事件里的 ReleaseAllLocked 与普通按键状态更新原子。
  std::lock_guard<std::mutex> lock(mutex_);
  size_t applied = 0;
  for (size_t i = 0; i < count; ++i) {
    InputEvent event;
    std::memcpy(&event, data + i * sizeof(InputEvent), sizeof(InputEvent));
    last_seq_ = event.seq;
    if (InjectOne(event)) {
      ++applied;
      injected_events_.fetch_add(1);
    } else {
      failed_events_.fetch_add(1);
    }
  }
  return applied;
}

bool InputInjector::InjectOne(const InputEvent& event) {
  switch (static_cast<InputType>(event.type)) {
    case InputType::kKey: return InjectKey(event);
    case InputType::kMouseMove: return InjectMouseMove(event);
    case InputType::kMouseButton: return InjectMouseButton(event);
    case InputType::kMouseWheel: return InjectMouseWheel(event);
    case InputType::kGamepad:
      // TODO: 手柄走 XInput 虚拟手柄（ViGEmBus）或 Raw Input 转发
      return false;
    case InputType::kFocus: {
      // 焦点事件：失去焦点（|| flag 为 0）时释放所有按键，避免粘键
      const bool gained = (event.flags & kInputDown) != 0;
      if (!gained) ReleaseAllLocked();  // 已持有 mutex_（Inject 调用链）
      return true;
    }
    default:
      CG_LOG_DEBUG("未知输入类型 %u，忽略", static_cast<unsigned>(event.type));
      return false;
  }
}

bool InputInjector::InjectKey(const InputEvent& event) {
  const bool down = (event.flags & kInputDown) != 0;
  const bool up = (event.flags & kInputUp) != 0;
  if (!down && !up) return false;

  const unsigned vk = event.code;
  if (vk == 0 || vk > 0xFF) return false;

  // player 会把 Raw Input 的扫描码放进按键事件的 x（协议未占用该字段），优先采用：
  // 这样非 US 布局、多媒体键也能按物理键位注入；x 非法时退回 MapVirtualKey。
  UINT scancode = 0;
  if (event.x > 0 && event.x <= 0xFF) {
    scancode = static_cast<UINT>(event.x);
  } else {
    scancode = MapVirtualKeyW(vk, MAPVK_VK_TO_VSC);
  }
  if (scancode == 0) {
    CG_LOG_DEBUG("VK 0x%02X 无法映射扫描码，忽略", vk);
    return false;
  }

  INPUT input{};
  input.type = INPUT_KEYBOARD;
  input.ki.wVk = 0;
  input.ki.wScan = static_cast<WORD>(scancode);
  input.ki.dwFlags = KEYEVENTF_SCANCODE;
  if (IsExtendedKey(vk)) input.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
  if (up) input.ki.dwFlags |= KEYEVENTF_KEYUP;

  if (!SendOne(&input)) return false;
  if (down) {
    pressed_keys_[vk] = scancode;
  } else {
    pressed_keys_.erase(vk);
  }
  return true;
}

bool InputInjector::InjectMouseMove(const InputEvent& event) {
  INPUT input{};
  input.type = INPUT_MOUSE;
  if ((event.flags & kInputRelative) != 0) {
    input.mi.dx = event.x;
    input.mi.dy = event.y;
    input.mi.dwFlags = MOUSEEVENTF_MOVE;
  } else {
    // 绝对坐标：0..65535 映射到整个虚拟桌面；越界值钳位，避免异常输入把指针甩到屏幕外。
    input.mi.dx = event.x < 0 ? 0 : (event.x > 65535 ? 65535 : event.x);
    input.mi.dy = event.y < 0 ? 0 : (event.y > 65535 ? 65535 : event.y);
    input.mi.dwFlags = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
  }
  return SendOne(&input);
}

bool InputInjector::InjectMouseButton(const InputEvent& event) {
  const bool down = (event.flags & kInputDown) != 0;
  const bool up = (event.flags & kInputUp) != 0;
  if (!down && !up) return false;

  INPUT input{};
  input.type = INPUT_MOUSE;
  unsigned bit = 0;
  switch (event.code) {
    case 0:
      input.mi.dwFlags = down ? MOUSEEVENTF_LEFTDOWN : MOUSEEVENTF_LEFTUP;
      bit = 1u << 0;
      break;
    case 1:
      input.mi.dwFlags = down ? MOUSEEVENTF_RIGHTDOWN : MOUSEEVENTF_RIGHTUP;
      bit = 1u << 1;
      break;
    case 2:
      input.mi.dwFlags = down ? MOUSEEVENTF_MIDDLEDOWN : MOUSEEVENTF_MIDDLEUP;
      bit = 1u << 2;
      break;
    case 3:
      input.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP;
      input.mi.mouseData = XBUTTON1;
      bit = 1u << 3;
      break;
    case 4:
      input.mi.dwFlags = down ? MOUSEEVENTF_XDOWN : MOUSEEVENTF_XUP;
      input.mi.mouseData = XBUTTON2;
      bit = 1u << 4;
      break;
    default:
      return false;
  }
  if (!SendOne(&input)) return false;
  if (down) {
    pressed_buttons_ |= bit;
  } else {
    pressed_buttons_ &= ~bit;
  }
  return true;
}

bool InputInjector::InjectMouseWheel(const InputEvent& event) {
  if (event.wheel == 0) return false;
  INPUT input{};
  input.type = INPUT_MOUSE;
  input.mi.dwFlags = MOUSEEVENTF_WHEEL;
  input.mi.mouseData = static_cast<DWORD>(event.wheel);
  return SendOne(&input);
}

void InputInjector::ReleaseAll() {
  std::lock_guard<std::mutex> lock(mutex_);
  ReleaseAllLocked();
}

void InputInjector::ReleaseAllLocked() {
  for (const auto& entry : pressed_keys_) {
    // 用按下时实际注入的扫描码回放抬起，避免“注入用 player 扫描码、释放用本机 MapVirtualKey”
    // 不一致导致非 US 布局下按键卡住。
    INPUT input{};
    input.type = INPUT_KEYBOARD;
    input.ki.wScan = static_cast<WORD>(entry.second & 0xFF);
    input.ki.dwFlags = KEYEVENTF_SCANCODE | KEYEVENTF_KEYUP;
    if (IsExtendedKey(entry.first)) input.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
    SendInput(1, &input, sizeof(INPUT));
  }
  pressed_keys_.clear();

  if (pressed_buttons_ & (1u << 0)) {
    INPUT input{};
    input.type = INPUT_MOUSE;
    input.mi.dwFlags = MOUSEEVENTF_LEFTUP;
    SendInput(1, &input, sizeof(INPUT));
  }
  if (pressed_buttons_ & (1u << 1)) {
    INPUT input{};
    input.type = INPUT_MOUSE;
    input.mi.dwFlags = MOUSEEVENTF_RIGHTUP;
    SendInput(1, &input, sizeof(INPUT));
  }
  if (pressed_buttons_ & (1u << 2)) {
    INPUT input{};
    input.type = INPUT_MOUSE;
    input.mi.dwFlags = MOUSEEVENTF_MIDDLEUP;
    SendInput(1, &input, sizeof(INPUT));
  }
  if (pressed_buttons_ & (1u << 3)) {
    INPUT input{};
    input.type = INPUT_MOUSE;
    input.mi.dwFlags = MOUSEEVENTF_XUP;
    input.mi.mouseData = XBUTTON1;
    SendInput(1, &input, sizeof(INPUT));
  }
  if (pressed_buttons_ & (1u << 4)) {
    INPUT input{};
    input.type = INPUT_MOUSE;
    input.mi.dwFlags = MOUSEEVENTF_XUP;
    input.mi.mouseData = XBUTTON2;
    SendInput(1, &input, sizeof(INPUT));
  }
  pressed_buttons_ = 0;
}

}  // namespace cg
