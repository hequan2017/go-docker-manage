// 音频播放（仅 UDP 回退链路使用）：Opus 解码 + WASAPI 共享模式。
//
// 线程模型：一个音频线程同时负责“解码 Opus 队列 -> 200ms 环形缓冲 -> 填充 WASAPI”；
// UDP 线程只把压缩包压进收包队列，不碰设备。
// WebRTC 模式下远端音频由 libwebrtc 内置 ADM 直接播放，本类不启动。
#pragma once

#include <atomic>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <mutex>
#include <string>
#include <thread>
#include <vector>

struct IAudioClient;
struct IAudioRenderClient;
struct IMMDeviceEnumerator;
struct OpusDecoder;

namespace cg {

class AudioPlayer {
 public:
  struct Stats {
    bool running = false;
    std::string device;
    std::string format;
    uint64_t packets = 0;
    uint64_t decoded = 0;
    uint64_t dropped = 0;
    uint64_t underruns = 0;
    double buffer_ms = 0.0;
  };

  AudioPlayer();
  ~AudioPlayer();

  AudioPlayer(const AudioPlayer&) = delete;
  AudioPlayer& operator=(const AudioPlayer&) = delete;

  bool Start(std::string* error);
  void Stop();

  // 从 UDP 收流线程调用：拷贝一个 Opus 包进待解码队列（上限 1 秒）。
  void PushOpus(const uint8_t* data, size_t length);

  Stats Snapshot() const;

 private:
  void ThreadMain();
  bool InitWasapi(std::string* error);
  void ShutdownWasapi();
  void DecodePending();
  void PumpWasapi();

  size_t RingFree() const { return ring_.size() - ring_size_.load(); }
  size_t RingWrite(const int16_t* data, size_t samples);
  size_t RingRead(int16_t* data, size_t samples);

  std::thread thread_;
  std::atomic<bool> running_{false};

  std::mutex init_mutex_;
  std::condition_variable init_cv_;
  bool init_done_ = false;
  bool init_ok_ = false;

  std::mutex queue_mutex_;
  std::deque<std::vector<uint8_t>> opus_queue_;

  OpusDecoder* decoder_ = nullptr;
  IAudioClient* audio_client_ = nullptr;
  IAudioRenderClient* render_client_ = nullptr;
  IMMDeviceEnumerator* enumerator_ = nullptr;

  std::vector<int16_t> ring_;  // 200ms 立体声 int16
  size_t ring_read_ = 0;
  size_t ring_write_ = 0;
  // 由音频线程写、主线程 Snapshot 读：必须原子，否则叠层可能读到半更新的缓冲深度。
  std::atomic<size_t> ring_size_{0};
  uint32_t wasapi_buffer_frames_ = 0;
  std::string device_name_;
  std::string format_description_;

  mutable std::mutex stats_mutex_;
  Stats stats_;
};

}  // namespace cg
