// 网络小工具：WS URL 解析、令牌拼接、本机出口 IP 探测。
#pragma once

#include <cstdint>
#include <string>

namespace cg {

struct WsEndpoint {
  std::string host;
  uint16_t port = 80;
  std::string path = "/";  // 含查询串
  bool valid = false;
};

// 解析 ws://host[:port][/path][?query]；wss 与 IPv6 字面量暂不支持。
bool ParseWsUrl(const std::string& url, WsEndpoint* endpoint, std::string* error);

// token 非空且 URL 里没有 token= 时追加 ?token= 或 &token=。
std::string BuildWsUrlWithToken(const std::string& url, const std::string& token);

// 用 UDP connect 探路得到本机出口 IPv4（不实际发包）；失败返回空串。
std::string ProbeLocalIpv4(const std::string& host, uint16_t port, std::string* error);

}  // namespace cg
