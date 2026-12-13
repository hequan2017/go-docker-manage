#include "net/net_init.h"

#include <winsock2.h>
#include <windows.h>

#include <mutex>
#include <string>

#include "util/log.h"

namespace cg {
namespace {

std::mutex g_net_mutex;
bool g_net_started = false;

}  // namespace

bool NetStartup(std::string* error) {
  std::lock_guard<std::mutex> lock(g_net_mutex);
  if (g_net_started) return true;

  WSADATA data{};
  const int result = WSAStartup(MAKEWORD(2, 2), &data);
  if (result != 0) {
    if (error) *error = "WSAStartup 失败，错误码 " + std::to_string(result);
    return false;
  }
  g_net_started = true;
  CG_LOG_INFO("Winsock 初始化完成：%d.%d", LOBYTE(data.wVersion), HIBYTE(data.wVersion));
  return true;
}

void NetCleanup() {
  std::lock_guard<std::mutex> lock(g_net_mutex);
  if (!g_net_started) return;
  WSACleanup();
  g_net_started = false;
}

}  // namespace cg
