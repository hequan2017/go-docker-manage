// D3D11 立即上下文互斥（P0-3）。
//
// 同一个 ID3D11Device 的 immediate context 不是线程安全的，而且每设备只有一个：
//   - 采集线程：VideoProcessorBlt（BGRA -> NV12）
//   - 编码/发送线程：CopyResource + Map/Unmap（NV12 回读到 CPU）
// 两边并发提交会让驱动状态错乱，表现为花屏/绿屏/设备挂起。
// 这里用一把进程级互斥把“提交到立即上下文”的调用串行化（仍共享同一个 context，
// 不额外创建 deferred context，避免引入 ExecuteCommandList 的兼容性风险）。
#pragma once

#include <mutex>

namespace cg {

// 返回进程级 D3D11 立即上下文互斥量（首次调用时构造）。
std::mutex& D3d11ImmediateContextMutex();

}  // namespace cg
