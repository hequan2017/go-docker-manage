// 播放端日志：写入 %LOCALAPPDATA%\cg-player\player.log（失败时退回当前目录），
// 同时输出到调试器和控制台，方便前台排查。
#pragma once

#include <string>

namespace cg {

bool LogInit();
void LogShutdown();

// UTF-8 路径，便于打印/排障；未初始化时为空。
const std::string& LogFilePath();

// 线程安全；每行带本地时间与级别。格式化失败时按原样输出。
void LogWrite(const char* level, const char* format, ...);

}  // namespace cg

#define CG_LOG_INFO(...) ::cg::LogWrite("INFO", __VA_ARGS__)
#define CG_LOG_WARN(...) ::cg::LogWrite("WARN", __VA_ARGS__)
#define CG_LOG_ERROR(...) ::cg::LogWrite("ERROR", __VA_ARGS__)
