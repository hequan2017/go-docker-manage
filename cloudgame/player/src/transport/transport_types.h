// 传输层在信令与实现之间传递的小结构（不依赖 libwebrtc，WebRTC/UDP 都能包含）。
#pragma once

#include <string>
#include <vector>

namespace cg {

// 与信令 ready.iceServers 对齐（字段名同浏览器 RTCIceServer）：
//   {"urls":["stun:..."],"username":"...","credential":"..."}
// 局域网阶段通常只有 urls；TURN 才需要 username/credential。
struct IceServerConfig {
  std::vector<std::string> urls;
  std::string username;
  std::string credential;
};

}  // namespace cg
