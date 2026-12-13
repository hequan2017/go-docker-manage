# 云游戏串流协议 v1（单实例链路）

本文档定义 signaling、实例 agent、播放端三方之间的契约。线格式常量见
`cloudgame/protocol/wire.h`，两端必须引用同一份头文件或保持字段一致。

## 1. 拓扑

```
player ──WS(信令/输入/统计)──> signaling <──WS(信令/统计)── agent（Windows 用户会话内）
player <──────── UDP 媒体（H.264 / Opus）────────── agent
```

- 信令与输入走 WebSocket（可靠、低频率）。
- 正式媒体链路走 WebRTC（SRTP/RTP，H.264 + Opus），信令交换 SDP/ICE；详见 `docs/vrtc-design.md`。
- 裸 UDP（H.264 Annex-B 分片 + Opus 包）仅作为 bring-up 回退，不处理 NAT 穿透。
- 正式链路用 libwebrtc：视频/音频走 RTP，输入走 DataChannel；UDP 段保留为调试回退。

## 2. 会话与令牌

- `sessionId`：一次串流会话的唯一标识，由业务层（后续 session-rpc）分配；本阶段手工指定。
- 令牌：`base64url(payload_json) + "." + base64url(HMAC-SHA256(secret, base64url(payload)))`。
- payload：`{"sid":"s1","role":"agent","exp":1730000000}`。
- 客户端连接：`ws://host:8443/ws?token=<token>`，服务端校验签名、过期时间，并要求
  token 中的 `sid` 与 `hello.sessionId`、`role` 与 `hello.role` 一致。
- 开发期发令牌：`POST /api/token`，请求头 `X-Control-Key: <controlKey>`，
  body `{"sessionId":"s1","role":"agent","ttlSeconds":600}`。

## 3. 信令消息（WS 文本帧，JSON）

所有消息带 `type` 字段；服务端只做房间内转发与少量状态广播，不解析业务负载。

| type | 方向 | 关键字段 | 说明 |
|---|---|---|---|
| `hello` | C→S | sessionId, role, client | 连接后第一条；校验后回 ready |
| `ready` | S→C | sessionId, role, peerCount | 入房成功 |
| `peer-joined` | S→C | role | 对端进入 |
| `peer-left` | S→C | role | 对端断开 |
| `stream-info` | agent→player | codec,width,height,fps,bitrateKbps,udpPort,audio | 媒体参数与 agent 的 UDP 端口 |
| `client-ready` | player→agent | host, port | 播放端 UDP 收流地址 |
| `offer` / `answer` / `ice` | 双向 | sdp / candidate | WebRTC 预留，当前不实现 |
| `request-keyframe` | player→agent | - | 丢包导致花屏时请求 IDR |
| `stats` | 双向 | 见第 6 节 | 每秒上报一次 |
| `ping` / `pong` | 双向 | t | 测量 WS 往返时延 |
| `bye` | 双向 | reason | 主动结束 |
| `error` | S→C | code, message | 鉴权/房间错误 |

`stream-info.audio`：`{"codec":"opus","sampleRate":48000,"channels":2,"bitrateKbps":64}`。

## 4. 媒体 UDP 封装

每个 datagram = 16 字节 `MediaHeader`（大端）+ 载荷，总长不超过 1200 字节。

| 字段 | 类型 | 说明 |
|---|---|---|
| magic | u16 | 0xC6A1 |
| version | u8 | 1 |
| type | u8 | 1=video 2=audio 3=stats 4=control |
| frame_id | u32 | 视频帧序号 / 音频包序号，单调递增 |
| fragment_index | u16 | 分片下标，从 0 开始 |
| fragment_count | u16 | 本帧分片总数 |
| flags | u16 | bit0=关键帧 bit1=配置 bit2=末片 |
| reserved | u16 | 置 0 |

规则：

1. 一帧切成 `ceil(len / 1184)` 片，按序发送；接收端按 `frame_id` 重组。
2. 任一分片丢失则整帧丢弃，并向对端发 `request-keyframe`（1 秒内最多一次）。
3. 关键帧的首片带 `kFlagKeyframe`；SPS/PPS 随 IDR 一起发送，或单独用 `kFlagConfig`。
4. 音频一包一片（`fragment_count=1`），不与视频共用一个 `frame_id` 序列。
5. 接收端超过 200ms 未收齐则丢弃该帧。

## 5. 输入封装（WS 二进制帧，player→agent）

二进制帧即一个 `InputEvent`（22 字节，小端），可一次发送多个连续事件。

| 字段 | 说明 |
|---|---|
| type | 1=按键 2=鼠标移动 3=鼠标按键 4=滚轮 5=手柄 6=焦点 |
| flags | bit0=按下 bit1=抬起 bit2=相对坐标 |
| code | 键盘 VK / 鼠标键（0 左 1 右 2 中）/ 手柄键 |
| x,y | 绝对坐标 0..65535（`kInputRelative` 时为像素位移） |
| wheel | 滚轮增量，120 的倍数 |
| seq | 递增序号 |

文本帧仍为 JSON 控制消息（`request-keyframe`、`stats`、`ping` 等）。

## 6. 统计指标

`stats` JSON 字段（缺省为 0）：

```json
{
  "type": "stats",
  "side": "player",
  "fps": 59.8,
  "bitrateKbps": 15020,
  "rttMs": 8.2,
  "jitterMs": 1.7,
  "packetsLost": 3,
  "decodeMs": 4.1,
  "renderMs": 1.2,
  "captureMs": 3.0,
  "encodeMs": 6.5,
  "queueMs": 0.8,
  "recvFps": 60
}
```

agent 与 player 每秒各发一次，对端只记录并展示关键项（FPS / 码率 / RTT / 解码耗时 / 丢包）。

## 7. 编码参数（v1 基线）

- 视频：H.264 High profile，NVENC CBR，无 B 帧，GOP=2×fps，`zerolatency`，
  1080p60 目标 15 Mbps（档位 5/10/15/20 Mbps）。
- 音频：Opus 48kHz 立体声，20ms 帧，64kbps。
- 时间戳：媒体包暂不带 PTS，播放端按到达顺序解码；接入 WebRTC 后由其 RTP 时间戳接管。

## 8. 兼容与演进

- `version` 不同直接拒绝；新增字段只能追加，不改既有偏移。
- 第 3 步弱网阶段在 UDP 层加 NACK/FEC 时，新增 `type=7` 的反馈包，不改变媒体包格式。
- 接入 libwebrtc 后，`offer/answer/ice` 生效，UDP 媒体段可整体替换。
