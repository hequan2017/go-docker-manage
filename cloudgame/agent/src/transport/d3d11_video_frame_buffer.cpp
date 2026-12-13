#include "transport/d3d11_video_frame_buffer.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#include <d3d11.h>

#include <algorithm>
#include <cstring>
#include <mutex>
#include <set>

#include "capture/frame_queue.h"
#include "util/com_ptr.h"
#include "util/d3d11_context_lock.h"
#include "util/log.h"
#include "util/win_util.h"

namespace cg {
namespace {

std::mutex g_registry_mutex;
std::set<const void*>& D3d11Registry() {
  static std::set<const void*> registry;
  return registry;
}
std::set<const void*>& Nv12Registry() {
  static std::set<const void*> registry;
  return registry;
}

// 回读用的 staging 纹理缓存：同一设备/尺寸下复用，避免每帧新建纹理
struct StagingCache {
  std::mutex mutex;
  ID3D11Device* device = nullptr;  // 仅用于比较设备（staging 存活期间设备对象一定存活）
  int width = 0;
  int height = 0;
  ComPtr<ID3D11Texture2D> staging;
};
StagingCache& GetStagingCache() {
  static StagingCache cache;
  return cache;
}

}  // namespace

rtc::scoped_refptr<webrtc::I420Buffer> Nv12ToI420(const uint8_t* nv12, int width, int height) {
  rtc::scoped_refptr<webrtc::I420Buffer> i420 = webrtc::I420Buffer::Create(width, height);
  const size_t y_size = static_cast<size_t>(width) * height;
  for (int y = 0; y < height; ++y) {
    std::memcpy(i420->MutableDataY() + static_cast<size_t>(y) * i420->StrideY(), nv12 + static_cast<size_t>(y) * width,
                width);
  }
  for (int y = 0; y < height / 2; ++y) {
    uint8_t* u = i420->MutableDataU() + static_cast<size_t>(y) * i420->StrideU();
    uint8_t* v = i420->MutableDataV() + static_cast<size_t>(y) * i420->StrideV();
    const uint8_t* src = nv12 + y_size + static_cast<size_t>(y) * width;
    for (int x = 0; x < width / 2; ++x) {
      u[x] = src[2 * x];
      v[x] = src[2 * x + 1];
    }
  }
  return i420;
}

bool I420ToNv12(const webrtc::I420BufferInterface& i420, std::vector<uint8_t>* nv12) {
  if (!nv12) return false;
  const int width = i420.width();
  const int height = i420.height();
  const size_t needed = static_cast<size_t>(width) * height * 3 / 2;
  nv12->resize(needed);

  const size_t y_size = static_cast<size_t>(width) * height;
  for (int y = 0; y < height; ++y) {
    std::memcpy(nv12->data() + static_cast<size_t>(y) * width, i420.DataY() + static_cast<size_t>(y) * i420.StrideY(),
                width);
  }
  for (int y = 0; y < height / 2; ++y) {
    const uint8_t* u = i420.DataU() + static_cast<size_t>(y) * i420.StrideU();
    const uint8_t* v = i420.DataV() + static_cast<size_t>(y) * i420.StrideV();
    uint8_t* dst = nv12->data() + y_size + static_cast<size_t>(y) * width;
    for (int x = 0; x < width / 2; ++x) {
      dst[2 * x] = u[x];
      dst[2 * x + 1] = v[x];
    }
  }
  return true;
}

// ---- D3D11VideoFrameBuffer ----

D3D11VideoFrameBuffer::D3D11VideoFrameBuffer(void* texture, int width, int height)
    : texture_(texture), width_(width), height_(height) {
  AddRefTexture(texture_);
  std::lock_guard<std::mutex> lock(g_registry_mutex);
  D3d11Registry().insert(this);
}

rtc::scoped_refptr<D3D11VideoFrameBuffer> D3D11VideoFrameBuffer::Create(void* texture, int width, int height) {
  if (!texture || width <= 0 || height <= 0) return nullptr;
  return rtc::make_ref_counted<D3D11VideoFrameBuffer>(texture, width, height);
}

D3D11VideoFrameBuffer::~D3D11VideoFrameBuffer() {
  {
    std::lock_guard<std::mutex> lock(g_registry_mutex);
    D3d11Registry().erase(this);
  }
  ReleaseTexture(texture_);
  texture_ = nullptr;
}

bool D3D11VideoFrameBuffer::IsInstance(const webrtc::VideoFrameBuffer* buffer) {
  if (!buffer) return false;
  std::lock_guard<std::mutex> lock(g_registry_mutex);
  return D3d11Registry().count(buffer) > 0;
}

bool D3D11VideoFrameBuffer::ReadbackNv12(std::vector<uint8_t>* out, std::string* err) {
  if (!out) return false;
  if (!texture_) {
    *err = "D3D11VideoFrameBuffer 纹理为空";
    return false;
  }
  ID3D11Texture2D* texture = static_cast<ID3D11Texture2D*>(texture_);

  ComPtr<ID3D11Device> device;
  texture->GetDevice(device.Put());
  if (!device) {
    *err = "从纹理获取 D3D11 设备失败";
    return false;
  }
  ComPtr<ID3D11DeviceContext> context;
  device->GetImmediateContext(context.Put());
  if (!context) {
    *err = "获取 D3D11 立即上下文失败";
    return false;
  }

  D3D11_TEXTURE2D_DESC desc{};
  texture->GetDesc(&desc);
  if (desc.Format != DXGI_FORMAT_NV12) {
    *err = "纹理格式不是 NV12（DXGI_FORMAT=" + std::to_string(static_cast<int>(desc.Format)) + "）";
    return false;
  }

  StagingCache& cache = GetStagingCache();
  std::lock_guard<std::mutex> lock(cache.mutex);
  // staging 纹理与设备绑定：换设备（例如采集重建）后必须重建，否则 CopyResource 会跨设备失败。
  const bool device_changed = cache.device != device.Get();
  if (!cache.staging || device_changed || cache.width != width_ || cache.height != height_) {
    {
      cache.staging.Reset();
      D3D11_TEXTURE2D_DESC staging_desc{};
      staging_desc.Width = static_cast<UINT>(width_);
      staging_desc.Height = static_cast<UINT>(height_);
      staging_desc.MipLevels = 1;
      staging_desc.ArraySize = 1;
      staging_desc.Format = DXGI_FORMAT_NV12;
      staging_desc.SampleDesc.Count = 1;
      staging_desc.Usage = D3D11_USAGE_STAGING;
      staging_desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
      staging_desc.BindFlags = 0;
      const HRESULT hr = device->CreateTexture2D(&staging_desc, nullptr, cache.staging.Put());
      if (FAILED(hr)) {
        *err = "创建 NV12 staging 纹理失败: " + win::HResultToString(hr);
        return false;
      }
      cache.width = width_;
      cache.height = height_;
      cache.device = device.Get();
    }
  }

  D3D11_MAPPED_SUBRESOURCE mapped{};
  HRESULT hr = E_FAIL;
  {
    // 立即上下文与采集线程的 VideoProcessorBlt 共享：CopyResource/Map/Unmap 必须整体持锁，
    // 否则 Blt 可能插在 CopyResource 与 Map 之间改写源纹理，或与提交并发导致设备挂起（P0-3）。
    std::lock_guard<std::mutex> context_lock(D3d11ImmediateContextMutex());
    context->CopyResource(cache.staging.Get(), texture);
    hr = context->Map(cache.staging.Get(), 0, D3D11_MAP_READ, 0, &mapped);
    if (FAILED(hr) || !mapped.pData) {
      *err = "映射 NV12 staging 纹理失败: " + win::HResultToString(hr);
      return false;
    }

    const size_t y_size = static_cast<size_t>(width_) * height_;
    out->resize(y_size * 3 / 2);
    const uint8_t* base = static_cast<const uint8_t*>(mapped.pData);
    for (int y = 0; y < height_; ++y) {
      std::memcpy(out->data() + static_cast<size_t>(y) * width_, base + static_cast<size_t>(y) * mapped.RowPitch,
                  width_);
    }
    const uint8_t* uv_src = base + static_cast<size_t>(mapped.RowPitch) * height_;
    for (int y = 0; y < height_ / 2; ++y) {
      std::memcpy(out->data() + y_size + static_cast<size_t>(y) * width_,
                  uv_src + static_cast<size_t>(y) * mapped.RowPitch, width_);
    }
    context->Unmap(cache.staging.Get(), 0);
  }
  return true;
}

rtc::scoped_refptr<webrtc::I420BufferInterface> D3D11VideoFrameBuffer::ToI420() {
  std::vector<uint8_t> nv12;
  std::string err;
  if (!ReadbackNv12(&nv12, &err)) {
    CG_LOG_WARN("D3D11VideoFrameBuffer::ToI420 回读失败: %s", err.c_str());
    // 返回空黑帧，保证 WebRTC 管线不断（例如统计/缩放兜底路径）
    return webrtc::I420Buffer::CreateAndInitialize(std::max(2, width_), std::max(2, height_));
  }
  return Nv12ToI420(nv12.data(), width_, height_);
}

// ---- Nv12VideoFrameBuffer ----

Nv12VideoFrameBuffer::Nv12VideoFrameBuffer(std::vector<uint8_t> nv12, int width, int height)
    : nv12_(std::move(nv12)), width_(width), height_(height) {
  std::lock_guard<std::mutex> lock(g_registry_mutex);
  Nv12Registry().insert(this);
}

rtc::scoped_refptr<Nv12VideoFrameBuffer> Nv12VideoFrameBuffer::Create(const uint8_t* nv12, size_t size, int width,
                                                                     int height) {
  if (!nv12 || width <= 0 || height <= 0) return nullptr;
  const size_t needed = static_cast<size_t>(width) * height * 3 / 2;
  if (size < needed) return nullptr;
  std::vector<uint8_t> copy(nv12, nv12 + needed);
  return rtc::make_ref_counted<Nv12VideoFrameBuffer>(std::move(copy), width, height);
}

Nv12VideoFrameBuffer::~Nv12VideoFrameBuffer() {
  std::lock_guard<std::mutex> lock(g_registry_mutex);
  Nv12Registry().erase(this);
}

bool Nv12VideoFrameBuffer::IsInstance(const webrtc::VideoFrameBuffer* buffer) {
  if (!buffer) return false;
  std::lock_guard<std::mutex> lock(g_registry_mutex);
  return Nv12Registry().count(buffer) > 0;
}

rtc::scoped_refptr<webrtc::I420BufferInterface> Nv12VideoFrameBuffer::ToI420() {
  return Nv12ToI420(nv12_.data(), width_, height_);
}

}  // namespace cg
