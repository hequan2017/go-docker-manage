// 命令行配置。除 --signaling / --session 外都有默认值。
#pragma once

#include <string>

namespace cg {

struct Config {
  std::string signaling;  // ws://host:port/ws（wss 暂不支持）
  std::string session;    // 会话 ID，必须与令牌 payload 里的 sid 一致
  std::string token;      // 可选：作为 ?token= 追加到 WS URL
  // 可选：控制面会话心跳。三项必须同时提供（控制面用户 JWT + 数字会话 id），
  // 未提供时完全不发心跳（会话会在 90 秒后被控制面判定超时结算）。
  std::string control;        // http(s)://host:port[/prefix]
  std::string control_token;  // 控制面用户 JWT（不是串流令牌）
  long long control_session_id = 0;
  bool fullscreen = false;
  bool no_audio = false;
  bool show_help = false;
  int width = 1280;
  int height = 720;

  static bool Parse(int argc, char** argv, Config* out, std::string* error);
  static std::string Usage();
};

}  // namespace cg
