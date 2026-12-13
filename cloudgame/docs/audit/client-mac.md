# macOS 登录端（cloudgame/client-mac）全功能复检

复检日期：2026-12-13  
范围：`cloudgame/client-mac/**`（只读依赖 `cloudgame/control`、`app/signaling`、`cloudgame/web-player` 的契约，未改控制面/信令）  
环境：macOS 27.3 / Swift 6.4.2（CLT，无 Xcode）/ Node v25.6.1  
复检期间仓库中 control/signaling 有并行改动；已用当前源码重建 control(:18093)/signaling(:18447) 重跑契约与联调，客户端结论一致。

## 1. 结论

构建通过，登录/注册、会话列表/继续、心跳、ticket、错误提示、WKWebView 播放页与 UserDefaults 均跑通。
发现并修复 1 个 P0（播放页 session 传了数据库 id，signaling 必回 4004）和 8 个 P1/P2 问题；
控制面 HTTP/WS 契约未改，只新增客户端字段读取与 UI 行为。

| 功能 | 结论 | 说明 |
|---|---|---|
| `swift build --build-system native` | 通过 | clean build 55.75s，无编译警告（除系统提示 native 后端弃用） |
| 登录 / `/api/auth/login` | 通过 | token 写入 UserDefaults，冷启动 `/api/me` 恢复登录态 |
| 注册 / `/api/auth/register` | 通过 | 注册后自动再登录一次；昵称可空 |
| 登录失败提示 | **已修复** | 原先任何 HTTP 401 都映射为“登录已过期”，错误密码看不到“用户名或密码错误” |
| 游戏库 / `/api/games` | 通过 | 8 款种子游戏，价格/标签解码正常 |
| 余额 / `/api/me` | 通过 | 分→元展示，`¥199.82` 等 |
| 画质档位 | **已修复** | 补 `4K60`；历史非法值回落到 `1080p60` |
| 创建会话 / `POST /api/sessions` | 通过 | 返回 session、stream(wsUrl/token)、remainingSeconds |
| 播放页 URL / WKWebView | **已修复（P0）** | `session` 必须用 sessionNo，不能用自增 id；WKWebView 实测加载并连上 signaling |
| 会话列表 | **已改进** | running/creating/arrears 三个状态合并展示（原先只看 running，欠费会话会“消失”） |
| 继续会话 / ticket | **已修复** | 仅 running/arrears 可点；ticket 不返回剩余时长，改用列表里的 `remainingSeconds` 兜底 |
| 结束会话 / stop | 通过 | 结束成功刷新列表/余额；服务端已结束时不再误报“结束请求失败” |
| 心跳 10s | 通过（契约级） | rtt/fps/bitrate/packetLoss 字段与 `docs/control-api.md` 一致；40903/40400 自动关窗 |
| `shouldStop=true` | 通过（代码路径） | 心跳返回后自动 stop 并关窗 |
| 播放窗口 | **已改进** | 顶部新增错误提示条；agent `bye` 自动 stop；关闭确认、全屏保留 |
| Cmd+Q 退出 | **已修复** | `applicationShouldTerminate` 先 stop，最多等 3 秒 |
| UserDefaults | **已修复** | 空地址回落默认；地址规范化展示；非法画质回落 |
| JS 桥 `cgStats`/`cgEvent` | 通过 | 实测 cgStats 数值/分辨率、cgEvent first-frame 均能解析 |

## 2. 修复点（文件:行）

1. **P0 播放页 session 用错标识**：`AppState.swift:526` `playerURL` 现在优先 `session.sessionNo`，缺失才回退 `session.id`。
   - 证据：用数值 id 发 hello，signaling 返回 `{"code":"session_mismatch"}` 并关闭 4004；
     用 sessionNo 才收到 `ready`。令牌 payload 为 `{"sid":"CG202612130001","role":"player",...}`。
2. **登录 401 误判**：`APIClient.swift:76,103,111` 新增 `isAuthEndpoint`，`/api/auth/*` 的 401 保留服务端中文提示。
3. **心跳遇到已结束会话死循环**：`AppState.swift:428,442,451` 识别业务码 `40903`/`40400`，本地关窗并刷新，不再继续发心跳。
4. **ticket 后可用时长显示 `--`**：`Models.swift:207` 新增 `remainingSeconds`；`AppState.swift:287` 用它兜底。
5. **“继续”按钮误开放**：`Models.swift:220` 新增 `canResume`；`LobbyView.swift:264` 只在 running/arrears 启用。
6. **会话列表漏 creating/arrears**：`AppState.swift:220` 三个状态各查一次并去重排序。
7. **播放窗口错误不可见**：`PlayerWindowView.swift:13,34` 顶部红色错误条；`CloudGameMacApp.swift` 的 bye 处理在 `PlayerWindowView.swift:22`，agent 主动 bye 立即 stop。
8. **Cmd+Q 不停会话**：`CloudGameMacApp.swift:14,30,47-61` 注入 AppState，`terminateLater` + 3 秒超时。
9. **UserDefaults 脏值**：`AppState.swift:16,47,50` 与 `PlayerSessionModel.swift:83`（剩余 0 秒不再显示 `--`）。
10. **注册流程复用令牌**：`AppState.swift:159-168` 新增 `applyLogin`；`register`（`AppState.swift:119-156`）优先使用注册响应的 token，形状不同才回退 `/api/auth/login`；注册失败（如 409）不再被误报成登录失败。

