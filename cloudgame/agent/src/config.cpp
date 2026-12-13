#include "config.h"

#include <cstdlib>
#include <cstring>
#include <string>

namespace cg {
namespace {

bool ParseInt(const std::string& text, long long* out) {
  if (text.empty()) return false;
  char* end = nullptr;
  const long long value = std::strtoll(text.c_str(), &end, 10);
  if (!end || *end != '\0') return false;
  *out = value;
  return true;
}

bool ParseTransport(const std::string& text, TransportMode* out) {
  if (text == "udp") {
    *out = TransportMode::kUdp;
    return true;
  }
  if (text == "webrtc" || text == "rtc") {
    *out = TransportMode::kWebRtc;
    return true;
  }
  return false;
}

}  // namespace

const char* TransportModeName(TransportMode mode) {
  return mode == TransportMode::kWebRtc ? "webrtc" : "udp";
}

std::string Usage() {
  return std::string(
      "cg-agent —— 云游戏实例 agent（Windows 原生，跑在游戏用户会话内）\n"
      "\n"
      "用法:\n"
      "  cg-agent --signaling ws://host:8443/ws --session s1 --token <token> [选项]\n"
      "\n"
      "必填:\n"
      "  --signaling <url>   信令地址（仅 ws://，例如 ws://127.0.0.1:8443/ws）\n"
      "  --session <id>      会话 ID，必须与令牌里的 sid 一致\n"
      "  --token <token>     signaling /api/token 签发的令牌\n"
      "\n"
      "视频:\n"
      "  --width <n>         编码宽度，默认 1920（必须为偶数）\n"
      "  --height <n>        编码高度，默认 1080（必须为偶数）\n"
      "  --fps <n>           目标帧率，默认 60\n"
      "  --bitrate <kbps>    目标码率，默认 15000\n"
      "  --fps-limit <n>     采集/入队帧率上限，默认等于 --fps（GPU 吃紧时降档用）\n"
      "  --no-cursor         不合成鼠标光标（默认合成；GPU 零拷贝路径本来就不合成）\n"
      "\n"
      "传输:\n"
      "  --transport <mode>  webrtc（默认，需编译时带 WebRTC）或 udp（bring-up 回退）\n"
      "  --udp-port <port>   UDP 本地端口，默认 0（系统分配），仅 udp 模式生效\n"
      "  --zero-copy         使用 D3D11 NV12 纹理直送（需编译时 CG_ZERO_COPY=ON）\n"
      "  --no-zero-copy      关闭零拷贝（默认）\n"
      "\n"
      "其他:\n"
      "  --no-audio          不采集/不发送音频\n"
      "  --no-input          不注入键鼠（只出画面）\n"
      "  --log-level <lv>    debug|info|warn|error，默认 info（也支持环境变量 CG_LOG_LEVEL）\n"
      "  --help, -h          显示本帮助\n"
      "\n"
      "示例:\n"
      "  cg-agent --signaling ws://127.0.0.1:8443/ws --session s1 --token eyJ... \\\n"
      "           --width 1920 --height 1080 --fps 60 --bitrate 15000\n");
}

ParseResult ParseArgs(int argc, char** argv, Config* config, std::string* error) {
  if (!config || !error) return ParseResult::kError;
  Config& c = *config;

#if defined(CG_ENABLE_WEBRTC) && CG_ENABLE_WEBRTC && !(defined(CG_DEFAULT_TRANSPORT_UDP) && CG_DEFAULT_TRANSPORT_UDP)
  c.transport = TransportMode::kWebRtc;
#else
  c.transport = TransportMode::kUdp;
#endif
#if defined(CG_ZERO_COPY) && CG_ZERO_COPY
  c.zero_copy = true;
#else
  c.zero_copy = false;
#endif

  for (int i = 1; i < argc; ++i) {
    std::string arg = argv[i] ? argv[i] : "";
    std::string inline_value;
    bool has_inline_value = false;
    const size_t equal = arg.find('=');
    if (arg.rfind("--", 0) == 0 && equal != std::string::npos) {
      inline_value = arg.substr(equal + 1);
      arg = arg.substr(0, equal);
      has_inline_value = true;
    }

    auto take_value = [&](std::string* out) -> bool {
      if (has_inline_value) {
        *out = inline_value;
        return true;
      }
      if (i + 1 >= argc || !argv[i + 1]) return false;
      *out = argv[++i];
      return true;
    };

    if (arg == "--help" || arg == "-h" || arg == "/?") return ParseResult::kHelp;

    if (arg == "--no-audio") {
      c.audio = false;
      continue;
    }
    if (arg == "--no-input") {
      c.input = false;
      continue;
    }
    if (arg == "--no-cursor") {
      c.cursor = false;
      continue;
    }
    if (arg == "--zero-copy") {
      c.zero_copy = true;
      continue;
    }
    if (arg == "--no-zero-copy") {
      c.zero_copy = false;
      continue;
    }

    std::string value;
    if (arg == "--signaling" || arg == "--session" || arg == "--token" || arg == "--width" || arg == "--height" ||
        arg == "--fps" || arg == "--bitrate" || arg == "--udp-port" || arg == "--fps-limit" ||
        arg == "--transport" || arg == "--log-level") {
      if (!take_value(&value)) {
        *error = arg + " 缺少参数值";
        return ParseResult::kError;
      }
    }

    long long number = 0;
    if (arg == "--signaling") {
      c.signaling_url = value;
    } else if (arg == "--session") {
      c.session_id = value;
    } else if (arg == "--token") {
      c.token = value;
    } else if (arg == "--width") {
      if (!ParseInt(value, &number)) {
        *error = "--width 必须是整数";
        return ParseResult::kError;
      }
      c.width = static_cast<int>(number);
    } else if (arg == "--height") {
      if (!ParseInt(value, &number)) {
        *error = "--height 必须是整数";
        return ParseResult::kError;
      }
      c.height = static_cast<int>(number);
    } else if (arg == "--fps") {
      if (!ParseInt(value, &number)) {
        *error = "--fps 必须是整数";
        return ParseResult::kError;
      }
      c.fps = static_cast<int>(number);
    } else if (arg == "--bitrate") {
      if (!ParseInt(value, &number)) {
        *error = "--bitrate 必须是整数（kbps）";
        return ParseResult::kError;
      }
      c.bitrate_kbps = static_cast<int>(number);
    } else if (arg == "--udp-port") {
      if (!ParseInt(value, &number)) {
        *error = "--udp-port 必须是整数";
        return ParseResult::kError;
      }
      if (number < 0 || number > 65535) {
        *error = "--udp-port 取值范围 0..65535";
        return ParseResult::kError;
      }
      c.udp_port = static_cast<uint16_t>(number);
    } else if (arg == "--fps-limit") {
      if (!ParseInt(value, &number)) {
        *error = "--fps-limit 必须是整数";
        return ParseResult::kError;
      }
      c.fps_limit = static_cast<int>(number);
    } else if (arg == "--transport") {
      if (!ParseTransport(value, &c.transport)) {
        *error = "--transport 只支持 webrtc 或 udp";
        return ParseResult::kError;
      }
    } else if (arg == "--log-level") {
      c.log_level = value;
    } else {
      *error = "未知参数: " + arg;
      return ParseResult::kError;
    }
  }

  if (c.signaling_url.rfind("ws://", 0) != 0 && c.signaling_url.rfind("wss://", 0) != 0) {
    *error = "--signaling 必须以 ws:// 开头";
    return ParseResult::kError;
  }
  if (c.session_id.empty()) {
    *error = "--session 不能为空";
    return ParseResult::kError;
  }
  if (c.token.empty()) {
    *error = "--token 不能为空（用 signaling 的 POST /api/token 签发）";
    return ParseResult::kError;
  }
  if (c.width <= 0 || c.height <= 0 || (c.width % 2) != 0 || (c.height % 2) != 0) {
    *error = "--width/--height 必须是正偶数（NV12 要求 2 的倍数）";
    return ParseResult::kError;
  }
  if (c.fps <= 0 || c.fps > 240) {
    *error = "--fps 取值范围 1..240";
    return ParseResult::kError;
  }
  if (c.bitrate_kbps < 500 || c.bitrate_kbps > 200000) {
    *error = "--bitrate 取值范围 500..200000 kbps";
    return ParseResult::kError;
  }
  if (c.fps_limit <= 0) c.fps_limit = c.fps;
  if (c.fps_limit > c.fps) {
    c.notes.push_back("--fps-limit 大于 --fps，已按 --fps 处理");
    c.fps_limit = c.fps;
  }
#if !(defined(CG_ENABLE_WEBRTC) && CG_ENABLE_WEBRTC)
  if (c.transport == TransportMode::kWebRtc) {
    *error = "本程序未编译 WebRTC 支持（CMake 未找到 libwebrtc），请用 --transport udp 或重新配置 CMake";
    return ParseResult::kError;
  }
#endif
  if (c.transport == TransportMode::kUdp && c.zero_copy) {
    c.notes.push_back("UDP 传输只支持 CPU NV12 帧，已关闭零拷贝");
    c.zero_copy = false;
  }
  return ParseResult::kOk;
}

}  // namespace cg