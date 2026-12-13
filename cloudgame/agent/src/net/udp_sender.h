// 裸 UDP 发送器：bring-up / 对比测试用（正式链路见 transport/webrtc_transport.h）。
// 按 cloudgame/docs/protocol.md 分片：单包 ≤ 1200 字节，包头 16 字节，载荷 ≤ 1184 字节。
#pragma once

#include <cstddef>
#include <cstdint>
#include <memory>
#include <string>

#include "wire.h"

namespace cg {
namespace net {

class UdpSender {
 public:
  UdpSender();
  ~UdpSender();

  UdpSender(const UdpSender&) = delete;
  UdpSender& operator=(const UdpSender&) = delete;

  // 绑定本地端口（0 表示由系统分配），成功后 local_port() 返回实际端口
  bool Open(uint16_t local_port, std::string* err);
  void Close();

  bool SetPeer(const std::string& host, uint16_t port, std::string* err);
  bool has_peer() const;
  uint16_t local_port() const;

  // 发送一帧（自动分片）。flags 只带在首片，末片自动附加 kFlagEndOfFrame。
  // 返回实际发出的数据报数量；未设置对端时返回 0。
  size_t SendMedia(MediaType type, uint32_t frame_id, const uint8_t* payload, size_t len, uint16_t flags);

  uint64_t packets_sent() const;
  uint64_t bytes_sent() const;

 private:
  struct Impl;
  std::unique_ptr<Impl> impl_;
};

}  // namespace net
}  // namespace cg
