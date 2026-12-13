#include "util/d3d11_context_lock.h"

namespace cg {

std::mutex& D3d11ImmediateContextMutex() {
  // 函数内静态变量：C++11 起初始化线程安全；与 D3D11 设备生命周期无关。
  static std::mutex mutex;
  return mutex;
}

}  // namespace cg
