#include "util/win_util.h"

#include <windows.h>

#include <chrono>
#include <cstdio>
#include <string>

namespace cg {
namespace win {
namespace {

std::string FormatWinMessage(unsigned long code) {
  wchar_t* buf = nullptr;
  const DWORD flags = FORMAT_MESSAGE_ALLOCATE_BUFFER | FORMAT_MESSAGE_FROM_SYSTEM | FORMAT_MESSAGE_IGNORE_INSERTS;
  const DWORD n = FormatMessageW(flags, nullptr, code, MAKELANGID(LANG_NEUTRAL, SUBLANG_DEFAULT),
                                 reinterpret_cast<wchar_t*>(&buf), 0, nullptr);
  std::string text;
  if (n > 0 && buf) {
    text = Utf16ToUtf8(buf);
    // 去掉系统消息末尾的换行与句点
    while (!text.empty() && (text.back() == '\r' || text.back() == '\n' || text.back() == ' ' || text.back() == '.')) {
      text.pop_back();
    }
  }
  if (buf) LocalFree(buf);
  return text;
}

}  // namespace

std::string HResultToString(long hr) {
  char hex[32];
  std::snprintf(hex, sizeof(hex), "0x%08lX", static_cast<unsigned long>(hr));
  const std::string msg = FormatWinMessage(static_cast<unsigned long>(hr));
  if (msg.empty()) return std::string(hex);
  return std::string(hex) + " (" + msg + ")";
}

std::string LastErrorString() { return LastErrorString(GetLastError()); }

std::string LastErrorString(unsigned long code) {
  char hex[32];
  std::snprintf(hex, sizeof(hex), "0x%08lX", code);
  const std::string msg = FormatWinMessage(code);
  if (msg.empty()) return std::string(hex);
  return std::string(hex) + " (" + msg + ")";
}

std::string Utf16ToUtf8(const wchar_t* w) {
  if (!w || !*w) return std::string();
  const int len = WideCharToMultiByte(CP_UTF8, 0, w, -1, nullptr, 0, nullptr, nullptr);
  if (len <= 1) return std::string();
  std::string out(static_cast<size_t>(len - 1), '\0');
  WideCharToMultiByte(CP_UTF8, 0, w, -1, &out[0], len, nullptr, nullptr);
  return out;
}

std::wstring Utf8ToUtf16(const std::string& s) {
  if (s.empty()) return std::wstring();
  const int len = MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (len <= 0) return std::wstring();
  std::wstring out(static_cast<size_t>(len), L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), &out[0], len);
  return out;
}

int64_t NowMs() {
  using namespace std::chrono;
  return duration_cast<milliseconds>(steady_clock::now().time_since_epoch()).count();
}

int64_t NowUs() {
  using namespace std::chrono;
  return duration_cast<microseconds>(steady_clock::now().time_since_epoch()).count();
}

int64_t WallMs() {
  using namespace std::chrono;
  return duration_cast<milliseconds>(system_clock::now().time_since_epoch()).count();
}

std::string HumanBytes(uint64_t bytes) {
  const char* units[] = {"B", "KiB", "MiB", "GiB"};
  double v = static_cast<double>(bytes);
  int i = 0;
  while (v >= 1024.0 && i < 3) {
    v /= 1024.0;
    ++i;
  }
  char buf[32];
  std::snprintf(buf, sizeof(buf), "%.2f%s", v, units[i]);
  return std::string(buf);
}

}  // namespace win
}  // namespace cg
