#include "capture/frame_queue.h"

#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>

#include <algorithm>
#include <chrono>
#include <utility>

namespace cg {
namespace {

constexpr size_t kMaxPooledBuffers = 4;
constexpr size_t kMaxPooledBytes = 8u * 1024 * 1024;  // 超过 8MB 的缓冲不再复用

}  // namespace

void AddRefTexture(void* texture) {
  if (texture) reinterpret_cast<IUnknown*>(texture)->AddRef();
}

void ReleaseTexture(void* texture) {
  if (texture) reinterpret_cast<IUnknown*>(texture)->Release();
}

FrameQueue::FrameQueue(size_t capacity) : capacity_(capacity == 0 ? 1 : capacity) {}

std::vector<uint8_t> FrameQueue::AcquireBuffer(size_t size) {
  std::vector<uint8_t> buffer;
  {
    std::lock_guard<std::mutex> lock(mutex_);
    while (!pool_.empty()) {
      buffer = std::move(pool_.back());
      pool_.pop_back();
      if (buffer.capacity() >= size) break;
      buffer = std::vector<uint8_t>();
    }
  }
  buffer.resize(size);
  return buffer;
}

void FrameQueue::Recycle(std::vector<uint8_t>&& buffer) {
  if (buffer.capacity() > kMaxPooledBytes) return;
  buffer.clear();
  std::lock_guard<std::mutex> lock(mutex_);
  if (pool_.size() >= kMaxPooledBuffers) return;
  pool_.push_back(std::move(buffer));
}

bool FrameQueue::Push(CapturedFrame&& frame) {
  bool dropped = false;
  {
    std::lock_guard<std::mutex> lock(mutex_);
    while (frames_.size() >= capacity_) {
      // 丢最旧帧：其纹理引用随 CapturedFrame 析构由调用方释放，这里显式释放以免泄漏
      if (frames_.front().texture) ReleaseTexture(frames_.front().texture);
      frames_.pop_front();
      dropped = true;
    }
    frames_.push_back(std::move(frame));
  }
  cv_.notify_one();
  return dropped;
}

bool FrameQueue::Pop(CapturedFrame* frame, int timeout_ms) {
  if (!frame) return false;
  std::unique_lock<std::mutex> lock(mutex_);
  if (!cv_.wait_for(lock, std::chrono::milliseconds(timeout_ms), [this]() { return !frames_.empty(); })) {
    return false;
  }
  *frame = std::move(frames_.front());
  frames_.pop_front();
  return true;
}

void FrameQueue::Clear() {
  std::lock_guard<std::mutex> lock(mutex_);
  for (auto& f : frames_) {
    if (f.texture) ReleaseTexture(f.texture);
  }
  frames_.clear();
}

size_t FrameQueue::size() const {
  std::lock_guard<std::mutex> lock(mutex_);
  return frames_.size();
}

}  // namespace cg