// 采集帧与有界帧队列：采集线程生产、发送线程消费，队列满时丢最旧帧并请求关键帧。
#pragma once

#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <deque>
#include <mutex>
#include <vector>

namespace cg {

// 一帧采集结果。CPU 路径填 nv12；GPU 零拷贝路径填 texture（已 AddRef，需 ReleaseTexture）。
struct CapturedFrame {
  std::vector<uint8_t> nv12;  // NV12（Y 平面 + UV 交错），大小 width*height*3/2
  void* texture = nullptr;    // ID3D11Texture2D*，持有一次引用
  int width = 0;
  int height = 0;
  int stride = 0;             // NV12 的 Y 平面行宽
  int64_t capture_us = 0;     // 本轮采集+色彩转换耗时
  uint32_t seq = 0;
  int64_t enqueue_us = 0;     // 入队时刻（单调时钟微秒），用于统计排队耗时
};

// 对 CapturedFrame::texture 的引用计数操作（实现在 frame_queue.cpp，避免头文件引入 d3d11）
void AddRefTexture(void* texture);
void ReleaseTexture(void* texture);

class FrameQueue {
 public:
  explicit FrameQueue(size_t capacity);
  ~FrameQueue() = default;

  FrameQueue(const FrameQueue&) = delete;
  FrameQueue& operator=(const FrameQueue&) = delete;

  // 取一块可复用的 NV12 缓冲（不足时重新分配，已有则复用）
  std::vector<uint8_t> AcquireBuffer(size_t size);
  void Recycle(std::vector<uint8_t>&& buffer);

  // 入队；返回 true 表示因队列已满丢弃了最旧帧（调用方应请求关键帧）
  bool Push(CapturedFrame&& frame);
  // 出队；超时返回 false
  bool Pop(CapturedFrame* frame, int timeout_ms);
  void Clear();

  size_t size() const;
  size_t capacity() const { return capacity_; }

 private:
  size_t capacity_;
  mutable std::mutex mutex_;
  std::condition_variable cv_;
  std::deque<CapturedFrame> frames_;
  std::vector<std::vector<uint8_t>> pool_;
};

}  // namespace cg
