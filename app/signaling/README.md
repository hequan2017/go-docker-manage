# signaling —— 云游戏信令服务

在 Windows 实例 agent 与播放端 player 之间中继 WebSocket 信令（SDP/ICE、输入、统计），
是 `cloudgame/` 串流链路里唯一的 Go 服务。独立 HTTP 服务，**不注册 Nacos**，也不需要数据库。

```
player ──WS(信令/输入/统计)──> signaling <──WS(信令/统计)── agent（Windows 用户会话内）
player <──────── WebRTC / UDP 媒体 ────────── agent
```

协议契约见 `cloudgame/docs/protocol.md`（信令消息、令牌格式）与
`cloudgame/docs/vrtc-design.md`（WebRTC 传输、ICE），线格式常量见 `cloudgame/protocol/wire.h`。

## 目录

| 路径 | 说明 |
|---|---|
| `signaling.go` | main：读配置、启动 http.Server、优雅退出 |
| `internal/config` | 配置结构与默认值 |
| `internal/token` | 令牌签发/校验（HMAC-SHA256 + base64url） |
| `internal/hub` | 房间、连接、注册/注销、转发、慢客户端处理 |
| `internal/handler` | `/ws` 升级与中继、`/api/token`、`/api/ice`、`/healthz`、CORS |
| `etc/signaling.yaml` | 本地开发配置 |

## 启动

```bash
cd app/signaling
go run . -f etc/signaling.yaml
# 或
go build -o /tmp/signaling . && /tmp/signaling -f etc/signaling.yaml
```

默认监听 `0.0.0.0:8443`。`Ctrl+C` / `SIGTERM` 会先关闭所有房间连接（发送 4003 关闭帧），
再在 10 秒内关停 HTTP 服务。

## 配置

```yaml
Name: signaling
ListenOn: 0.0.0.0:8443

Auth:
  Secret: "dev-stream-secret"        # 令牌 HMAC 密钥，生产必须替换
  ControlKey: "dev-control-key"      # /api/token、/api/ice 的 X-Control-Key
  TokenTTLSeconds: 600               # 默认令牌有效期，最大 24 小时

AllowedOrigins: []                   # 浏览器来源白名单；空 = 允许全部
IceServers:                          # ready 与 /api/ice 下发的 STUN/TURN；可用 CG_ICE_SERVERS 覆盖
  - urls:
      - "stun:stun.l.google.com:19302"

Log:
  Mode: console                      # 日志走 stdout（docker logs 可看）
```

- `Auth.Secret`、`Auth.ControlKey` 为空时启动失败。
- `AllowedOrigins` 非空时同时约束 CORS 与 WebSocket 的 `Origin` 校验（支持单项 `*`）；
  不填则允许全部，方便局域网直连与 C++ 客户端调试。
- `IceServers` 字段名与浏览器 `RTCIceServer` 一致；局域网阶段可整段注释掉，客户端会收到 `[]`。
- `CG_ICE_SERVERS` 用 JSON 数组覆盖上面的列表（空字符串不覆盖，继续用 YAML；`[]` 表示显式清空）：

  ```bash
  export CG_ICE_SERVERS='[{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}]'
  ```

  每项 `urls` 不能为空，scheme 只允许 `stun` / `turn` / `turns`；
  非法 JSON 或非法 scheme 启动时直接退出并打印中文原因。TURN 凭据用 coturn 的长期凭证
  （静态用户名密码）；`TURN_SECRET`（static-auth-secret）临时凭证需要 HMAC 现算，当前不支持。

## 令牌

格式与协议一致：`base64url(payload).base64url(HMAC-SHA256(secret, base64url(payload)))`，
payload 为 `{"sid":"s1","role":"agent","exp":<unix>}`；签名用 `hmac.Equal` 常量时间比较。

开发期签发（请求头 `X-Control-Key`）：

```bash
# agent 的令牌
curl -s -X POST http://127.0.0.1:8443/api/token \
  -H 'X-Control-Key: dev-control-key' -H 'Content-Type: application/json' \
  -d '{"sessionId":"s1","role":"agent","ttlSeconds":600}'
# {"token":"eyJzaWQiOiJzMSIsInJvbGUiOiJhZ2VudCIsImV4cCI6MTc2...","sessionId":"s1","role":"agent","expiresAt":1760000000,"ttlSeconds":600}

# player 的令牌
curl -s -X POST http://127.0.0.1:8443/api/token \
  -H 'X-Control-Key: dev-control-key' -H 'Content-Type: application/json' \
  -d '{"sessionId":"s1","role":"player"}'
```

约束：`sessionId` 非空、≤128 字符，只允许字母数字与 `._:-`；`role` 只能是 `agent`/`player`；
`ttlSeconds` 省略或 ≤0 时用 `TokenTTLSeconds`，上限 86400 秒。

