// 单调时钟工具：所有超时、延迟、统计都基于 QPC/steady_clock，避免受系统时间调整影响。
#pragma once

#include <chrono>
#include <cstdint>

namespace cg {

// 返回单调时钟的微秒数（进程启动后的相对时间，不表示墙钟）。
inline int64_t NowUs() {
  using namespace std::chrono;
  return duration_cast<microseconds>(steady_clock::now().time_since_epoch()).count();
}

inline int64_t NowMs() { return NowUs() / 1000; }

}  // namespace cg
