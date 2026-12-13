// cg-player 入口：初始化日志、解析参数、启动 App。
#include <windows.h>

#include <mmsystem.h>

#include <cstdio>
#include <string>

#include "app.h"
#include "config.h"
#include "net/net_init.h"
#include "util/log.h"

int main(int argc, char** argv) {
  // 控制台按 UTF-8 输出中文日志（Windows Terminal / VS 输出窗口均可读）。
  SetConsoleOutputCP(CP_UTF8);

  if (!cg::LogInit()) {
    fprintf(stderr, "警告：无法创建日志文件，日志仅输出到控制台/调试器\n");
  }

  cg::Config config;
  std::string error;
  if (!cg::Config::Parse(argc, argv, &config, &error)) {
    fprintf(stderr, "参数错误：%s\n\n%s", error.c_str(), cg::Config::Usage().c_str());
    cg::LogShutdown();
    return 2;
  }
  if (config.show_help) {
    fputs(cg::Config::Usage().c_str(), stdout);
    cg::LogShutdown();
    return 0;
  }

  CG_LOG_INFO("================ cg-player 启动 ================");
  CG_LOG_INFO("日志文件：%s", cg::LogFilePath().c_str());
  CG_LOG_INFO("启动参数：signaling=%s，session=%s，token=%s，fullscreen=%s，audio=%s，窗口=%dx%d",
              config.signaling.c_str(), config.session.c_str(),
              config.token.empty() ? "(未提供)" : "(已提供)", config.fullscreen ? "是" : "否",
              config.no_audio ? "关闭" : "开启", config.width, config.height);

  if (!cg::NetStartup(&error)) {
    CG_LOG_ERROR("Winsock 初始化失败：%s", error.c_str());
    fprintf(stderr, "Winsock 初始化失败：%s\n", error.c_str());
    cg::LogShutdown();
    return 1;
  }

  // WASAPI 共享模式与音频抖动缓冲对定时器精度敏感，1ms 精度能减少欠载。
  timeBeginPeriod(1);
  // 按 96 DPI 布局窗口与叠层，避免系统缩放导致窗口尺寸与渲染目标不一致。
  SetProcessDPIAware();

  int exit_code = 0;
  {
    cg::App app(GetModuleHandleW(nullptr), config);
    if (!app.Init(&error)) {
      CG_LOG_ERROR("播放端初始化失败：%s", error.c_str());
      fprintf(stderr, "播放端初始化失败：%s\n", error.c_str());
      exit_code = 1;
    } else {
      exit_code = app.Run();
    }
  }

  timeEndPeriod(1);
  cg::NetCleanup();
  CG_LOG_INFO("================ cg-player 退出（code=%d） ================", exit_code);
  cg::LogShutdown();
  return exit_code;
}