## HTTP 接口

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| GET | `/ws?token=...` | 令牌 | WebSocket 升级，进入令牌 `sid` 对应的房间 |
| POST | `/api/token` | `X-Control-Key` | 签发开发令牌 |
| GET | `/api/ice` | `X-Control-Key` | 下发 ICE 配置（与 ready 中一致） |
| GET | `/healthz` | 无 | `{"ok":true,"rooms":1,"clients":2}` |

```bash
curl -s http://127.0.0.1:8443/healthz
curl -s http://127.0.0.1:8443/api/ice -H 'X-Control-Key: dev-control-key'
```

## 与 agent / player 联调顺序

1. 启动 signaling，确认 `/healthz` 返回 `ok:true`。
2. 申请 agent 令牌 → agent 连 `/ws` 并发 `hello` → 收到 `ready`（`peerCount=1`）。
3. 申请 player 令牌 → player 连 `/ws` 并发 `hello` → player 收到 `ready`（`peerCount=2`），
   agent 收到 `peer-joined`。
4. WebRTC 链路：agent 发 `offer` → player 回 `answer`；双方互发 `ice`；
   player 发 `client-ready`；agent 发 `stream-info`（或者走裸 UDP 回退）。
5. 播放端丢包花屏时发 `request-keyframe`，双方每秒发 `stats`。
6. 结束：任意一方发 `bye`，服务端转发后断开本连接，对端收到 `peer-left`。

服务端只解析 `type` 字段做路由与少量控制，**不解析 SDP**：`offer/answer/ice` 原样转发，
`candidate` 里的 `sdpMid`、`sdpMLineIndex`、`usernameFragment` 等字段不会丢。

## 消息示例

```jsonc
// C→S 连接后第一条（必须出现一次）
{"type":"hello","sessionId":"s1","role":"agent","client":"agent/win-cpp"}
// S→C 入房成功，iceServers 由配置下发（未配置时为 []）
{"type":"ready","sessionId":"s1","role":"agent","peerCount":1,
 "iceServers":[{"urls":["stun:stun.l.google.com:19302"]}]}
// S→C 对端进入/离开
{"type":"peer-joined","role":"player"}
{"type":"peer-left","role":"player"}
// agent→player 的 SDP（服务端原样转发，不校验内容）
{"type":"offer","sdp":"v=0\r\no=- 4611731400430051336 2 IN IP4 127.0.0.1\r\n..."}
{"type":"answer","sdp":"v=0\r\n..."}
// ICE：candidate 对象整体透传
{"type":"ice","candidate":{"candidate":"candidate:1 1 udp 2130706431 192.168.1.10 50000 typ host",
 "sdpMid":"0","sdpMLineIndex":0,"usernameFragment":"abcd"}}
// 媒体参数（裸 UDP 回退时用）；WebRTC 阶段可只用 SDP
{"type":"stream-info","codec":"h264","width":1920,"height":1080,"fps":60,
 "bitrateKbps":15000,"udpPort":50000,
 "audio":{"codec":"opus","sampleRate":48000,"channels":2,"bitrateKbps":64}}
{"type":"client-ready","host":"192.168.1.20","port":50001}
// 心跳（业务层，双向透传，用于测量 RTT）
{"type":"ping","t":1730000000123}
{"type":"pong","t":1730000000123}
// 统计（每秒一次，字段见 protocol.md 第 6 节）
{"type":"stats","side":"player","fps":59.8,"bitrateKbps":15020,"rttMs":8.2,"packetsLost":3}
// 主动结束与服务端错误
{"type":"bye","reason":"user-close"}
{"type":"error","code":"hello_invalid","message":"hello.sessionId 不能为空"}
```

player → agent 的输入事件走**二进制帧**（`InputEvent`，22 字节，可一次发多个连续事件），
服务端同样按房间原样转发，不解析内容。

## 连接参数与限制

| 项 | 值 | 说明 |
|---|---|---|
| 单条 WS 消息上限 | 1 MiB | SDP 可能较大；超限由 gorilla/websocket 直接断开 |
| 等待 hello | 10 s | 超时或首条消息不是合法 hello 即断开 |
| 服务端心跳 | 每 25 s 发 WS ping | 客户端回 pong（多数库自动回）或发任意数据即可续期 |
| 读超时 | 60 s | 期间收不到任何数据就断开 |
| 写队列 | 256 条 | 满了判定为慢客户端，立即断开（关闭码 4002） |
| 房间容量 | 1 agent + 1 player | 同角色重复连接会踢掉旧连接（旧连接关闭码 4001） |

关闭码：`4001` 重复角色被踢、`4002` 慢客户端、`4003` 服务端退出、`4004` hello/消息不合法。

**未实现**（后续再做）：跨房间、鉴权刷新、TURN 动态凭据、`offer/answer` 内容校验、会话管理与调度接入。

## 验证

```bash
go build ./app/signaling/...
go vet ./app/signaling/...
```

Windows 侧联调需要确认：agent/player 的 WS 客户端是否自动回复 ping 控制帧（否则 60 s 后被断开）、
是否支持 1 MiB 消息、是否能解析 `ready.iceServers`。
