#include "config.h"

#include <cstdlib>
#include <string>

namespace cg {
namespace {

bool StartsWith(const std::string& text, const char* prefix) {
  return text.rfind(prefix, 0) == 0;
}

}  // namespace

bool Config::Parse(int argc, char** argv, Config* out, std::string* error) {
  if (out == nullptr) return false;

  for (int i = 1; i < argc; ++i) {
    const std::string argument = argv[i];
    if (argument == "--help" || argument == "-h") {
      out->show_help = true;
      continue;
    }
    if (argument.rfind("--", 0) != 0) {
      if (error) *error = "无法识别的参数：" + argument;
      return false;
    }

    std::string name = argument.substr(2);
    std::string value;
    bool has_value = false;
    const size_t equals = name.find('=');
    if (equals != std::string::npos) {
      value = name.substr(equals + 1);
      name = name.substr(0, equals);
      has_value = true;
    }

    if (name == "fullscreen") {
      out->fullscreen = true;
      continue;
    }
    if (name == "no-audio") {
      out->no_audio = true;
      continue;
    }

    if (!has_value) {
      if (i + 1 >= argc) {
        if (error) *error = "--" + name + " 需要一个值";
        return false;
      }
      value = argv[++i];
    }

    if (name == "signaling") {
      out->signaling = value;
    } else if (name == "session") {
      out->session = value;
    } else if (name == "token") {
      out->token = value;
    } else if (name == "width" || name == "height") {
      char* end = nullptr;
      const long parsed = std::strtol(value.c_str(), &end, 10);
      if (end == nullptr || *end != '\0' || parsed < 160 || parsed > 7680) {
        if (error) *error = "--" + name + " 超出范围（160..7680）：" + value;
        return false;
      }
      if (name == "width") {
        out->width = static_cast<int>(parsed);
      } else {
        out->height = static_cast<int>(parsed);
      }
    } else {
      if (error) *error = "未知参数：--" + name;
      return false;
    }
  }

  if (out->show_help) return true;

  if (out->signaling.empty()) {
    if (error) *error = "缺少 --signaling（例如 ws://127.0.0.1:8443/ws）";
    return false;
  }
  if (!StartsWith(out->signaling, "ws://")) {
    if (error) *error = "--signaling 仅支持 ws://（wss 暂未实现）：" + out->signaling;
    return false;
  }
  if (out->session.empty()) {
    if (error) *error = "缺少 --session（必须与令牌 payload 里的 sid 一致）";
    return false;
  }
  return true;
}

std::string Config::Usage() {
  return std::string(
      "cg-player —— 云游戏播放端（Windows 原生）\n"
      "\n"
      "用法：\n"
      "  cg-player --signaling <ws://host:port/ws> --session <id> [选项]\n"
      "\n"
      "必填：\n"
      "  --signaling <url>   signaling 的 WebSocket 地址，例如 ws://192.168.1.10:8443/ws\n"
      "  --session <id>      会话 ID，必须与令牌 payload 里的 sid 一致\n"
      "\n"
      "可选：\n"
      "  --token <token>     播放端令牌；若 URL 里没有 token 参数会自动追加\n"
      "  --fullscreen        启动即全屏（无边框窗口，不是独占全屏）\n"
      "  --width <px>        初始窗口客户区宽度，默认 1280\n"
      "  --height <px>       初始窗口客户区高度，默认 720\n"
      "  --no-audio          关闭音频（WebRTC 模式下不播放远端音轨）\n"
      "\n"
      "热键：\n"
      "  F1 统计叠层   F9 鼠标捕获   F11 全屏   Ctrl+Shift+Q 退出\n"
      "  Esc 不拦截，透传为远端按键\n"
      "\n"
      "说明：\n"
      "  默认走 libwebrtc 收流（构建时找不到库会自动降级为裸 UDP）；\n"
      "  构建时加 -DCG_TRANSPORT=udp 可强制使用 UDP 回退链路。\n");
}

}  // namespace cg
