// Winsock 生命周期：进程内只初始化一次，避免各处 WSAStartup/WSACleanup 顺序问题。
#pragma once

#include <cstdint>
#include <string>

namespace cg {

// INVALID_SOCKET 的统一表示（避免在头文件里引入 winsock2.h）。
constexpr uintptr_t kInvalidSocket = ~static_cast<uintptr_t>(0);

bool NetStartup(std::string* error);
void NetCleanup();

}  // namespace cg
