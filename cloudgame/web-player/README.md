# Web 播放器（cloudgame/web-player）

无构建、无框架的纯静态页面：WebSocket 信令 + WebRTC 媒体 + DataChannel 输入。
控制面按 `WebPlayer.Dir` 静态托管本目录，访问 `http://<server>:8090/player/?ws=...&token=...&session=...`。

| 文件 | 说明 |
|---|---|
| `index.html` | 页面骨架：video、HUD、统计面板、状态叠层、工具栏 |
| `style.css` | 深色全屏样式（无外部字体/图片依赖） |
| `player.js` | 信令、WebRTC、输入事件、统计与重连（全部逻辑） |

## 1. URL 参数

| 参数 | 必填 | 说明 |
|---|---|---|
| `ws` | 是 | signaling 的 WebSocket 地址，例如 `ws://127.0.0.1:8443/ws`；player.js 会追加 `?token=` |
| `token` | 是 | 播放端令牌（role=player），来自控制面创建会话 / ticket 接口 |
| `session` | 否 | 会话号 **sessionNo**（如 `CG202612130001`）；缺省时从令牌 payload 的 `sid` 解析。若与令牌 sid 不一致会在连接前直接报错（signaling 只会回 4004） |
| `dc` | 否 | `auto`（默认，等待 agent 通过 offer 建立输入通道）或 `negotiated`（固定 id 0/2 自建，仅用于非 M120 实现） |
| `input` | 否 | `auto`/`ws`/`datachannel`，输入传输方式，默认优先 DataChannel、回退 WS 二进制帧 |

示例：

```
http://127.0.0.1:8090/player/?ws=ws%3A%2F%2F127.0.0.1%3A8443%2Fws&token=xxx.yyy&session=CG202612130001
```

## 2. 本地静态检查（不装依赖）

```bash
cd cloudgame/web-player
python3 -m http.server 8081
# 浏览器打开 http://127.0.0.1:8081/?ws=ws://127.0.0.1:8443/ws&token=dev&session=CG202612130001
```

静态服务器没有 signaling，页面会停在“等待云端实例 / 正在重连”，这是预期行为；它只用于确认
HTML/CSS/JS 没有 404 与语法错误。`token` 必填：缺失时页面会直接提示“缺少 token 参数”，
不再进入重连循环。真实联调需要 signaling + agent（见第 7 节）。

## 3. 信令消息约定

所有消息都是 WS 文本帧 JSON，`type` 字段区分类型；signaling 只转发不解析。
player 连接后先发：

```json
{"type":"hello","sessionId":"CG202612130001","role":"player","client":"web-player/1.0.0"}
```

| 消息 | 方向 | player.js 行为 |
|---|---|---|
| `ready` | S→C | 读取 `iceServers`、`peerCount`（>1 表示 agent 已在线） |
| `peer-joined` / `peer-left` | S→C | 更新在线状态；peer-left 关闭 PeerConnection 并回到等待叠层 |
| `stream-info` | agent→player | 记录编解码、分辨率、码率用于叠加层显示；允许额外字段，`audio=null`（`--no-audio`）时忽略 |
| `offer` | agent→player | `setRemoteDescription(offer)` → `createAnswer()` → `setLocalDescription` → 回 `answer` |
| `answer` | player→agent | 形如 `{"type":"answer","sdp":"..."}` |
| `ice` | 双向 | `{"type":"ice","candidate":{"candidate":"...","sdpMid":"0","sdpMLineIndex":0}}`；先于 offer 到达的候选会缓存 |
| `stats` | 双向 | player 每秒上报 `fps`/`bitrateKbps`/`rttMs`/`jitterMs`/`packetsLost`/`recvFps`；agent 的 stats 显示在 F1 面板 |
| `ping` / `pong` | 双向 | `{"t": <performance.now() 毫秒>}`，5 秒一次，用于信令 RTT |
| `request-keyframe` | player→agent | 首帧、连接恢复、丢包 >5% 时请求 IDR（1 秒最多一次） |
| `bye` | 双向 | agent 主动结束时显示“会话已结束” |
| `error` | S→C | `token_invalid`/`token_expired`/`session_mismatch`/`role_mismatch`/`hello_invalid` 视为致命错误，不再自动重连 |

SDP/ICE 字段形状以 `docs/vrtc-design.md`“原样转发”为准；player.js 的读取是容错的
（`sdp` 字段、`description.sdp`、`candidate` 对象或字符串都能识别）。
如果 agent 侧改成其他字段名，只需调整 `sdpOf()` / `normalizeCandidate()`。

## 4. 输入通道

- M120 agent 是 offerer，并负责创建两条 DataChannel：`input`（可靠，按键/滚轮/鼠标键）与
  `input-fast`（不可靠，鼠标移动）。player 不主动 createDataChannel，只用 `ondatachannel` 接收，
  按 label 区分后发送 22 字节小端 InputEvent。
- 只有对端用 `negotiated: true` 固定 id（0 = input，2 = input-fast）的非标准实现，才用
  `?dc=negotiated` 让 player 在 setRemoteDescription **之后、createAnswer 之前**自建同名同 id 通道
  （晚于 answer 会导致 SDP 缺少 application m-line，SCTP 建不起来）。
- 通道尚不可用时回退到 WS 二进制帧（`docs/protocol.md` 第 5 节允许，仅作调试兼容），
  signaling 会原样转发给 agent；`?input=ws` 可强制该模式，`?input=datachannel` 可禁用回退。
