// 自定义 webrtc::VideoFrameBuffer：
// - D3D11VideoFrameBuffer：持有 ID3D11Texture2D（NV12，全显卡路径），type()=kNative
// - Nv12VideoFrameBuffer：持有 CPU NV12 内存（CG_ZERO_COPY=OFF 的普通路径）
// ToI420() 负责回读/转换，供 WebRTC 内部兜底（缩放、统计、非原生编码器）使用。
#pragma once

#include <cstdint>
#include <string>
#include <vector>

#include "api/make_ref_counted.h"
#include "api/scoped_refptr.h"
#include "api/video/i420_buffer.h"
#include "api/video/video_frame_buffer.h"

namespace cg {

class D3D11VideoFrameBuffer : public webrtc::VideoFrameBuffer {
 public:
  static rtc::scoped_refptr<D3D11VideoFrameBuffer> Create(void* texture, int width, int height);
  // 不使用 RTTI（libwebrtc 默认 -fno-rtti），用登记表识别自己的子类
  static bool IsInstance(const webrtc::VideoFrameBuffer* buffer);

  ~D3D11VideoFrameBuffer() override;

  // 由 Create() 使用；公开是为了让 rtc::make_ref_counted 能构造
  D3D11VideoFrameBuffer(void* texture, int width, int height);

  Type type() const override { return Type::kNative; }
  rtc::scoped_refptr<webrtc::I420BufferInterface> ToI420() override;
  int width() const override { return width_; }
  int height() const override { return height_; }

  void* texture() const { return texture_; }
  // 回读 NV12（TODO: NVENC SDK + CUDA 互操作接入后改为显存直送）。
  // 内部用进程级 D3D11 立即上下文锁与采集线程的 VideoProcessorBlt 串行化（见 util/d3d11_context_lock.h）。
  bool ReadbackNv12(std::vector<uint8_t>* out, std::string* err);

 private:
  void* texture_ = nullptr;
  int width_ = 0;
  int height_ = 0;
};

class Nv12VideoFrameBuffer : public webrtc::VideoFrameBuffer {
 public:
  static rtc::scoped_refptr<Nv12VideoFrameBuffer> Create(const uint8_t* nv12, size_t size, int width, int height);
  static bool IsInstance(const webrtc::VideoFrameBuffer* buffer);

  ~Nv12VideoFrameBuffer() override;

  Nv12VideoFrameBuffer(std::vector<uint8_t> nv12, int width, int height);

  Type type() const override { return Type::kNative; }
  rtc::scoped_refptr<webrtc::I420BufferInterface> ToI420() override;
  int width() const override { return width_; }
  int height() const override { return height_; }

  const std::vector<uint8_t>& nv12() const { return nv12_; }

 private:
  std::vector<uint8_t> nv12_;
  int width_ = 0;
  int height_ = 0;
};

// NV12 -> I420：UV 交错拆成 U/V 两个平面
rtc::scoped_refptr<webrtc::I420Buffer> Nv12ToI420(const uint8_t* nv12, int width, int height);
// I420 -> NV12：把 U/V 重新交错
bool I420ToNv12(const webrtc::I420BufferInterface& i420, std::vector<uint8_t>* nv12);

}  // namespace cg
