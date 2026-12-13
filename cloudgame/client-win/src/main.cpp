// Windows 入口：启用 Per-Monitor DPI 感知、初始化 COM，然后交给 App 跑消息循环。
#include <windows.h>
#include <objbase.h>

#include "app.h"

namespace {

// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 的值是 -4；用常量避免依赖新 SDK 头文件宏。
constexpr intptr_t kPerMonitorAwareV2 = -4;

void EnableDpiAwareness() {
  HMODULE user32 = GetModuleHandleW(L"user32.dll");
  if (user32) {
    using SetContextFn = BOOL(WINAPI*)(HANDLE);
    auto setContext = reinterpret_cast<SetContextFn>(
        GetProcAddress(user32, "SetProcessDpiAwarenessContext"));
    if (setContext && setContext(reinterpret_cast<HANDLE>(kPerMonitorAwareV2))) return;
    using SetAwareFn = BOOL(WINAPI*)();
    auto setAware = reinterpret_cast<SetAwareFn>(GetProcAddress(user32, "SetProcessDPIAware"));
    if (setAware) setAware();
  }
}

}  // namespace

int APIENTRY wWinMain(HINSTANCE instance, HINSTANCE, LPWSTR, int) {
  EnableDpiAwareness();
  const HRESULT hr = CoInitializeEx(nullptr, COINIT_APARTMENTTHREADED | COINIT_DISABLE_OLE1DDE);

  int result = 1;
  {
    cg::App app;
    if (app.Init(instance)) {
      result = app.Run();
    } else {
      MessageBoxW(nullptr, L"客户端初始化失败，请确认系统支持 Direct2D。", L"启动失败",
                  MB_OK | MB_ICONERROR);
    }
  }

  if (SUCCEEDED(hr)) CoUninitialize();
  return result;
}
