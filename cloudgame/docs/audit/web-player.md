# Web 播放器（cloudgame/web-player）全功能复检

复检日期：2026-12-13  
范围：`cloudgame/web-player/**`（契约参考 `docs/protocol.md`、`app/signaling`；未改控制面/signaling）  
环境：Node v25.6.1 / macOS 27.3；临时 signaling 127.0.0.1:18447（临时端口，见第 3 节）  
复检期间 signaling/control 有并行改动；已用当前源码重建后重跑可控桩与真实联调，结果一致。

## 1. 结论

`node --check` 通过；用可控 WS 桩 + 真实 signaling 两套 harness 覆盖了 hello/ready/stream-info/offer/answer/ice/input/stats/
peer-left/4001/4003、DataChannel label、1MiB SDP 与断线重连，全部通过。
修复 7 个问题（含 negotiated DataChannel 顺序、连续 offer 竞争、失焦按键卡住、令牌/参数错误提示缺失）。

| 功能 | 结论 | 验证 |
|---|---|---|
| `node --check player.js` | 通过 | 语法检查 |
| URL 参数解析 | 通过 | ws/token/session/dc/input；session 缺省从令牌 sid 解析 |
| hello | 通过 | `{"type":"hello","sessionId":"CG...","role":"player","client":"web-player/1.0.0"}` |
| ready / peerCount | 通过 | peerCount=1 显示等待；>1 显示“正在协商媒体” |
| peer-joined / peer-left | 通过 | 更新文案、关闭 PeerConnection、通知原生桥 |
| stream-info | 通过 | 分辨率/编码/码率更新 HUD；`audio=null` 忽略 |
| offer → answer | 通过 | setRemoteDescription → createAnswer → setLocalDescription → 回 answer |
| ICE 双向 | 通过 | offer 之前的候选缓存，offer 后补加；sdpMid/sdpMLineIndex/usernameFragment 透传 |
| 输入 DataChannel | 通过 | label `input`/`input-fast`、22 字节小端 InputEvent、快速通道回退可靠通道 |
| WS 二进制输入回退 | 通过 | 无 DataChannel 时 22 字节二进制经 signaling 转给 agent |
| stats | 通过 | 每秒 fps/bitrateKbps/rttMs/jitterMs/packetsLost/recvFps；原生桥 payload 含分辨率/packetLoss |
| ping/pong + F1 面板 | 通过 | 5 秒 ping、RTT、面板行 |
| request-keyframe | 通过 | 首帧/连接恢复/丢包>5%，非强制 1 秒限流 |
| bye | 通过 | 叠层“会话已结束”，通知原生；mac 客户端随后自动 stop |
| error 致命码 | 通过 | token_invalid/token_expired/session_mismatch/role_mismatch/hello_invalid |
| 走 4001 | 通过 | 真实 signaling 关闭码 4001：显示“已在别处连接”，不再重连 |
| 走 4002/4003 | 通过 | 指数退避重连（1s→1.7×→15s），叠层提示原因 |
| 走 4004 | 通过 | “信令校验失败”，不自动重连 |
| 异常断开 1006 | 通过 | 重连；握手阶段连续 3 次失败提示令牌可能过期（仍保留重试） |
| DataChannel negotiated 模式 | 通过 | 固定 id 0/2，label/ordered/maxRetransmits 正确；**已改到 createAnswer 之前创建** |
| 1MiB SDP | 通过 | 可控桩 1MiB；真实 signaling 900005 字节 offer 原样到达并回 answer |
| 连续 offer 竞争 | 通过 | 只处理最新 offer，仅回一个 answer |
| 指针锁定/鼠标/滚轮/键盘 | 通过 | 相对坐标 flag=4、绝对坐标 0..65535、wheel ±120、VK code |
| 失焦释放输入 | **已修复** | 按住 W 切窗会补发 keyup；鼠标按键同样释放 |
| session/令牌一致性 | **已修复** | 不一致直接提示“会话参数不一致”，不再等 signaling 4004 |
| 参数校验 | **已修复** | 缺 token、ws 非 ws/wss 直接报错，不再无限重连 |

## 2. 修复点（文件:行）

1. **negotiated DataChannel 创建时机**：`player.js:714-719` 把 `ensureNegotiatedChannels(pc)` 移到 `setRemoteDescription` 之后、
   `createAnswer` 之前。原实现 answer 已经发完才建通道，SDP 里没有 application m-line，SCTP 建不起来。
2. **连续 offer 竞争**：`player.js:82,696-720` 增加 `offerSeq`/PC 身份校验；agent 重启或 ICE 重启连发 offer 时，
   旧流程在 await 之后主动退出，只处理最新一个，避免交叉 setRemoteDescription / 发错 answer。
3. **失焦按键卡住**：`player.js:976-983,1039-1050,1150-1156` 记录 `pressedKeys`，窗口 blur/舞台 blur 补发 keyup；
   `pressedKeys` 同时用于 keyup 去重。
