// 命令行配置。除 --signaling / --session 外都有默认值。
#pragma once

#include <string>

namespace cg {

struct Config {
  std::string signaling;  // ws://host:port/ws（wss 暂不支持）
  std::string session;    // 会话 ID，必须与令牌 payload 里的 sid 一致
  std::string token;      // 可选：作为 ?token= 追加到 WS URL
  bool fullscreen = false;
  bool no_audio = false;
  bool show_help = false;
  int width = 1280;
  int height = 720;

  static bool Parse(int argc, char** argv, Config* out, std::string* error);
  static std::string Usage();
};

}  // namespace cg
