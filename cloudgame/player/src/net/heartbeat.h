// 控制面会话心跳（可选能力）：POST {control}/api/sessions/{id}/heartbeat，每 10 秒一次。
//
// 为什么需要：控制面按心跳计费并在 lastHeartbeatAt 超过 90 秒后自动结算并置 closed。
// 没有心跳，会话最多活 90 秒，且 lastRttMs/lastFps/lastBitrateKbps/lastPacketLoss 恒为 0。
// 心跳鉴权用的是控制面用户 JWT（不是 --token 的串流令牌），会话路径用的是控制面的数字 id，
// 两者都必须由启动器（client-win / client-mac）通过命令行传入；未配置时本类完全不启用，
// 播放器行为与旧版本一致。
//
// 线程模型：WinHTTP 全部调用都在心跳线程内完成；指标由主线程 SetMetrics 写入快照，
// 回调（on_should_stop / on_fatal）只置原子标记，不在心跳线程里操作窗口/媒体。
#pragma once

#include <atomic>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <mutex>
#include <string>
#include <thread>

namespace cg {

struct HeartbeatConfig {
  std::string base_url;    // http(s)://host[:port][/prefix]，例如 http://127.0.0.1:8090
  std::string token;       // 控制面用户 JWT（Authorization: Bearer）
  long long session_id = 0;  // 控制面会话数字 id（/api/sessions/{id}/heartbeat）
};

struct HeartbeatCallbacks {
  // shouldStop=true：欠费/被要求停机，remaining_seconds 为控制面给出的剩余秒数（-1 未知）。
  std::function<void(int64_t remaining_seconds, const std::string& reason)> on_should_stop;
  // 鉴权失败（401/403）或 4xx 业务错误：继续重试没有意义，调用方应停止心跳并提示。
  std::function<void(const std::string& reason)> on_fatal;
};

class Heartbeat {
 public:
  Heartbeat();
  ~Heartbeat();

  Heartbeat(const Heartbeat&) = delete;
  Heartbeat& operator=(const Heartbeat&) = delete;

  // base_url/token/session_id 已由 Config::Parse 校验；失败一般只是线程创建失败。
  bool Start(const HeartbeatConfig& config, HeartbeatCallbacks callbacks, std::string* error);
  void Stop();
  bool enabled() const { return running_.load(); }

  // 由主线程每秒调用一次，写入下一次心跳要上报的质量指标（缺失时为 0）。
  void SetMetrics(double fps, double bitrate_kbps, double rtt_ms, double packet_loss_percent);

 private:
  void ThreadMain();
  // 返回 true 表示本次心跳成功（HTTP 200 且 code==0）。
  bool SendOnce();

  HeartbeatConfig config_;
  HeartbeatCallbacks callbacks_;
  std::thread thread_;
  std::atomic<bool> running_{false};
  std::atomic<bool> stop_{false};
  std::mutex wait_mutex_;
  std::condition_variable wait_cv_;

  std::mutex metrics_mutex_;
  double fps_ = 0.0;
  double bitrate_kbps_ = 0.0;
  double rtt_ms_ = 0.0;
  double packet_loss_percent_ = 0.0;

  int64_t last_error_log_ms_ = 0;
  int consecutive_failures_ = 0;
};

}  // namespace cg
