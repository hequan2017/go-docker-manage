#include "audio/audio_player.h"

#include <windows.h>

#include <audioclient.h>
#include <functiondiscoverykeys_devpkey.h>
#include <mmdeviceapi.h>
#include <propvarutil.h>

#include <algorithm>
#include <chrono>
#include <cstring>
#include <string>
#include <vector>

#include "util/log.h"
#include "util/text.h"

#include <opus.h>

namespace cg {
namespace {

constexpr int kSampleRate = 48000;
constexpr int kChannels = 2;
constexpr size_t kRingFrames = kSampleRate / 5;           // 200ms
constexpr size_t kRingSamples = kRingFrames * kChannels;  // int16 采样数
constexpr size_t kMaxQueuedPackets = 100;                 // 约 1 秒（20ms 一包）
constexpr int kMaxOpusFrameSamples = 5760;                // 120ms @48k

}  // namespace

AudioPlayer::AudioPlayer() = default;

AudioPlayer::~AudioPlayer() { Stop(); }

bool AudioPlayer::Start(std::string* error) {
  if (thread_.joinable()) {
    if (error) *error = "音频已经启动";
    return false;
  }

  int opus_error = OPUS_OK;
  decoder_ = opus_decoder_create(kSampleRate, kChannels, &opus_error);
  if (decoder_ == nullptr || opus_error != OPUS_OK) {
    if (decoder_ != nullptr) {
      opus_decoder_destroy(decoder_);
      decoder_ = nullptr;
    }
    if (error) *error = "创建 Opus 解码器失败：" + std::to_string(opus_error);
    return false;
  }

  ring_.assign(kRingSamples, 0);
  ring_read_ = 0;
  ring_write_ = 0;
  ring_size_.store(0);
  {
    std::lock_guard<std::mutex> lock(queue_mutex_);
    opus_queue_.clear();
  }
  {
    std::lock_guard<std::mutex> lock(init_mutex_);
    init_done_ = false;
    init_ok_ = false;
  }

  running_.store(true);
  thread_ = std::thread(&AudioPlayer::ThreadMain, this);

  std::unique_lock<std::mutex> lock(init_mutex_);
  const bool signaled =
      init_cv_.wait_for(lock, std::chrono::seconds(4), [this] { return init_done_; });
  if (!signaled || !init_ok_) {
    running_.store(false);
    lock.unlock();
    if (thread_.joinable()) thread_.join();
    if (decoder_ != nullptr) {
      opus_decoder_destroy(decoder_);
      decoder_ = nullptr;
    }
    if (error) *error = "WASAPI 初始化失败或超时（详见日志）";
    return false;
  }
  return true;
}

void AudioPlayer::Stop() {
  running_.store(false);
  if (thread_.joinable()) thread_.join();
  {
    std::lock_guard<std::mutex> lock(queue_mutex_);
    opus_queue_.clear();
  }
  if (decoder_ != nullptr) {
    opus_decoder_destroy(decoder_);
    decoder_ = nullptr;
  }
  ring_.clear();
  ring_size_.store(0);
  ring_read_ = 0;
  ring_write_ = 0;
  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    stats_.running = false;
    stats_.buffer_ms = 0.0;
  }
}

void AudioPlayer::PushOpus(const uint8_t* data, size_t length) {
  if (data == nullptr || length == 0 || decoder_ == nullptr) return;
  std::lock_guard<std::mutex> lock(queue_mutex_);
  if (opus_queue_.size() >= kMaxQueuedPackets) {
    opus_queue_.pop_front();
    std::lock_guard<std::mutex> stats_lock(stats_mutex_);
    ++stats_.dropped;
  }
  opus_queue_.emplace_back(data, data + length);
}

AudioPlayer::Stats AudioPlayer::Snapshot() const {
  std::lock_guard<std::mutex> lock(stats_mutex_);
  Stats result = stats_;
  // ring_size_ 是 atomic：音频线程更新缓冲深度的同时主线程可能在做叠层刷新，
  // 这里读到的都是完整值（ring_ 本身不在这里触碰，避免与 Stop() 的 clear() 竞争）。
  const size_t buffered_samples = ring_size_.load();
  result.buffer_ms = static_cast<double>(buffered_samples) /
                     static_cast<double>(kChannels) / kSampleRate * 1000.0;
  return result;
}