## 3. 验证方式与结果

临时环境（18090/18443 被并行复检进程占用，改用独立端口，临时库在 `/tmp`，不落仓库）：

```bash
/tmp/audit-client-mac/bin/signaling -f /tmp/audit-client-mac/signaling.yaml   # 127.0.0.1:18447, secret dev-stream-secret
/tmp/audit-client-mac/bin/control   -f /tmp/audit-client-mac/control.yaml     # 127.0.0.1:18093, DB /tmp/audit-client-mac/data/control.db
```

### 3.1 构建

```bash
cd cloudgame/client-mac
swift package clean
swift build --build-system native
# Build complete! (55.75s)
```

### 3.2 真实控制面契约（APIClient + Models 原文件编译进临时 harness）

```bash
/tmp/audit-client-mac/bin/api-harness
```

结果：`ALL_PASS`（12 项）——错误密码提示、注册+登录、`/api/me` 平铺解码、8 款游戏、非法画质提示、
创建会话（sessionNo、wsUrl、remainingSeconds=1800）、会话列表、心跳、ticket 平铺 wsUrl/token、stop 后 closed、
无效 token → `unauthorized`。

### 3.3 AppState + UserDefaults + WKWebView + JS 桥

```bash
/tmp/audit-client-mac/bin/appstate-harness
```

结果：`ALL_PASS`（24 项），包括：

- UserDefaults 地址规范化（`127.0.0.1:18093` → `http://127.0.0.1:18093/`）、画质校验与非法值回落；
- 登录、games=8、token 写回、登出清理、错误密码提示；
- 注册（控制面直接返回 token）与重名 409 提示；
- 创建会话后列表可见、`remainingSeconds` 解码、**播放 URL 的 session=sessionNo**、token 一致；
- WKWebView 加载真实播放页：`document.title=云游戏播放器`，叠层变“等待云端实例”（说明页面已连上 signaling 并发 hello）；
- JS 桥：cgStats 的 fps/bitrate/分辨率/packetLoss 与 cgEvent 的 first-frame 均正确；
- PlayerSessionModel 文案与剩余时长格式（nil→`--`、0→`0 秒`、65→`1 分 5 秒`）；
- 用本地 token 冷启动恢复登录态；登出并结束会话。

### 3.4 真实 signaling 联调（本机 18447）

与 web-player 的联调脚本共用：用真实 player 令牌连 signaling、用 HMAC 自签 agent 令牌加入房间，
验证 peer-joined/offer/answer/ICE/peer-left；客户端侧 `session=CG...` 能正常 `ready`。

### 3.5 未自动化 / 未覆盖

- 播放窗口的红点关闭确认、全屏按钮、Cmd+Q 需要 GUI 交互，本次只做到编译 + 代码路径审查；
- 心跳 10 秒循环与 `shouldStop` 只验证了 API 契约和代码路径，没有真实播放窗口跑 10 秒（避免抢占桌面焦点）；
- 无 Windows agent/GPU，未验证真实 H.264/Opus 出画面与 WKWebView 解码。

## 4. 仍存问题与风险

| 级别 | 问题 | 建议 |
|---|---|---|
| P2 | 控制面 JWT 明文存 UserDefaults（非 Keychain） | 分发版改 Keychain，或至少加访问级别说明 |
| P2 | 心跳 403（账号被禁用）未特殊处理，会继续重试直到控制面 90s 回收 | 可把 40300 也视为需要结束会话 |
| P2 | 关闭窗口确认框使用 `alert.runModal()`，会阻塞主线程 | 可改 sheet，非必须 |
| P3 | 播放页加载失败只有提示条，没有“重新加载”按钮 | 可加重载按钮复用 WKWebView.reload |
| P3 | 管理后台不在本客户端范围 | 维持只读游戏库 |
| P3 | 4K60 档位已补，但控制面/文档需继续保持一致 | 新增档位时同步 `qualityOptions` 与 README |

安全与契约：未改动任何控制面接口、字段名或响应形状；客户端只新增可选字段读取（`remainingSeconds`、`canResume` 为计算属性）。