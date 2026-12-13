#include "net/net_util.h"

#include <winsock2.h>
#include <ws2tcpip.h>
#include <windows.h>

#include <cstdlib>
#include <cstring>
#include <string>

namespace cg {

bool ParseWsUrl(const std::string& url, WsEndpoint* endpoint, std::string* error) {
  if (endpoint == nullptr) return false;
  constexpr const char* kScheme = "ws://";
  if (url.rfind(kScheme, 0) != 0) {
    if (error) *error = "仅支持 ws:// 地址（wss 暂未实现）：" + url;
    return false;
  }

  const size_t authority_begin = std::strlen(kScheme);
  const size_t authority_end = url.find_first_of("/?#", authority_begin);
  const std::string authority = authority_end == std::string::npos
                                    ? url.substr(authority_begin)
                                    : url.substr(authority_begin, authority_end - authority_begin);
  if (authority.empty()) {
    if (error) *error = "URL 缺少主机名";
    return false;
  }
  if (authority.front() == '[') {
    if (error) *error = "暂不支持 IPv6 字面量：" + authority;
    return false;
  }

  std::string host = authority;
  uint16_t port = 80;
  const size_t colon = authority.rfind(':');
  if (colon != std::string::npos) {
    host = authority.substr(0, colon);
    const std::string port_text = authority.substr(colon + 1);
    char* end = nullptr;
    const long parsed = std::strtol(port_text.c_str(), &end, 10);
    if (end == nullptr || *end != '\0' || parsed <= 0 || parsed > 65535) {
      if (error) *error = "URL 端口非法：" + port_text;
      return false;
    }
    port = static_cast<uint16_t>(parsed);
  }
  if (host.empty()) {
    if (error) *error = "URL 缺少主机名";
    return false;
  }

  std::string path = "/";
  if (authority_end != std::string::npos) {
    path = url[authority_end] == '/' ? url.substr(authority_end) : ("/" + url.substr(authority_end));
    const size_t fragment = path.find('#');
    if (fragment != std::string::npos) path.resize(fragment);
  }

  endpoint->host = host;
  endpoint->port = port;
  endpoint->path = path;
  endpoint->valid = true;
  return true;
}

std::string BuildWsUrlWithToken(const std::string& url, const std::string& token) {
  if (token.empty()) return url;
  if (url.find("token=") != std::string::npos) return url;
  return url + (url.find('?') == std::string::npos ? "?" : "&") + "token=" + token;
}

std::string ProbeLocalIpv4(const std::string& host, uint16_t port, std::string* error) {
  addrinfo hints{};
  hints.ai_family = AF_INET;
  hints.ai_socktype = SOCK_DGRAM;
  hints.ai_protocol = IPPROTO_UDP;

  addrinfo* result = nullptr;
  const std::string port_text = std::to_string(port);
  const int lookup = getaddrinfo(host.c_str(), port_text.c_str(), &hints, &result);
  if (lookup != 0) {
    if (error) *error = "getaddrinfo 失败：" + std::string(gai_strerrorA(lookup));
    return std::string();
  }

  SOCKET socket_handle = socket(AF_INET, SOCK_DGRAM, IPPROTO_UDP);
  if (socket_handle == INVALID_SOCKET) {
    freeaddrinfo(result);
    if (error) *error = "创建 UDP socket 失败：" + std::to_string(WSAGetLastError());
    return std::string();
  }

  std::string local_ip;
  // UDP connect 不发包，只让系统选路并绑定本地地址，用于填 client-ready 的 host。
  if (connect(socket_handle, result->ai_addr, static_cast<int>(result->ai_addrlen)) == 0) {
    sockaddr_in local{};
    int length = sizeof(local);
    if (getsockname(socket_handle, reinterpret_cast<sockaddr*>(&local), &length) == 0) {
      char buffer[INET_ADDRSTRLEN] = {};
      if (inet_ntop(AF_INET, &local.sin_addr, buffer, sizeof(buffer)) != nullptr) {
        local_ip = buffer;
      }
    }
  } else if (error) {
    *error = "UDP connect 探路失败：" + std::to_string(WSAGetLastError());
  }

  closesocket(socket_handle);
  freeaddrinfo(result);
  return local_ip;
}

}  // namespace cg