void AudioPlayer::ThreadMain() {
  const HRESULT com_result = CoInitializeEx(nullptr, COINIT_MULTITHREADED);

  std::string error;
  const bool initialized = InitWasapi(&error);
  {
    std::lock_guard<std::mutex> lock(init_mutex_);
    init_done_ = true;
    init_ok_ = initialized;
  }
  init_cv_.notify_all();

  if (!initialized) {
    CG_LOG_WARN("WASAPI 初始化失败：%s", error.c_str());
    ShutdownWasapi();  // 可能已创建 enumerator/client，失败路径也要释放
    running_.store(false);
    if (SUCCEEDED(com_result)) CoUninitialize();
    return;
  }

  CG_LOG_INFO("WASAPI 已启动：%s（%s）", device_name_.c_str(), format_description_.c_str());
  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    stats_.running = true;
    stats_.device = device_name_;
    stats_.format = format_description_;
  }

  while (running_.load()) {
    DecodePending();
    PumpWasapi();
    Sleep(4);
  }

  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    stats_.running = false;
  }
  ShutdownWasapi();
  if (SUCCEEDED(com_result)) CoUninitialize();
}

bool AudioPlayer::InitWasapi(std::string* error) {
  HRESULT hr = CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
                                IID_PPV_ARGS(&enumerator_));
  if (FAILED(hr) || enumerator_ == nullptr) {
    if (error) *error = "CoCreateInstance(MMDeviceEnumerator) 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  IMMDevice* device = nullptr;
  hr = enumerator_->GetDefaultAudioEndpoint(eRender, eConsole, &device);
  if (FAILED(hr) || device == nullptr) {
    if (error) *error = "获取默认音频输出设备失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  IPropertyStore* properties = nullptr;
  if (SUCCEEDED(device->OpenPropertyStore(STGM_READ, &properties)) && properties != nullptr) {
    PROPVARIANT value;
    PropVariantInit(&value);
    if (SUCCEEDED(properties->GetValue(PKEY_Device_FriendlyName, &value)) &&
        value.vt == VT_LPWSTR && value.pwszVal != nullptr) {
      device_name_ = WideToUtf8(value.pwszVal);
    }
    PropVariantClear(&value);
    properties->Release();
  }
  if (device_name_.empty()) device_name_ = "默认音频输出";

  hr = device->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr,
                        reinterpret_cast<void**>(&audio_client_));
  device->Release();
  if (FAILED(hr) || audio_client_ == nullptr) {
    if (error) *error = "激活 IAudioClient 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  // 统一的输入格式：48kHz / 16bit / 立体声。共享模式下依赖 AUTOCONVERTPCM 让系统重采样到混音格式。
  WAVEFORMATEX format{};
  format.wFormatTag = WAVE_FORMAT_PCM;
  format.nChannels = kChannels;
  format.nSamplesPerSec = kSampleRate;
  format.wBitsPerSample = 16;
  format.nBlockAlign = static_cast<WORD>(format.nChannels * format.wBitsPerSample / 8);
  format.nAvgBytesPerSec = format.nSamplesPerSec * format.nBlockAlign;
  format.cbSize = 0;

  const REFERENCE_TIME buffer_duration = 2000000;  // 200ms，100ns 为单位
  hr = audio_client_->Initialize(AUDCLNT_SHAREMODE_SHARED,
                                 AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM |
                                     AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY,
                                 buffer_duration, 0, &format, nullptr);
  if (FAILED(hr)) {
    if (error) *error = "IAudioClient::Initialize 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  hr = audio_client_->GetBufferSize(&wasapi_buffer_frames_);
  if (FAILED(hr)) {
    if (error) *error = "GetBufferSize 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  hr = audio_client_->GetService(__uuidof(IAudioRenderClient),
                                 reinterpret_cast<void**>(&render_client_));
  if (FAILED(hr) || render_client_ == nullptr) {
    if (error) *error = "获取 IAudioRenderClient 失败，HRESULT=" + std::to_string(hr);
    return false;
  }

  format_description_ = "Opus 48kHz 立体声 -> WASAPI 共享模式 16bit/48kHz，200ms 缓冲";
  hr = audio_client_->Start();
  if (FAILED(hr)) {
    if (error) *error = "IAudioClient::Start 失败，HRESULT=" + std::to_string(hr);
    return false;
  }
  return true;
}

void AudioPlayer::ShutdownWasapi() {
  if (audio_client_ != nullptr) {
    audio_client_->Stop();
  }
  if (render_client_ != nullptr) {
    render_client_->Release();
    render_client_ = nullptr;
  }
  if (audio_client_ != nullptr) {
    audio_client_->Release();
    audio_client_ = nullptr;
  }
  if (enumerator_ != nullptr) {
    enumerator_->Release();
    enumerator_ = nullptr;
  }
  wasapi_buffer_frames_ = 0;
}

void AudioPlayer::DecodePending() {
  std::deque<std::vector<uint8_t>> pending;
  {
    std::lock_guard<std::mutex> lock(queue_mutex_);
    if (opus_queue_.empty()) return;
    pending.swap(opus_queue_);
  }

  std::vector<int16_t> pcm(static_cast<size_t>(kMaxOpusFrameSamples) * kChannels);
  uint64_t packets = 0;
  uint64_t decoded = 0;
  uint64_t dropped = 0;

  for (const std::vector<uint8_t>& packet : pending) {
    ++packets;
    const int frames = opus_decode(decoder_, packet.data(), static_cast<opus_int32>(packet.size()),
                                   pcm.data(), kMaxOpusFrameSamples, 0);
    if (frames <= 0) {
      ++dropped;
      continue;
    }
    const size_t samples = static_cast<size_t>(frames) * kChannels;
    if (RingFree() < samples) {
      ++dropped;  // 环形缓冲满：丢整包，避免半包造成爆音
      continue;
    }
    RingWrite(pcm.data(), samples);
    ++decoded;
  }

  {
    std::lock_guard<std::mutex> lock(stats_mutex_);
    stats_.packets += packets;
    stats_.decoded += decoded;
    stats_.dropped += dropped;
  }
}

void AudioPlayer::PumpWasapi() {
  if (audio_client_ == nullptr || render_client_ == nullptr) return;

  UINT32 padding = 0;
  if (FAILED(audio_client_->GetCurrentPadding(&padding))) return;
  if (padding >= wasapi_buffer_frames_) return;
  const UINT32 available_frames = wasapi_buffer_frames_ - padding;
  if (available_frames == 0) return;

  BYTE* buffer = nullptr;
  if (FAILED(render_client_->GetBuffer(available_frames, &buffer)) || buffer == nullptr) return;

  const size_t wanted_samples = static_cast<size_t>(available_frames) * kChannels;
  const size_t got_samples = RingRead(reinterpret_cast<int16_t*>(buffer), wanted_samples);
  if (got_samples < wanted_samples) {
    memset(buffer + got_samples * sizeof(int16_t), 0,
           (wanted_samples - got_samples) * sizeof(int16_t));
    std::lock_guard<std::mutex> lock(stats_mutex_);
    ++stats_.underruns;
  }
  render_client_->ReleaseBuffer(available_frames, 0);
}

size_t AudioPlayer::RingWrite(const int16_t* data, size_t samples) {
  if (ring_.empty() || samples == 0) return 0;
  const size_t writable = std::min(samples, RingFree());
  for (size_t index = 0; index < writable; ++index) {
    ring_[ring_write_] = data[index];
    ring_write_ = (ring_write_ + 1) % ring_.size();
  }
  ring_size_.fetch_add(writable);
  return writable;
}

size_t AudioPlayer::RingRead(int16_t* data, size_t samples) {
  if (ring_.empty() || samples == 0) return 0;
  const size_t readable = std::min(samples, ring_size_.load());
  for (size_t index = 0; index < readable; ++index) {
    data[index] = ring_[ring_read_];
    ring_read_ = (ring_read_ + 1) % ring_.size();
  }
  ring_size_.fetch_sub(readable);
  return readable;
}

}  // namespace cg
