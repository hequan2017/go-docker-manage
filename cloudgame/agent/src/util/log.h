// 轻量日志：同时写 %LOCALAPPDATA%\cg-agent\agent.log 与 stderr（UTF-8）
#pragma once

#include <atomic>
#include <string>

namespace cg {
namespace log {

enum class Level { kDebug = 0, kInfo = 1, kWarn = 2, kError = 3 };

// 初始化日志：建目录、按需轮转、以追加方式打开 agent.log。
// app_dir_name 为 %LOCALAPPDATA% 下的子目录名（本项目固定 "cg-agent"）。
void Init(const char* app_dir_name);
void Shutdown();

void SetLevel(Level lv);
Level GetLevel();
void SetStderr(bool enabled);
bool StderrEnabled();

// 日志文件完整路径（UTF-8）。未初始化或打开失败时为空串。
std::string FilePath();

// printf 风格写入，由下面的宏补上文件与行号。写完立即 fflush，便于故障现场取证。
void WriteF(Level lv, const char* file, int line, const char* fmt, ...);

}  // namespace log
}  // namespace cg

#define CG_LOG_DEBUG(...) ::cg::log::WriteF(::cg::log::Level::kDebug, __FILE__, __LINE__, __VA_ARGS__)
#define CG_LOG_INFO(...) ::cg::log::WriteF(::cg::log::Level::kInfo, __FILE__, __LINE__, __VA_ARGS__)
#define CG_LOG_WARN(...) ::cg::log::WriteF(::cg::log::Level::kWarn, __FILE__, __LINE__, __VA_ARGS__)
#define CG_LOG_ERROR(...) ::cg::log::WriteF(::cg::log::Level::kError, __FILE__, __LINE__, __VA_ARGS__)
