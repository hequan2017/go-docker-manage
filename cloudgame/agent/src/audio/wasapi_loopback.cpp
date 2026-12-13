#include "audio/wasapi_loopback.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <objbase.h>
#include <mmreg.h>
#include <audioclient.h>
#include <mmdeviceapi.h>

extern "C" {
#include <libavutil/channel_layout.h>
#include <libavutil/opt.h>
#include <libavutil/samplefmt.h>
#include <libswresample/swresample.h>
}

#include <algorithm>
#include <atomic>
#include <cstring>
#include <vector>

#include "util/com_ptr.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

constexpr int kOutSampleRate = 48000;
constexpr int kOutChannels = 2;

// WAVE_FORMAT_EXTENSIBLE 的子格式 GUID：PCM = 00000001-0000-0010-8000-00aa00389b71
bool IsPcmSubFormat(const GUID& guid) { return guid.Data1 == 1 && guid.Data2 == 0 && guid.Data3 == 0x0010; }
bool IsFloatSubFormat(const GUID& guid) { return guid.Data1 == 3 && guid.Data2 == 0 && guid.Data3 == 0x0010; }

bool ResolveSampleFormat(const WAVEFORMATEX* format, AVSampleFormat* out, std::string* err) {
  const WORD tag = format->wFormatTag;
  WORD effective_tag = tag;
  bool is_float = false;
  if (tag == WAVE_FORMAT_EXTENSIBLE) {
    if (format->cbSize < 22) {
      *err = "WAVEFORMATEXTENSIBLE 缺少子格式信息";
      return false;
    }
    const WAVEFORMATEXTENSIBLE* ext = reinterpret_cast<const WAVEFORMATEXTENSIBLE*>(format);
    is_float = IsFloatSubFormat(ext->SubFormat);
    if (!is_float && !IsPcmSubFormat(ext->SubFormat)) {
      *err = "不支持的混音子格式（既不是 PCM 也不是 IEEE float）";
      return false;
    }
    effective_tag = is_float ? WAVE_FORMAT_IEEE_FLOAT : WAVE_FORMAT_PCM;
  }

  if (effective_tag == WAVE_FORMAT_IEEE_FLOAT) {
    if (format->wBitsPerSample != 32) {
      *err = "不支持的浮点混音位深: " + std::to_string(format->wBitsPerSample);
      return false;
    }
    *out = AV_SAMPLE_FMT_FLT;
    return true;
  }
  if (effective_tag == WAVE_FORMAT_PCM) {
    switch (format->wBitsPerSample) {
      case 8: *out = AV_SAMPLE_FMT_U8; return true;
      case 16: *out = AV_SAMPLE_FMT_S16; return true;
      case 24:
        // 24bit packed 在 swresample 里没有直接对应格式，只能拒绝（极少见）
        *err = "不支持的 24bit 打包混音格式，请在声音设置里改用 16/32bit";
        return false;
      case 32: *out = AV_SAMPLE_FMT_S32; return true;
      default:
        *err = "不支持的 PCM 位深: " + std::to_string(format->wBitsPerSample);
        return false;
    }
  }
  *err = "不支持的混音格式 tag=0x" + std::to_string(static_cast<unsigned>(tag));
  return false;
}

// 监听默认设备变化，用于重建回环采集
class DeviceNotifyClient : public IMMNotificationClient {
 public:
  explicit DeviceNotifyClient(std::atomic<bool>* changed) : changed_(changed) {}

  ULONG STDMETHODCALLTYPE AddRef() override { return static_cast<ULONG>(InterlockedIncrement(&ref_count_)); }

  ULONG STDMETHODCALLTYPE Release() override {
    const LONG value = InterlockedDecrement(&ref_count_);
    if (value == 0) delete this;
    return static_cast<ULONG>(value);
  }

  HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** object) override {
    if (!object) return E_POINTER;
    if (riid == __uuidof(IUnknown) || riid == __uuidof(IMMNotificationClient)) {
      *object = static_cast<IMMNotificationClient*>(this);
      AddRef();
      return S_OK;
    }
    *object = nullptr;
    return E_NOINTERFACE;
  }

  HRESULT STDMETHODCALLTYPE OnDeviceStateChanged(LPCWSTR, DWORD) override {
    changed_->store(true);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnDeviceAdded(LPCWSTR) override { return S_OK; }
  HRESULT STDMETHODCALLTYPE OnDeviceRemoved(LPCWSTR) override {
    changed_->store(true);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnDefaultDeviceChanged(EDataFlow flow, ERole, LPCWSTR) override {
    if (flow == eRender) changed_->store(true);
    return S_OK;
  }
  HRESULT STDMETHODCALLTYPE OnPropertyValueChanged(LPCWSTR, const PROPERTYKEY) override { return S_OK; }

 private:
  ~DeviceNotifyClient() override = default;
  LONG ref_count_ = 1;
  std::atomic<bool>* changed_;
};

}  // namespace

struct WasapiLoopback::Impl {
  ComPtr<IMMDeviceEnumerator> enumerator;
  ComPtr<IMMDevice> device;
  ComPtr<IAudioClient> client;
  ComPtr<IAudioCaptureClient> capture;
  WAVEFORMATEX* format = nullptr;  // 由系统 CoTaskMemAlloc 分配
  HANDLE event = nullptr;
  SwrContext* swr = nullptr;
  DeviceNotifyClient* notifier = nullptr;
  bool notifier_registered = false;
  std::atomic<bool> device_changed{false};
  std::string device_id;
  std::vector<int16_t> converted;

  void Release();
};

void WasapiLoopback::Impl::Release() {
  if (client) {
    client->Stop();
    client->Reset();
  }
  capture.Reset();
  client.Reset();
  if (event) {
    CloseHandle(event);
    event = nullptr;
  }
  if (swr) {
    swr_free(&swr);
    swr = nullptr;
  }
  if (format) {
    CoTaskMemFree(format);
    format = nullptr;
  }
  device.Reset();
  if (enumerator && notifier && notifier_registered) {
    enumerator->UnregisterEndpointNotificationCallback(notifier);
    notifier_registered = false;
  }
  // enumerator 保留，便于重建后继续监听
  converted.clear();
}

WasapiLoopback::WasapiLoopback() = default;

WasapiLoopback::~WasapiLoopback() { Close(); }

const std::string& WasapiLoopback::device_id() const {
  static const std::string kEmpty;
  return impl_ ? impl_->device_id : kEmpty;
}

void WasapiLoopback::Close() {
  if (!impl_) return;
  impl_->Release();
  if (impl_->enumerator && impl_->notifier) {
    if (impl_->notifier_registered) {
      impl_->enumerator->UnregisterEndpointNotificationCallback(impl_->notifier);
      impl_->notifier_registered = false;
    }
    impl_->notifier->Release();
    impl_->notifier = nullptr;
  }
  impl_->enumerator.Reset();
  impl_.reset();
}

bool WasapiLoopback::IsOpen() const { return impl_ && impl_->client && impl_->capture && impl_->event; }

