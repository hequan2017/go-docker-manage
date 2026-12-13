// WASAPI 默认渲染设备回环采集：48kHz 立体声 16bit 输出（重采样/声道转换交给 swresample）。
// 设备变化或失效时内部重建；调用线程必须先 CoInitializeEx（建议 MTA）。
// 说明：WASAPI 回环只在有声音播放时产出数据，静音期间不发包（player 需容忍音频空档）。
#pragma once

#include <cstdint>
#include <functional>
#include <memory>
#include <string>

namespace cg {

class WasapiLoopback {
 public:
  // 固定输出 48kHz / 2ch / int16 交错
  using PcmCallback = std::function<void(const int16_t* pcm, int frames)>;

  WasapiLoopback();
  ~WasapiLoopback();

  WasapiLoopback(const WasapiLoopback&) = delete;
  WasapiLoopback& operator=(const WasapiLoopback&) = delete;

  bool Open(std::string* err);
  void Close();
  bool IsOpen() const;

  // 等待并取数据。返回 true 表示本轮至少产出一段 PCM。
  // 设备变化/失效时内部重建并返回 false（err 为空表示“重建”而非致命错误）。
  bool Pump(int timeout_ms, const PcmCallback& cb, std::string* err);

  int sample_rate() const { return 48000; }
  int channels() const { return 2; }
  const std::string& device_id() const;

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

}  // namespace cg
