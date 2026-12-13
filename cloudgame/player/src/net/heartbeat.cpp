#include "net/heartbeat.h"

#include <windows.h>
#include <winhttp.h>

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>

#include "util/clock.h"
#include "util/json.h"
#include "util/log.h"
#include "util/text.h"

namespace cg {
namespace {

constexpr int64_t kHeartbeatIntervalMs = 10 * 1000;  // 与控制面契约一致：每 10 秒一次
constexpr int64_t kErrorLogIntervalMs = 30 * 1000;   // 失败日志节流，避免断网时刷屏
constexpr size_t kMaxResponseBytes = 64 * 1024;

struct ControlEndpoint {
  bool secure = false;
  std::string host;
  std::string path_prefix;  // 允许控制面挂在子路径下（例如反向代理的 /cg）
  uint16_t port = 80;
};

// 解析控制面地址：只接受 http(s)://host[:port][/prefix]。
bool ParseControlUrl(const std::string& url, ControlEndpoint* out, std::string* error) {
  if (out == nullptr) return false;
  std::string rest;
  if (url.rfind("http://", 0) == 0) {
    rest = url.substr(7);
    out->secure = false;
  } else if (url.rfind("https://", 0) == 0) {
    rest = url.substr(8);
    out->secure = true;
  } else {
    if (error != nullptr) *error = "控制面地址必须以 http:// 或 https:// 开头：" + url;
    return false;
  }
  std::string authority = rest;
  std::string path;
  const size_t slash = rest.find('/');
  if (slash != std::string::npos) {
    authority = rest.substr(0, slash);
    path = rest.substr(slash);
  }
  if (authority.empty()) {
    if (error != nullptr) *error = "控制面地址缺少主机名：" + url;
    return false;
  }
  out->port = out->secure ? 443 : 80;
  out->host = authority;
  const size_t colon = authority.rfind(':');
  if (colon != std::string::npos) {
    out->host = authority.substr(0, colon);
    const std::string port_text = authority.substr(colon + 1);
    char* end = nullptr;
    const long parsed = std::strtol(port_text.c_str(), &end, 10);
    if (end == nullptr || *end != '\0' || parsed <= 0 || parsed > 65535) {
      if (error != nullptr) *error = "控制面地址端口非法：" + port_text;
      return false;
    }
    out->port = static_cast<uint16_t>(parsed);
  }
  while (!path.empty() && path.back() == '/') path.pop_back();
  if (!path.empty() && path.front() != '/') path.insert(path.begin(), '/');
  out->path_prefix = path;
  if (out->host.empty()) {
    if (error != nullptr) *error = "控制面地址缺少主机名：" + url;
    return false;
  }
  return true;
}

void CloseHandles(HINTERNET request, HINTERNET connect, HINTERNET session) {
  if (request != nullptr) WinHttpCloseHandle(request);
  if (connect != nullptr) WinHttpCloseHandle(connect);
  if (session != nullptr) WinHttpCloseHandle(session);
}

}  // namespace

Heartbeat::Heartbeat() = default;

Heartbeat::~Heartbeat() { Stop(); }

bool Heartbeat::Start(const HeartbeatConfig& config, HeartbeatCallbacks callbacks,
                      std::string* error) {
  if (running_.load()) return true;
  ControlEndpoint endpoint;
  if (!ParseControlUrl(config.base_url, &endpoint, error)) return false;
  if (config.token.empty()) {
    if (error != nullptr) *error = "控制面心跳缺少 --control-token（控制面用户 JWT）";
    return false;
  }
  if (config.session_id <= 0) {
    if (error != nullptr) *error = "控制面心跳缺少 --session-id（控制面会话数字 id）";
    return false;
  }
  config_ = config;
  callbacks_ = std::move(callbacks);
  stop_.store(false);
  running_.store(true);
  thread_ = std::thread(&Heartbeat::ThreadMain, this);
  CG_LOG_INFO("控制面心跳已启用：%s%s/api/sessions/%lld/heartbeat（每 10 秒）",
              config_.base_url.c_str(), endpoint.path_prefix.c_str(), config_.session_id);
  return true;
}

void Heartbeat::Stop() {
  if (!running_.exchange(false)) {
    if (thread_.joinable()) thread_.join();
    return;
  }
  stop_.store(true);
  wait_cv_.notify_all();
  if (thread_.joinable()) thread_.join();
}

void Heartbeat::SetMetrics(double fps, double bitrate_kbps, double rtt_ms,
                           double packet_loss_percent) {
  std::lock_guard<std::mutex> lock(metrics_mutex_);
  fps_ = fps;
  bitrate_kbps_ = bitrate_kbps;
  rtt_ms_ = rtt_ms;
  packet_loss_percent_ = packet_loss_percent;
}

void Heartbeat::ThreadMain() {
  while (!stop_.load()) {
    SendOnce();
    {
      std::unique_lock<std::mutex> lock(wait_mutex_);
      wait_cv_.wait_for(lock, std::chrono::milliseconds(kHeartbeatIntervalMs),
                        [this] { return stop_.load(); });
    }
  }
  running_.store(false);
}

bool Heartbeat::SendOnce() {
  ControlEndpoint endpoint;
  std::string parse_error;
  if (!ParseControlUrl(config_.base_url, &endpoint, &parse_error)) {
    CG_LOG_ERROR("控制面心跳地址无效：%s", parse_error.c_str());
    if (callbacks_.on_fatal) callbacks_.on_fatal(parse_error);
    stop_.store(true);
    return false;
  }

  double fps = 0.0;
  double bitrate_kbps = 0.0;
  double rtt_ms = 0.0;
  double packet_loss = 0.0;
  {
    std::lock_guard<std::mutex> lock(metrics_mutex_);
    fps = fps_;
    bitrate_kbps = bitrate_kbps_;
    rtt_ms = rtt_ms_;
    packet_loss = packet_loss_percent_;
  }

  const std::string path = endpoint.path_prefix + "/api/sessions/" +
                           std::to_string(config_.session_id) + "/heartbeat";
  char body[256] = {};
  snprintf(body, sizeof(body),
           "{\"rttMs\":%.1f,\"fps\":%.1f,\"bitrateKbps\":%.1f,\"packetLoss\":%.2f}", rtt_ms, fps,
           bitrate_kbps, packet_loss);

  // 失败日志统一节流：控制面未启动/断网时每 10 秒一条会淹没 player.log。
  auto log_failure = [this](const std::string& text) {
    ++consecutive_failures_;
    const int64_t now_ms = NowMs();
    if (last_error_log_ms_ == 0 || now_ms - last_error_log_ms_ >= kErrorLogIntervalMs) {
      last_error_log_ms_ = now_ms;
      CG_LOG_WARN("控制面心跳：%s（连续失败 %d 次）", text.c_str(), consecutive_failures_);
    }
  };

  HINTERNET session = WinHttpOpen(L"cg-player/1.0", WINHTTP_ACCESS_TYPE_DEFAULT_PROXY,
                                  WINHTTP_NO_PROXY_NAME, WINHTTP_NO_PROXY_BYPASS, 0);
  if (session == nullptr) {
    log_failure("WinHttpOpen 失败，错误码 " + std::to_string(GetLastError()));
    return false;
  }
  WinHttpSetTimeouts(session, 3000, 3000, 3000, 3000);

  const std::wstring host = Utf8ToWide(endpoint.host);
  const std::wstring wide_path = Utf8ToWide(path);
  HINTERNET connect = WinHttpConnect(session, host.c_str(), endpoint.port, 0);
  if (connect == nullptr) {
    CloseHandles(nullptr, nullptr, session);
    log_failure("连接 " + endpoint.host + ":" + std::to_string(endpoint.port) + " 失败，错误码 " +
                std::to_string(GetLastError()));
    return false;
  }

  const DWORD flags = endpoint.secure ? WINHTTP_FLAG_SECURE : 0;
  HINTERNET request =
      WinHttpOpenRequest(connect, L"POST", wide_path.c_str(), nullptr, WINHTTP_NO_REFERER,
                         WINHTTP_DEFAULT_ACCEPT_TYPES, flags);
  if (request == nullptr) {
    CloseHandles(nullptr, connect, session);
    log_failure("WinHttpOpenRequest 失败，错误码 " + std::to_string(GetLastError()));
    return false;
  }

  const std::wstring headers = L"Content-Type: application/json\r\nAuthorization: Bearer " +
                               Utf8ToWide(config_.token) + L"\r\n";
  BOOL ok = WinHttpSendRequest(request, headers.c_str(), static_cast<DWORD>(-1), body,
                               static_cast<DWORD>(strlen(body)),
                               static_cast<DWORD>(strlen(body)), 0);
  if (!ok) {
    const int code = static_cast<int>(GetLastError());
    CloseHandles(request, connect, session);
    log_failure("发送请求失败，错误码 " + std::to_string(code));
    return false;
  }
  ok = WinHttpReceiveResponse(request, nullptr);
  if (!ok) {
    const int code = static_cast<int>(GetLastError());
    CloseHandles(request, connect, session);
    log_failure("接收响应失败，错误码 " + std::to_string(code) + "（控制面可能未启动）");
    return false;
  }

  DWORD status_code = 0;
  DWORD status_size = sizeof(status_code);
  if (!WinHttpQueryHeaders(request, WINHTTP_QUERY_STATUS_CODE | WINHTTP_QUERY_FLAG_NUMBER,
                           WINHTTP_HEADER_NAME_BY_INDEX, &status_code, &status_size,
                           WINHTTP_NO_HEADER_INDEX)) {
    status_code = 0;
  }

  std::string response_body;
  char buffer[4096] = {};
  std::string read_error;
  while (true) {
    DWORD available = 0;
    if (!WinHttpQueryDataAvailable(request, &available)) {
      read_error = "查询可读数据失败，错误码 " + std::to_string(GetLastError());
      break;
    }
    if (available == 0) break;
    const DWORD to_read =
        available > sizeof(buffer) ? static_cast<DWORD>(sizeof(buffer)) : available;
    DWORD read = 0;
    if (!WinHttpReadData(request, buffer, to_read, &read)) {
      read_error = "读取响应失败，错误码 " + std::to_string(GetLastError());
      break;
    }
    if (read == 0) break;
    if (response_body.size() + read > kMaxResponseBytes) {
      read_error = "响应超过 64KB，已截断";
      response_body.append(buffer, read);
      break;
    }
    response_body.append(buffer, read);
  }
  CloseHandles(request, connect, session);

  // 鉴权失败重试没有意义：令牌过期/不是同一用户，继续每 10 秒打一次只会刷日志。
  if (status_code == 401 || status_code == 403) {
    const std::string reason = "控制面心跳鉴权失败（HTTP " + std::to_string(status_code) +
                               "），请重新登录后再启动播放器";
    CG_LOG_ERROR("%s", reason.c_str());
    if (callbacks_.on_fatal) callbacks_.on_fatal(reason);
    stop_.store(true);
    return false;
  }
  if (!read_error.empty()) {
    log_failure(read_error);
    return false;
  }

  json::Value document;
  std::string parse_error_text;
  if (!json::Value::Parse(response_body, &document, &parse_error_text)) {
    log_failure("响应不是合法 JSON（HTTP " + std::to_string(status_code) + "）：" + parse_error_text);
    return false;
  }
  const int64_t code = document.GetInt("code", -1);
  if (code != 0) {
    const std::string message = document.GetString("msg", "未知错误");
    log_failure("返回 code=" + std::to_string(code) + "（HTTP " + std::to_string(status_code) +
                "）：" + message);
    // 400（会话不存在/状态不允许心跳）与 404 属于业务终态，继续心跳没有意义。
    if (status_code == 400 || status_code == 404) {
      if (callbacks_.on_fatal) callbacks_.on_fatal("控制面拒绝心跳：" + message);
      stop_.store(true);
    }
    return false;
  }

  if (consecutive_failures_ > 0) {
    CG_LOG_INFO("控制面心跳已恢复（此前连续失败 %d 次）", consecutive_failures_);
  }
  consecutive_failures_ = 0;

  const json::Value* data = document.Find("data");
  const bool should_stop = data != nullptr && data->GetBool("shouldStop", false);
  const int64_t remaining =
      data != nullptr ? data->GetInt("remainingSeconds", -1) : static_cast<int64_t>(-1);
  if (should_stop) {
    const std::string reason = "控制面要求结束会话（余额不足或已结算）";
    CG_LOG_WARN("%s，剩余 %lld 秒", reason.c_str(), static_cast<long long>(remaining));
    if (callbacks_.on_should_stop) callbacks_.on_should_stop(remaining, reason);
    stop_.store(true);
  }
  return true;
}

}  // namespace cg