4. **Esc 按下/抬起不对称**：`player.js:951,961-971` 指针锁定时按下不转发，抬起也不再发孤立 keyup。
5. **握手失败无提示**：`player.js:325-359,383-386` 连续 3 次未收到 ready 就异常断开时，叠层提示“播放令牌可能已过期或地址不可达”，
   仍保留自动重试（浏览器无法读取 WS 握手的 HTTP 401）。
6. **参数错误静默重连**：`player.js:102-127,140-146` 缺 token、ws 协议非 ws/wss、session 与令牌 sid 不一致均直接 `failFatal`。
7. **清理**：`player.js:366-367` 关闭信令时同步 `stopPing()`；删除未注册的死函数 `onMouseUp`。

## 3. 验证方式与结果

### 3.1 语法

```bash
cd cloudgame/web-player && node --check player.js   # NODE_CHECK_OK
```

### 3.2 可控 WS 桩（虚拟时钟 + 假 RTCPeerConnection，29 项）

```bash
node /tmp/audit-client-mac/harness/player_harness.mjs
# ALL_PASS（29/29）
```

桩覆盖：hello（URL/token 两种 session 来源）、ready 文案、peer-joined/left、stream-info、offer/answer/ICE 缓存、
1MiB SDP、DataChannel auto/negotiated、WS 输入回退、4001/4003/4004、bye、媒体 failed 重建、stats/原生桥、
指针锁定、1006 重连、丢包关键帧、ping/面板，以及新增的参数校验/失焦/连续 offer/negotiated 顺序用例。

### 3.3 真实 signaling 联调（真实 WebSocket，14 项）

临时 signaling（`127.0.0.1:18447`，secret `dev-stream-secret`）+ 临时控制面（`127.0.0.1:18093`）。
player 用控制面签发的真实令牌；agent 侧用 HMAC 自签同 sid 的 agent 令牌加入房间。

```bash
node /tmp/audit-client-mac/harness/integration_real.mjs
# ALL_PASS（14/14）
```

结果要点：

- hello 携带 sessionNo，收到 ready；agent 加入后 player 收到 peer-joined；
- stream-info 分辨率 2560×1440 生效；offer/answer 真实中继；双方 ICE 互通；首帧事件；
- **900005 字节 SDP 经真实 signaling 原样到达**并回 answer；
- mousedown 产生 22 字节二进制输入帧并被 agent 收到；DataChannel label/按键帧正确；
- stats 真实上报（fps=60、packetsLost=2、recvFps=60）；agent 断开收到 peer-left；
- 同令牌重复连接触发真实关闭码 4001，页面显示“已在别处连接”且连接数不再增长（不自动重连）。

### 3.4 WKWebView 内运行

由 macOS 客户端 harness 加载真实 `/player/` 页面：`document.title=云游戏播放器`，叠层变为“等待云端实例”，
表明 WKWebView 中 WebSocket、player.js、URL 参数与信令 hello 均正常。

### 3.5 未覆盖

- 真实 H.264/Opus 解码与出画面（需要 Windows agent + GPU，本机没有）；
- 真实浏览器（Chrome/Safari）的自动播放策略、Pointer Lock、F11 全屏；本次用 Node WS + 假 RTC 驱动，
  RTC 只验证调用顺序与 SDP 流程，不验证解码/渲染；
- `?dc=negotiated` 与真实非 M120 对端的互通（无此对端）；
- 裸 UDP 回退（`docs/protocol.md` 第 4 节）在代码中未实现（原状）。

## 4. 仍存问题与风险

| 级别 | 问题 | 建议 |
|---|---|---|
| P2 | 浏览器拿不到 WS 握手 HTTP 状态，401/403 只能按“连续 3 次 1006”提示，可能误判网络问题 | 可让 signaling 在升级前返回 JSON 时同时提供 `/api/health` 探测，或由控制面主动 ticket 重签 |
| P2 | stats 首次采样码率为 0（需要两次采样差值） | 可接受；HUD 1 秒后正常 |
| P2 | 音频默认静音，点击画面才解除；触屏/无点击场景无声 | 可加“点击开始”按钮（README 已列为限制） |
| P3 | `F11`/全屏在 WKWebView 可能无效（客户端窗口有全屏按钮） | 维持文档说明 |
| P3 | 浏览器抢占 Cmd+Q/Ctrl+W 等系统组合键 | 无法完整转发，需 Keyboard Lock API（支持有限） |
| P3 | 快速连续 offer 只保留最新，若 agent 侧状态机依赖每个 offer 的 answer 会不同步 | 与 agent 约定“最新 offer 生效” |

契约：未改 signaling/control 的消息类型与字段；玩家侧只新增对 `error.code` 的致命码识别（`hello_invalid`）与参数校验。