bool WasapiLoopback::Open(std::string* err) {
  if (!impl_) impl_ = std::make_unique<Impl>();
  Impl& im = *impl_;
  im.Release();

  if (!im.enumerator) {
    const HRESULT hr = CoCreateInstance(__uuidof(MMDeviceEnumerator), nullptr, CLSCTX_ALL,
                                        IID_PPV_ARGS(im.enumerator.Put()));
    if (FAILED(hr)) {
      *err = "创建音频设备枚举器失败: " + win::HResultToString(hr) +
             "（确认调用线程已 CoInitializeEx）";
      return false;
    }
  }
  if (!im.notifier) {
    im.notifier = new DeviceNotifyClient(&im.device_changed);
    const HRESULT hr = im.enumerator->RegisterEndpointNotificationCallback(im.notifier);
    if (FAILED(hr)) {
      CG_LOG_WARN("注册音频设备变化通知失败: %s（设备切换需重启 agent）", win::HResultToString(hr).c_str());
    } else {
      im.notifier_registered = true;
    }
  }

  HRESULT hr = im.enumerator->GetDefaultAudioEndpoint(eRender, eConsole, im.device.Put());
  if (FAILED(hr)) {
    *err = "没有默认音频渲染设备: " + win::HResultToString(hr) +
           "（无头机器需要安装虚拟声卡，否则只能 --no-audio）";
    return false;
  }

  if (LPWSTR id = nullptr; SUCCEEDED(im.device->GetId(&id)) && id) {
    im.device_id = win::Utf16ToUtf8(id);
    CoTaskMemFree(id);
  }

  hr = im.device->Activate(__uuidof(IAudioClient), CLSCTX_ALL, nullptr, im.client.PutVoid());
  if (FAILED(hr)) {
    *err = "激活 IAudioClient 失败: " + win::HResultToString(hr);
    return false;
  }

  // 优先请求 48kHz/2ch/16bit，由音频引擎做转换（AUTOCONVERTPCM）
  WAVEFORMATEX want{};
  want.wFormatTag = WAVE_FORMAT_PCM;
  want.nChannels = kOutChannels;
  want.nSamplesPerSec = kOutSampleRate;
  want.wBitsPerSample = 16;
  want.nBlockAlign = static_cast<WORD>(want.nChannels * want.wBitsPerSample / 8);
  want.nAvgBytesPerSec = want.nSamplesPerSec * want.nBlockAlign;
  want.cbSize = 0;

  DWORD flags = AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK |
                AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
  REFERENCE_TIME duration = 500000;  // 50ms 缓冲

  WAVEFORMATEX* active_format = nullptr;
  bool format_owned = false;
  hr = im.client->Initialize(AUDCLNT_SHAREMODE_SHARED, flags, duration, 0, &want, nullptr);
  if (SUCCEEDED(hr)) {
    active_format = &want;
  } else {
    CG_LOG_WARN("音频引擎不接受 48kHz/2ch/16bit（%s），改用设备混音格式", win::HResultToString(hr).c_str());
    WAVEFORMATEX* mix = nullptr;
    hr = im.client->GetMixFormat(&mix);
    if (FAILED(hr) || !mix) {
      *err = "获取设备混音格式失败: " + win::HResultToString(hr);
      return false;
    }
    hr = im.client->Initialize(AUDCLNT_SHAREMODE_SHARED,
                               AUDCLNT_STREAMFLAGS_LOOPBACK | AUDCLNT_STREAMFLAGS_EVENTCALLBACK, duration, 0, mix,
                               nullptr);
    if (FAILED(hr)) {
      CoTaskMemFree(mix);
      *err = "初始化音频回环失败: " + win::HResultToString(hr);
      return false;
    }
    active_format = mix;
    format_owned = true;
  }

  const size_t format_size = sizeof(WAVEFORMATEX) + active_format->cbSize;
  im.format = static_cast<WAVEFORMATEX*>(CoTaskMemAlloc(format_size));
  if (!im.format) {
    if (format_owned) CoTaskMemFree(active_format);
    *err = "复制音频格式失败（内存不足）";
    return false;
  }
  std::memcpy(im.format, active_format, format_size);
  if (format_owned) CoTaskMemFree(active_format);

  // 建立到 48kHz/2ch/S16 的转换器
  AVSampleFormat in_format = AV_SAMPLE_FMT_S16;
  std::string format_err;
  if (!ResolveSampleFormat(im.format, &in_format, &format_err)) {
    *err = format_err;
    return false;
  }

  AVChannelLayout in_layout;
  av_channel_layout_default(&in_layout, im.format->nChannels);
  // 不用 AV_CHANNEL_LAYOUT_STEREO 宏：FFmpeg 6 的该宏含 C99 指定初始化器，
  // MSVC /std:c++17 下会报 C7555，改用运行时构造（结果等价）。
  AVChannelLayout out_layout;
  av_channel_layout_default(&out_layout, kOutChannels);
  const int swr_ret = swr_alloc_set_opts2(&im.swr, &out_layout, AV_SAMPLE_FMT_S16, kOutSampleRate, &in_layout,
                                          in_format, static_cast<int>(im.format->nSamplesPerSec), 0, nullptr);
  if (swr_ret < 0 || !im.swr) {
    *err = "创建音频重采样器失败（swr_alloc_set_opts2）";
    return false;
  }
  const int init_ret = swr_init(im.swr);
  if (init_ret < 0) {
    *err = "初始化音频重采样器失败: " + std::to_string(init_ret);
    return false;
  }

  im.event = CreateEventW(nullptr, FALSE, FALSE, nullptr);
  if (!im.event) {
    *err = "创建音频事件失败: " + win::LastErrorString();
    return false;
  }
  hr = im.client->SetEventHandle(im.event);
  if (FAILED(hr)) {
    *err = "SetEventHandle 失败: " + win::HResultToString(hr);
    return false;
  }

  hr = im.client->GetService(IID_PPV_ARGS(im.capture.Put()));
  if (FAILED(hr)) {
    *err = "获取 IAudioCaptureClient 失败: " + win::HResultToString(hr);
    return false;
  }

  hr = im.client->Start();
  if (FAILED(hr)) {
    *err = "启动音频回环失败: " + win::HResultToString(hr);
    return false;
  }

  CG_LOG_INFO("音频回环就绪: 设备=%s 输入=%uch@%uHz -> 48kHz/2ch/16bit", im.device_id.c_str(),
              static_cast<unsigned>(im.format->nChannels), static_cast<unsigned>(im.format->nSamplesPerSec));
  return true;
}

