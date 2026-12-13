// 云游戏串流协议 v1：agent / player 共用的线格式定义（只读，双方必须保持一致）
#pragma once

#include <cstddef>
#include <cstdint>

namespace cg {

// ---- 版本与限制 ----
constexpr uint16_t kMagic = 0xC6A1;   // 媒体包魔数，用于丢弃串包
constexpr uint8_t kVersion = 1;
constexpr size_t kMaxDatagram = 1200; // 单个 UDP 包上限，避免 IP 分片
constexpr size_t kMediaHeaderSize = 16;
constexpr uint32_t kFragmentTimeoutMs = 200; // 分片重组超时

// ---- 媒体包类型 ----
enum class MediaType : uint8_t {
  kVideo = 1,
  kAudio = 2,
  kStats = 3,
  kControl = 4,
  kPing = 5,
  kPong = 6,
};

// ---- 媒体包标志 ----
enum MediaFlags : uint16_t {
  kFlagKeyframe = 1u << 0,   // 视频 IDR
  kFlagConfig = 1u << 1,     // 编解码器配置（SPS/PPS）
  kFlagEndOfFrame = 1u << 2, // 该分片是本帧最后一个
};

#pragma pack(push, 1)
// 媒体 UDP 包头：16 字节，网络字节序（大端）
struct MediaHeader {
  uint16_t magic;
  uint8_t version;
  uint8_t type;
  uint32_t frame_id;
  uint16_t fragment_index;
  uint16_t fragment_count;
  uint16_t flags;
  uint16_t reserved;
};
#pragma pack(pop)
static_assert(sizeof(MediaHeader) == kMediaHeaderSize, "MediaHeader 必须为 16 字节");

// ---- 输入事件（WS 二进制帧，player -> agent） ----
enum class InputType : uint8_t {
  kKey = 1,
  kMouseMove = 2,
  kMouseButton = 3,
  kMouseWheel = 4,
  kGamepad = 5,
  kFocus = 6,
};

enum InputFlags : uint16_t {
  kInputDown = 1u << 0,
  kInputUp = 1u << 1,
  kInputRelative = 1u << 2,
};

#pragma pack(push, 1)
struct InputEvent {
  uint8_t type;   // InputType
  uint8_t reserved;
  uint16_t flags; // InputFlags
  uint16_t code;  // VK 码 / 鼠标键 / 手柄键
  int32_t x;      // 绝对坐标 0..65535，或相对位移
  int32_t y;
  int32_t wheel;
  uint32_t seq;   // 事件序号，便于排查
};
#pragma pack(pop)
static_assert(sizeof(InputEvent) == 22, "InputEvent 必须为 22 字节");

// ---- 信令 JSON 消息类型（WS 文本帧，经 signaling 中继） ----
constexpr const char* kMsgHello = "hello";
constexpr const char* kMsgReady = "ready";
constexpr const char* kMsgPeerJoined = "peer-joined";
constexpr const char* kMsgPeerLeft = "peer-left";
constexpr const char* kMsgOffer = "offer";
constexpr const char* kMsgAnswer = "answer";
constexpr const char* kMsgIce = "ice";
constexpr const char* kMsgStreamInfo = "stream-info";
constexpr const char* kMsgClientReady = "client-ready";
constexpr const char* kMsgRequestKeyframe = "request-keyframe";
constexpr const char* kMsgStats = "stats";
constexpr const char* kMsgPing = "ping";
constexpr const char* kMsgPong = "pong";
constexpr const char* kMsgBye = "bye";
constexpr const char* kMsgError = "error";

// 角色
constexpr const char* kRoleAgent = "agent";
constexpr const char* kRolePlayer = "player";

}  // namespace cg
