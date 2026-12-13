// 按键闪屏时延测试工具：全屏黑底，按 F 闪白 50ms，记录 QPC 时间戳。
// 配合 240fps 手机慢动作拍屏，计算端到端时延；也可自动循环，便于批量采样。

#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <cstdio>
#include <cstdlib>
#include <cstring>

namespace {

constexpr int kFlashMs = 50;
constexpr UINT_PTR kAutoTimer = 1;

HWND g_hwnd = nullptr;
bool g_flashing = false;
bool g_auto = false;
int g_seq = 0;
FILE* g_csv = nullptr;
LARGE_INTEGER g_freq{};
LARGE_INTEGER g_start{};

double NowMs() {
  LARGE_INTEGER now;
  QueryPerformanceCounter(&now);
  return (now.QuadPart - g_start.QuadPart) * 1000.0 / g_freq.QuadPart;
}

void LogLine(const char* fmt, ...) {
  va_list args;
  va_start(args, fmt);
  vprintf(fmt, args);
  va_end(args);
  printf("\n");
  fflush(stdout);
}

void FlashOnce() {
  if (g_flashing) return;
  g_flashing = true;
  const double key_ms = NowMs();
  HDC dc = GetDC(g_hwnd);
  RECT rc;
  GetClientRect(g_hwnd, &rc);
  HBRUSH white = CreateSolidBrush(RGB(255, 255, 255));
  FillRect(dc, &rc, white);
  DeleteObject(white);
  ReleaseDC(g_hwnd, dc);

  const double flash_start = NowMs();
  Sleep(kFlashMs);

  InvalidateRect(g_hwnd, nullptr, TRUE);
  UpdateWindow(g_hwnd);
  const double flash_end = NowMs();

  ++g_seq;
  LogLine("[%d] key=%.3fms flash=%.3f..%.3fms", g_seq, key_ms, flash_start, flash_end);
  if (g_csv) {
    fprintf(g_csv, "%d,%.3f,%.3f,%.3f\n", g_seq, key_ms, flash_start, flash_end);
    fflush(g_csv);
  }
  g_flashing = false;
}

LRESULT CALLBACK WndProc(HWND hwnd, UINT msg, WPARAM wparam, LPARAM lparam) {
  switch (msg) {
    case WM_PAINT: {
      PAINTSTRUCT ps;
      HDC dc = BeginPaint(hwnd, &ps);
      RECT rc;
      GetClientRect(hwnd, &rc);
      HBRUSH black = CreateSolidBrush(RGB(0, 0, 0));
      FillRect(dc, &rc, black);
      DeleteObject(black);
      EndPaint(hwnd, &ps);
      return 0;
    }
    case WM_KEYDOWN:
      if (wparam == VK_ESCAPE) {
        PostQuitMessage(0);
      } else if (wparam == 'F') {
        FlashOnce();
      } else if (wparam == 'A') {
        g_auto = !g_auto;
        if (g_auto) {
          SetTimer(hwnd, kAutoTimer, 2000, nullptr);
          LogLine("自动模式：每 2 秒闪一次，再按 A 关闭");
        } else {
          KillTimer(hwnd, kAutoTimer);
          LogLine("自动模式关闭");
        }
      }
      return 0;
    case WM_TIMER:
      if (wparam == kAutoTimer) FlashOnce();
      return 0;
    case WM_DESTROY:
      PostQuitMessage(0);
      return 0;
    default:
      return DefWindowProc(hwnd, msg, wparam, lparam);
  }
}

}  // namespace

int main(int argc, char** argv) {
  const char* csv_path = "latency-flash.csv";
  for (int i = 1; i < argc; ++i) {
    if (std::strcmp(argv[i], "--csv") == 0 && i + 1 < argc) csv_path = argv[++i];
    if (std::strcmp(argv[i], "--auto") == 0) g_auto = true;
  }

  QueryPerformanceFrequency(&g_freq);
  QueryPerformanceCounter(&g_start);
  g_csv = std::fopen(csv_path, "w");
  if (g_csv) std::fprintf(g_csv, "seq,key_ms,flash_start_ms,flash_end_ms\n");

  SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
  HINSTANCE inst = GetModuleHandle(nullptr);
  WNDCLASSEX wc{};
  wc.cbSize = sizeof(wc);
  wc.style = CS_HREDRAW | CS_VREDRAW;
  wc.lpfnWndProc = WndProc;
  wc.hInstance = inst;
  wc.hCursor = nullptr;
  wc.hbrBackground = CreateSolidBrush(RGB(0, 0, 0));
  wc.lpszClassName = L"CgLatencyFlash";
  if (!RegisterClassEx(&wc)) {
    std::printf("RegisterClassEx 失败: %lu\n", GetLastError());
    return 1;
  }

  const int w = GetSystemMetrics(SM_CXSCREEN);
  const int h = GetSystemMetrics(SM_CYSCREEN);
  g_hwnd = CreateWindowEx(WS_EX_TOPMOST | WS_EX_TOOLWINDOW, wc.lpszClassName, L"cg-latency-flash",
                          WS_POPUP, 0, 0, w, h, nullptr, nullptr, inst, nullptr);
  if (!g_hwnd) {
    std::printf("CreateWindowEx 失败: %lu\n", GetLastError());
    return 1;
  }
  ShowWindow(g_hwnd, SW_SHOW);
  UpdateWindow(g_hwnd);
  ShowCursor(FALSE);

  std::printf("按键闪屏时延测试\n");
  std::printf("  F  闪一次（记录 CSV）\n");
  std::printf("  A  自动每 2 秒闪一次\n");
  std::printf("  ESC 退出\n");
  std::printf("  CSV: %s\n", csv_path);
  if (g_auto) SetTimer(g_hwnd, kAutoTimer, 2000, nullptr);

  MSG msg;
  while (GetMessage(&msg, nullptr, 0, 0)) {
    TranslateMessage(&msg);
    DispatchMessage(&msg);
  }
  if (g_csv) std::fclose(g_csv);
  return 0;
}