- 窗口失焦、切到工具栏或页面卸载时会补发按键/鼠标抬起，避免远端一直按住（例如按住 W 切窗）。

输入事件为 22 字节小端 `InputEvent`（与 `protocol/wire.h` 一致）：

| 偏移 | 字段 | 说明 |
|---|---|---|
| 0 | type | 1 按键 / 2 鼠标移动 / 3 鼠标按键 / 4 滚轮 / 6 焦点 |
| 1 | reserved | 0 |
| 2 | flags | bit0 按下、bit1 抬起、bit2 相对坐标 |
| 4 | code | 键盘 VK（浏览器 `keyCode`）/ 鼠标 0 左 1 右 2 中 |
| 6 | x | 绝对 0..65535，或指针锁定时的 `movementX` |
| 10 | y | 同上 |
| 14 | wheel | ±120 的倍数（向上为正） |
| 18 | seq | 递增序号 |

鼠标坐标按 `object-fit: contain` 的实际渲染区域换算；点击画面后请求 Pointer Lock，
移动改为相对位移。Esc 由浏览器解除锁定，但**不会**关闭页面或退出会话。

## 5. 快捷键与交互

| 操作 | 行为 |
|---|---|
| F1 | 显示/隐藏详细统计面板 |
| F11 | 页面全屏/退出全屏（浏览器允许时） |
| Esc | 仅释放鼠标锁定；未锁定时把 Esc 转发给远端游戏 |
| 点击画面 | 锁定鼠标并解除静音（浏览器要求用户手势才能播放声音） |
| 窗口失焦 | 自动补发按下的按键/鼠标抬起事件，避免远端“按键卡住” |
| 工具栏 | 声音开关、全屏、重建信令+媒体连接 |

## 6. 叠层与重连

- 没有 WebRTC 连接时整屏显示“等待云端实例”；agent 离线、SDP 协商中、等待首帧各有独立文案。
- 媒体首帧到达后隐藏叠层，只保留 FPS/码率/RTT/丢包/分辨率 HUD。
- 信令断开：指数退避重连（1s → 1.7 倍 → 上限 15s）；媒体已出画面时只用 toast 提示，不遮挡画面。
- 握手阶段（还没收到 ready）连续 3 次异常断开时，叠层会额外提示“播放令牌可能已过期或地址不可达”，
  但仍保留自动重试与“重新连接”按钮；浏览器无法读取 WebSocket 握手的 HTTP 401，只能按次数提示。
- 媒体 `failed`：关闭 PeerConnection，等待 agent 重新 offer；agent 重启导致 DTLS 指纹变化时
  player 会自动重建 PeerConnection。
- 反序列化关闭码：4001（已在别处连接）与 4004（hello/令牌不合法）不自动重连，显示错误；
  4003（服务重启）与 4002（慢客户端）指数退避重连，并在叠层提示原因。
- agent 重启后 player 会等待新的 offer；DTLS 指纹变化时自动重建 PeerConnection。
- agent 连续发多个 offer 时按序号只处理最新一个，避免两次协商交叉导致 answer 发错。

## 7. 与 agent / signaling 的联调顺序

1. 启动 signaling：`cd app/signaling && go run . -f etc/signaling.yaml`（WS `127.0.0.1:8443/ws`）。
2. 启动控制面：`go run ./cloudgame/control -f cloudgame/control/etc/control.yaml`（HTTP `127.0.0.1:8090`），
   确认 `WebPlayer.Dir` 指向本目录（或 `cloudgame/web-player`）。
3. 登录控制面创建会话，拿到 `stream.wsUrl`、`stream.token`、`session.sessionNo`。
4. 用管理后台的 `agent-command` 在 Windows 节点拉起 agent（agent 先连 signaling，再发 offer）。
5. 浏览器打开 `http://127.0.0.1:8090/player/?ws=<wsUrl>&token=<token>&session=<sessionNo>`：
   页面先连 signaling 发 hello，agent 加入后收到 `peer-joined` 与 `offer`，
   协商完成后出画面。
6. 验证输入：F1 打开面板看 `input input: open / fast: open`；移动鼠标、按键、滚轮观察远端响应。
7. 断线演练：kill agent 观察“云端实例已断开”；重启 agent 观察自动重建与请求关键帧。

## 8. 已知限制

- 音频默认静音，需用户点击画面才能解除（浏览器自动播放策略）；无独立的“点击开始”按钮。
- 指针锁定依赖用户手势；部分浏览器在 iframe 中需要 `allow="pointer-lock"`。
- `F11` / `requestFullscreen` 在 WKWebView（macOS 客户端内嵌）可能无效，客户端窗口自带全屏按钮。
- 浏览器会抢走部分系统级组合键（Cmd+Q、Ctrl+W 等），无法完整转发。
- 裸 UDP 媒体回退（`docs/protocol.md` 第 4 节）未实现，正式链路只走 WebRTC。
- 页面不调用控制面心跳（浏览器没有控制面 JWT）；心跳由 macOS 客户端负责。
- `session`/令牌 sid 不一致、`token` 缺失或 `ws` 不是 ws/wss 时都会在连接前直接报错。

## 9. 复检记录

信令消息、输入、统计、DataChannel、1MiB SDP、断线重连等复检结论与验证方式见
[docs/audit/web-player.md](../docs/audit/web-player.md)。
