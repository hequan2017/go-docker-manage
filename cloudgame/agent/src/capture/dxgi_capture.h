// DXGI Desktop Duplication 采集。
// - CPU 路径：BGRA 桌面纹理 → staging 回读 → swscale 转 NV12（BT.709 limited range）
// - GPU 路径（-DCG_ZERO_COPY=ON）：BGRA 纹理 → ID3D11VideoProcessor → NV12 纹理（全程显存）
// 注意：独占全屏游戏采集不到，需要改成无边框窗口（见 docs/host-setup.md）。
// TODO: 光标合成（DXGI_OUTDUPL_FRAME_INFO.PointerPosition/PointerShape 当前未绘制）。
#pragma once

#include <memory>
#include <string>

#include "capture/frame_queue.h"

namespace cg {

class DxgiCapture {
 public:
  DxgiCapture();
  ~DxgiCapture();

  struct Impl;  // 实现细节（D3D11/DXGI），放在头文件里保持公开以便内部工具函数使用

  DxgiCapture(const DxgiCapture&) = delete;
  DxgiCapture& operator=(const DxgiCapture&) = delete;

  // out_width/out_height 为编码目标分辨率（需为偶数）；fps 用于 VideoProcessor 的帧率描述。
  // gpu_nv12=true 时只产出 NV12 纹理，不产生 CPU 拷贝。
  bool Init(int out_width, int out_height, int fps, bool gpu_nv12, std::string* err);
  void Shutdown();

  // 取一帧。返回 false 且 err 为空表示本轮无新帧（WAIT_TIMEOUT / 正在重建），调用方可继续。
  bool Acquire(int timeout_ms, CapturedFrame* frame, std::string* err);

  int src_width() const;
  int src_height() const;
  const std::string& output_name() const;
  bool gpu_path() const;

 private:
  std::unique_ptr<Impl> impl_;
};

}  // namespace cg