// 命令行参数与运行配置。编译期开关（CMake 注入）：
//   CG_ENABLE_WEBRTC=1 表示带 libwebrtc；CG_ZERO_COPY=1 表示支持 D3D11 零拷贝
#pragma once

#include <cstdint>
#include <string>
#include <vector>

#ifndef CG_ENABLE_WEBRTC
#define CG_ENABLE_WEBRTC 0
#endif
#ifndef CG_ZERO_COPY
#define CG_ZERO_COPY 0
#endif
#ifndef CG_DEFAULT_TRANSPORT_UDP
#define CG_DEFAULT_TRANSPORT_UDP 0
#endif

namespace cg {

constexpr const char* kAgentVersion = "0.2.0";

enum class TransportMode { kUdp, kWebRtc };

enum class ParseResult { kOk, kHelp, kError };

struct Config {
  std::string signaling_url = "ws://127.0.0.1:8443/ws";
  std::string session_id = "s1";
  std::string token;
  int width = 1920;
  int height = 1080;
  int fps = 60;
  int bitrate_kbps = 15000;
  uint16_t udp_port = 0;   // 0 表示由系统分配
  bool audio = true;
  bool input = true;
  bool cursor = true;      // 是否把系统光标合成进画面（--no-cursor 关闭）
  int fps_limit = 0;       // 0 表示与 --fps 相同
  TransportMode transport = TransportMode::kUdp;
  bool zero_copy = false;
  std::string log_level;
  // 解析过程中产生的提示（例如在 UDP 下忽略零拷贝），由 main 在日志初始化后打印
  std::vector<std::string> notes;
};

ParseResult ParseArgs(int argc, char** argv, Config* config, std::string* error);
std::string Usage();
const char* TransportModeName(TransportMode mode);

}  // namespace cg