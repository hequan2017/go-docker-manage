// cg-agent 入口：解析参数、初始化日志、打印关键参数、启动 App 主循环。
#include <windows.h>

#include <cstdint>
#include <cstdio>
#include <string>

extern "C" {
#include <libavutil/avutil.h>
}

#include "app.h"
#include "config.h"
#include "util/log.h"

namespace {

// 采集是物理像素；按显示器 DPI 感知可避免鼠标绝对坐标与画面比例不一致
void EnableDpiAwareness() {
  HMODULE user32 = GetModuleHandleW(L"user32.dll");
  if (user32) {
    using SetDpiAwarenessContextFn = BOOL(WINAPI*)(void*);
    auto set_context =
        reinterpret_cast<SetDpiAwarenessContextFn>(GetProcAddress(user32, "SetProcessDpiAwarenessContext"));
    if (set_context) {
      // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 在旧 SDK 里没有宏定义，直接用数值 -4
      if (set_context(reinterpret_cast<void*>(static_cast<intptr_t>(-4)))) return;
    }
  }
  SetProcessDPIAware();
}

std::string MaskToken(const std::string& token) {
  if (token.size() <= 12) return "***";
  return token.substr(0, 8) + "..." + token.substr(token.size() - 4);
}

void LogStartupConfig(const cg::Config& config) {
  CG_LOG_INFO("信令地址: %s", config.signaling_url.c_str());
  CG_LOG_INFO("会话: %s  令牌: %s", config.session_id.c_str(), MaskToken(config.token).c_str());
  CG_LOG_INFO("视频: %dx%d@%d（采集上限 %d）%dkbps", config.width, config.height, config.fps, config.fps_limit,
              config.bitrate_kbps);
  CG_LOG_INFO("传输: %s（默认 UDP 端口 %u，零拷贝 %s）", cg::TransportModeName(config.transport),
              static_cast<unsigned>(config.udp_port), config.zero_copy ? "开" : "关");
  CG_LOG_INFO("音频: %s  输入注入: %s", config.audio ? "开" : "关", config.input ? "开" : "关");
  CG_LOG_INFO("编译开关: CG_ENABLE_WEBRTC=%d CG_ZERO_COPY=%d", CG_ENABLE_WEBRTC, CG_ZERO_COPY);
  for (const std::string& note : config.notes) {
    CG_LOG_WARN("参数提示: %s", note.c_str());
  }
}

}  // namespace

int main(int argc, char** argv) {
  // 日志与 JSON 都是 UTF-8；控制台也切成 UTF-8，避免中文乱码
  SetConsoleOutputCP(CP_UTF8);
  SetConsoleCP(CP_UTF8);

  cg::Config config;
  std::string error;
  const cg::ParseResult parse_result = cg::ParseArgs(argc, argv, &config, &error);
  if (parse_result == cg::ParseResult::kHelp) {
    std::printf("%s", cg::Usage().c_str());
    return 0;
  }
  if (parse_result == cg::ParseResult::kError) {
    std::fprintf(stderr, "参数错误: %s\n\n%s", error.c_str(), cg::Usage().c_str());
    return 2;
  }

  cg::log::Init("cg-agent");
  if (!config.log_level.empty() && config.log_level == "debug") cg::log::SetLevel(cg::log::Level::kDebug);
  if (!config.log_level.empty() && config.log_level == "warn") cg::log::SetLevel(cg::log::Level::kWarn);
  if (!config.log_level.empty() && config.log_level == "error") cg::log::SetLevel(cg::log::Level::kError);

  CG_LOG_INFO("cg-agent %s 启动（%s %s）", cg::kAgentVersion, __DATE__, __TIME__);
  CG_LOG_INFO("日志文件: %s", cg::log::FilePath().c_str());
  CG_LOG_INFO("FFmpeg: %s", av_version_info());
  LogStartupConfig(config);

  EnableDpiAwareness();

  int exit_code = 0;
  {
    cg::App app(config);
    exit_code = app.Run();
  }

  CG_LOG_INFO("cg-agent 退出，代码 %d", exit_code);
  cg::log::Shutdown();
  return exit_code;
}
