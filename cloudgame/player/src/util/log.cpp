#include "util/log.h"

#include <windows.h>

#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <mutex>
#include <string>

#include "util/text.h"

namespace cg {
namespace {

std::mutex g_log_mutex;
FILE* g_log_file = nullptr;
std::string g_log_path;

constexpr unsigned long long kMaxLogSizeBytes = 8ull * 1024ull * 1024ull;

// 优先 %LOCALAPPDATA%\cg-player\player.log；拿不到环境变量时退回当前目录。
std::wstring BuildLogPath() {
  wchar_t buffer[512] = {};
  const DWORD length = GetEnvironmentVariableW(L"LOCALAPPDATA", buffer,
                                               static_cast<DWORD>(sizeof(buffer) / sizeof(buffer[0])));
  std::filesystem::path directory;
  if (length > 0 && length < sizeof(buffer) / sizeof(buffer[0])) {
    directory = std::filesystem::path(std::wstring(buffer, length)) / L"cg-player";
  } else {
    directory = std::filesystem::path(L".\\cg-player");
  }
  std::error_code error;
  std::filesystem::create_directories(directory, error);
  if (error) {
    return L"player.log";
  }
  return (directory / L"player.log").wstring();
}

std::string Timestamp() {
  SYSTEMTIME now{};
  GetLocalTime(&now);
  char buffer[64] = {};
  snprintf(buffer, sizeof(buffer), "%04d-%02d-%02d %02d:%02d:%02d.%03d", now.wYear, now.wMonth,
           now.wDay, now.wHour, now.wMinute, now.wSecond, now.wMilliseconds);
  return std::string(buffer);
}

}  // namespace

bool LogInit() {
  std::lock_guard<std::mutex> lock(g_log_mutex);
  if (g_log_file) return true;

  const std::wstring path = BuildLogPath();
  std::error_code error;
  if (std::filesystem::exists(path, error) && !error &&
      std::filesystem::file_size(path, error) > kMaxLogSizeBytes && !error) {
    // 超过 8MB 轮转一次，保留上一份便于回看崩溃现场
    const std::wstring backup = path + L".1";
    std::filesystem::remove(backup, error);
    std::filesystem::rename(path, backup, error);
  }

  if (_wfopen_s(&g_log_file, path.c_str(), L"ab") != 0 || g_log_file == nullptr) {
    g_log_file = nullptr;
    return false;
  }
  g_log_path = WideToUtf8(path);
  return true;
}

void LogShutdown() {
  std::lock_guard<std::mutex> lock(g_log_mutex);
  if (g_log_file) {
    fflush(g_log_file);
    fclose(g_log_file);
    g_log_file = nullptr;
  }
}

const std::string& LogFilePath() { return g_log_path; }

void LogWrite(const char* level, const char* format, ...) {
  char message[2048] = {};
  va_list args;
  va_start(args, format);
  vsnprintf(message, sizeof(message), format, args);
  va_end(args);

  const std::string line = Timestamp() + " [" + (level ? level : "INFO") + "] " + message + "\n";

  std::lock_guard<std::mutex> lock(g_log_mutex);
  if (g_log_file) {
    fwrite(line.data(), 1, line.size(), g_log_file);
    fflush(g_log_file);
  }
  OutputDebugStringA(line.c_str());
  fputs(line.c_str(), stderr);
}

}  // namespace cg
