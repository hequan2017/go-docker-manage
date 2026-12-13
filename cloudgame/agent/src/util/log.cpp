#include "util/log.h"

#include <windows.h>

#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <mutex>
#include <string>

namespace cg {
namespace log {
namespace {

constexpr long long kMaxLogBytes = 16LL * 1024 * 1024;
constexpr const wchar_t* kFileName = L"agent.log";

std::mutex g_mutex;
FILE* g_file = nullptr;
std::atomic<int> g_level{static_cast<int>(Level::kInfo)};
std::atomic<bool> g_stderr{true};
std::string g_path;

const char* LevelTag(Level lv) {
  switch (lv) {
    case Level::kDebug: return "D";
    case Level::kInfo: return "I";
    case Level::kWarn: return "W";
    case Level::kError: return "E";
  }
  return "?";
}

std::wstring ToWide(const std::string& s) {
  if (s.empty()) return std::wstring();
  int len = MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), nullptr, 0);
  if (len <= 0) return std::wstring();
  std::wstring out(static_cast<size_t>(len), L'\0');
  MultiByteToWideChar(CP_UTF8, 0, s.data(), static_cast<int>(s.size()), &out[0], len);
  return out;
}

std::string ToUtf8(const std::wstring& w) {
  if (w.empty()) return std::string();
  int len = WideCharToMultiByte(CP_UTF8, 0, w.c_str(), static_cast<int>(w.size()), nullptr, 0, nullptr, nullptr);
  if (len <= 0) return std::string();
  std::string out(static_cast<size_t>(len), '\0');
  WideCharToMultiByte(CP_UTF8, 0, w.c_str(), static_cast<int>(w.size()), &out[0], len, nullptr, nullptr);
  return out;
}

bool EnsureDirRecursive(const std::wstring& dir) {
  if (dir.empty()) return false;
  if (GetFileAttributesW(dir.c_str()) != INVALID_FILE_ATTRIBUTES) return true;
  // 逐级创建，兼容 LOCALAPPDATA 之外的相对路径
  std::wstring cur;
  for (size_t i = 0; i < dir.size(); ++i) {
    cur.push_back(dir[i]);
    if (dir[i] == L'\\' || dir[i] == L'/') {
      if (cur.size() > 1 && cur[cur.size() - 1] == L':') continue;
      CreateDirectoryW(cur.c_str(), nullptr);
    }
  }
  CreateDirectoryW(dir.c_str(), nullptr);
  return GetFileAttributesW(dir.c_str()) != INVALID_FILE_ATTRIBUTES;
}

void FormatTimestamp(char* buf, size_t n) {
  SYSTEMTIME st;
  GetLocalTime(&st);
  std::snprintf(buf, n, "%04d-%02d-%02d %02d:%02d:%02d.%03d", static_cast<int>(st.wYear),
                static_cast<int>(st.wMonth), static_cast<int>(st.wDay), static_cast<int>(st.wHour),
                static_cast<int>(st.wMinute), static_cast<int>(st.wSecond), static_cast<int>(st.wMilliseconds));
}

const char* BaseName(const char* path) {
  const char* base = path;
  for (const char* p = path; *p; ++p) {
    if (*p == '/' || *p == '\\') base = p + 1;
  }
  return base;
}

Level ParseLevel(const char* s) {
  if (!s) return Level::kInfo;
  if (_stricmp(s, "debug") == 0) return Level::kDebug;
  if (_stricmp(s, "info") == 0) return Level::kInfo;
  if (_stricmp(s, "warn") == 0 || _stricmp(s, "warning") == 0) return Level::kWarn;
  if (_stricmp(s, "error") == 0) return Level::kError;
  return Level::kInfo;
}

}  // namespace

void Init(const char* app_dir_name) {
  std::lock_guard<std::mutex> lock(g_mutex);
  if (g_file) return;

  if (const char* env = std::getenv("CG_LOG_LEVEL")) {
    g_level.store(static_cast<int>(ParseLevel(env)));
  }

  std::wstring base;
  wchar_t env_buf[MAX_PATH * 2] = {0};
  DWORD n = GetEnvironmentVariableW(L"LOCALAPPDATA", env_buf, static_cast<DWORD>(sizeof(env_buf) / sizeof(env_buf[0])));
  if (n > 0 && n < sizeof(env_buf) / sizeof(env_buf[0])) base.assign(env_buf, n);

  std::wstring sub = ToWide(app_dir_name ? std::string(app_dir_name) : std::string("cg-agent"));
  std::wstring dir = base.empty() ? sub : base + L"\\" + sub;

  if (!EnsureDirRecursive(dir)) {
    std::fprintf(stderr, "[W] 无法创建日志目录，日志只输出到 stderr\n");
  } else {
    std::wstring file = dir + L"\\" + kFileName;
    WIN32_FILE_ATTRIBUTE_DATA fad;
    std::memset(&fad, 0, sizeof(fad));
    if (GetFileAttributesExW(file.c_str(), GetFileExInfoStandard, &fad)) {
      long long size = (static_cast<long long>(fad.nFileSizeHigh) << 32) | static_cast<long long>(fad.nFileSizeLow);
      if (size > kMaxLogBytes) {
        std::wstring backup = file + L".1";
        MoveFileExW(file.c_str(), backup.c_str(), MOVEFILE_REPLACE_EXISTING);
      }
    }
    FILE* fp = nullptr;
    if (_wfopen_s(&fp, file.c_str(), L"ab") == 0 && fp) {
      g_file = fp;
      g_path = ToUtf8(file);
    } else {
      std::fprintf(stderr, "[W] 打开日志文件失败（错误码 %lu），日志只输出到 stderr\n", GetLastError());
    }
  }
}

void Shutdown() {
  std::lock_guard<std::mutex> lock(g_mutex);
  if (g_file) {
    std::fflush(g_file);
    std::fclose(g_file);
    g_file = nullptr;
  }
}

void SetLevel(Level lv) { g_level.store(static_cast<int>(lv)); }
Level GetLevel() { return static_cast<Level>(g_level.load()); }
void SetStderr(bool enabled) { g_stderr.store(enabled); }
bool StderrEnabled() { return g_stderr.load(); }

std::string FilePath() {
  std::lock_guard<std::mutex> lock(g_mutex);
  return g_path;
}

void WriteF(Level lv, const char* file, int line, const char* fmt, ...) {
  if (static_cast<int>(lv) < g_level.load()) return;

  char msg[4096];
  msg[0] = '\0';
  va_list ap;
  va_start(ap, fmt);
  std::vsnprintf(msg, sizeof(msg), fmt, ap);
  va_end(ap);

  char ts[40];
  FormatTimestamp(ts, sizeof(ts));

  char body[4600];
  std::snprintf(body, sizeof(body), "%s [%s] [%5lu] %s (%s:%d)", ts, LevelTag(lv),
                static_cast<unsigned long>(GetCurrentThreadId()), msg, BaseName(file), line);

  std::lock_guard<std::mutex> lock(g_mutex);
  if (g_file) {
    std::fputs(body, g_file);
    std::fputc('\n', g_file);
    std::fflush(g_file);
  }
  if (g_stderr.load()) {
    std::fputs(body, stderr);
    std::fputc('\n', stderr);
    std::fflush(stderr);
  }
}

}  // namespace log
}  // namespace cg
