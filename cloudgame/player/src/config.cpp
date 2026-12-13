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
    } else if (name == "control") {
      out->control = value;
    } else if (name == "control-token") {
      out->control_token = value;
    } else if (name == "session-id") {
      char* end = nullptr;
      const long long parsed = std::strtoll(value.c_str(), &end, 10);
      if (end == nullptr || *end != '\0' || parsed <= 0) {
        if (error) *error = "--session-id 必须是正整数（控制面会话 id）：" + value;
        return false;
      }
      out->control_session_id = parsed;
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

  // 控制面心跳三项要么都给、要么都不给：半套配置会让运行期才发现心跳发不出去。
  const bool has_control = !out->control.empty();
  const bool has_control_token = !out->control_token.empty();
  const bool has_session_id = out->control_session_id > 0;
  const int control_fields = (has_control ? 1 : 0) + (has_control_token ? 1 : 0) +
                             (has_session_id ? 1 : 0);
  if (control_fields != 0 && control_fields != 3) {
    std::string missing;
    if (!has_control) missing += " --control";
    if (!has_control_token) missing += " --control-token";
    if (!has_session_id) missing += " --session-id";
    if (error) {
      *error =
          "控制面心跳需要同时提供 --control、--control-token、--session-id；缺少：" + missing;
    }
    return false;
  }
  if (has_control && out->control.rfind("http://", 0) != 0 &&
      out->control.rfind("https://", 0) != 0) {
    if (error) *error = "--control 仅支持 http:// 或 https://：" + out->control;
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
      "  --control <url>     控制面地址（http/https），启用会话心跳；需同时给后两项\n"
      "  --control-token <t> 控制面用户 JWT（心跳鉴权，不是 --token 的串流令牌）\n"
      "  --session-id <id>   控制面会话数字 id（心跳路径 /api/sessions/{id}/heartbeat）\n"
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