bool WasapiLoopback::Pump(int timeout_ms, const PcmCallback& cb, std::string* err) {
  if (!impl_) {
    *err = "音频回环未初始化";
    return false;
  }
  Impl& im = *impl_;

  if (!im.client || !im.capture) {
    *err = "音频回环未打开";
    return false;
  }

  if (im.device_changed.exchange(false)) {
    CG_LOG_INFO("默认音频设备发生变化，重建回环采集");
    im.Release();
    std::string rebuild_err;
    if (!Open(&rebuild_err)) {
      *err = "重建音频回环失败: " + rebuild_err;
      return false;
    }
    return false;
  }

  const DWORD wait = WaitForSingleObject(im.event, static_cast<DWORD>(std::max(0, timeout_ms)));
  if (wait == WAIT_TIMEOUT) return false;
  if (wait != WAIT_OBJECT_0) {
    *err = "等待音频事件失败: " + win::LastErrorString();
    return false;
  }

  bool produced = false;
  for (;;) {
    UINT32 packet_frames = 0;
    HRESULT hr = im.capture->GetNextPacketSize(&packet_frames);
    if (hr == AUDCLNT_E_DEVICE_INVALIDATED || hr == AUDCLNT_E_SERVICE_NOT_RUNNING) {
      CG_LOG_WARN("音频设备失效（%s），重建", win::HResultToString(hr).c_str());
      im.Release();
      std::string rebuild_err;
      if (!Open(&rebuild_err)) {
        *err = "重建音频回环失败: " + rebuild_err;
        return false;
      }
      return false;
    }
    if (FAILED(hr)) {
      *err = "GetNextPacketSize 失败: " + win::HResultToString(hr);
      return false;
    }
    if (packet_frames == 0) break;

    BYTE* data = nullptr;
    UINT32 frames = 0;
    DWORD flags = 0;
    hr = im.capture->GetBuffer(&data, &frames, &flags, nullptr, nullptr);
    if (FAILED(hr)) {
      *err = "GetBuffer 失败: " + win::HResultToString(hr);
      return false;
    }

    if (frames > 0 && data && (flags & AUDCLNT_BUFFERFLAGS_SILENT) == 0) {
      const int max_out = swr_get_out_samples(im.swr, static_cast<int>(frames));
      if (max_out <= 0) {
        im.capture->ReleaseBuffer(frames);
        continue;
      }
      im.converted.resize(static_cast<size_t>(max_out) * kOutChannels);
      uint8_t* out_planes[1] = {reinterpret_cast<uint8_t*>(im.converted.data())};
      const uint8_t* in_planes[1] = {data};
      const int converted_frames = swr_convert(im.swr, out_planes, max_out, in_planes, static_cast<int>(frames));
      if (converted_frames > 0) {
        im.converted.resize(static_cast<size_t>(converted_frames) * kOutChannels);
        if (cb) cb(im.converted.data(), converted_frames);
        produced = true;
      }
    }
    im.capture->ReleaseBuffer(frames);
  }
  return produced;
}

}  // namespace cg