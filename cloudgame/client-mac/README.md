# macOS 登录端（cloudgame/client-mac）

SwiftUI 可执行包：登录/注册 → 游戏库 → 创建会话 → 弹出播放窗口（WKWebView 加载控制面托管的
Web 播放器）→ 心跳计费 / 结束会话。HTTP 用 URLSession，播放页用 WebKit，无第三方依赖。

```
cloudgame/client-mac
├── Package.swift                 # swift-tools-version 5.9，macOS 13+，可执行 target
├── Sources/CloudGameMac/
│   ├── CloudGameMacApp.swift     # @main SwiftUI App + AppDelegate（CLT 下激活窗口）
│   ├── Models.swift              # 控制面 DTO、金额/时间格式化、容错解码
│   ├── APIClient.swift           # URLSession + {code,msg,data} 包装 + 错误映射
│   ├── AppState.swift            # 登录态、游戏/会话列表、播放窗口、10 秒心跳
│   ├── PlayerSessionModel.swift  # 单次播放的状态、统计、桥接事件
│   ├── PlayerWindowController.swift # 独立播放窗口、关闭确认、全屏
│   ├── WebPlayerView.swift       # WKWebView + JS 消息桥
│   ├── PlayerWindowView.swift    # 窗口顶部状态条 + 结束会话
│   ├── RootView.swift            # 登录/大厅切换
│   ├── LoginView.swift           # 登录/注册、服务器地址
│   └── LobbyView.swift           # 余额、游戏网格、画质、我的会话、退出
├── scripts/build-app.sh          # 打包最小 .app（补 Info.plist）
└── dist/                         # 打包产物（gitignore）
```

## 1. 构建与运行

环境：macOS 13+、Swift 5.9+（开发机为 Swift 6.4 + Command Line Tools，无需 Xcode）。

```bash
cd cloudgame/client-mac
swift build
swift run
```

### SwiftPM 6.4 + CLT 27 的已知问题

在只安装 Command Line Tools、未安装 Xcode 的机器上，**默认 swiftbuild 后端会在编译开始前**
报错（与包内容无关，空包同样复现）：

```
error: SessionFailedError(error: Could not initialize build system, diagnostics: [... message: "Unknown error parsing property list" ...])
```

这是 SwiftPM 的已知问题（swiftlang/swift-package-manager#10561 / #10874），不是本项目的代码问题。
两种可用方式：

```bash
# 方式一：显式使用旧后端（本机可用）
swift build --build-system native
swift run --build-system native

# 方式二：安装 Xcode 并 xcode-select 到 Xcode 后，普通 swift build 即可
```

`scripts/build-app.sh` 会先尝试默认命令，失败后自动回退到 native 后端，并生成
`dist/CloudGameMac.app`（Info.plist 里放开 http 控制面与本地网络）：

```bash
CONFIG=release ./scripts/build-app.sh
open dist/CloudGameMac.app
```

### 为什么登录表单不用 @State

CLT 没有随附 SwiftUI 的宏插件（SwiftUIMacros），使用 ` @State ` 会直接报
`macro 'State()'; plugin for module 'SwiftUIMacros' not found`。
因此登录表单改为经典的 ` @StateObject ` + ` @Published `（Combine 属性包装器，不是宏）；
`@ObservedObject` / ` @EnvironmentObject` / ` @StateObject` 都是普通属性包装器，可正常使用。
后续如果换到 Xcode 工具链，可以改回 ` @State `。

## 2. 配置与持久化

| UserDefaults key | 说明 |
|---|---|
| `cg.serverURL` | 控制面地址，默认 `http://127.0.0.1:8090`，登录页可编辑；读写时统一规范化（补协议/末尾斜杠） |
| `cg.token` | 控制面 JWT；启动时若存在会自动 GET /api/me 恢复登录态 |
| `cg.quality` | 画质档位，默认 `1080p60`，可选 `720p60 / 1080p60 / 2K60 / 2K144 / 4K60 / 4K144`；历史非法值回落到 `1080p60` |

服务器地址支持省略 `http://`（会自动补全），也支持反向代理路径前缀（会在末尾补 `/`）。
客户端按控制面契约使用 `Authorization: Bearer <token>`，金额一律按“分”展示。

## 3. 使用的控制面接口

| 方法 | 路径 | 客户端用途 |
|---|---|---|
| POST | `/api/auth/login` | 登录，保存 token 与 user |
| POST | `/api/auth/register` | 注册；响应带 token 时直接使用，形状不同则回退登录一次 |
| GET | `/api/me` | 恢复登录态、刷新余额 |
| GET | `/api/games` | 游戏库（服务端只返回上架游戏） |
| GET | `/api/sessions?status=...&limit=20` | 我的会话（running / creating / arrears 各查一次后合并） |
| POST | `/api/sessions` | `{gameId,quality}` → session + stream + remainingSeconds |
| POST | `/api/sessions/{id}/heartbeat` | 每 10 秒，带 rttMs/fps/bitrateKbps/packetLoss |
| POST | `/api/sessions/{id}/stop` | 结束会话（窗口“结束会话”/关闭确认/退出登录） |
| POST | `/api/sessions/{id}/ticket` | “继续”已存在的会话时重新签发播放令牌 |

创建成功后拼播放地址：

```
<server>/player/?ws=<stream.wsUrl>&token=<stream.token>&session=<session.sessionNo>
```

`session` 必须与播放令牌 payload 的 `sid` 一致：控制面签发的是 **sessionNo**（如 `CG202612130001`），
不是数据库自增 id；传错会被 signaling 以 `4004/session_mismatch` 拒绝，页面无法出画面。
代码里优先用 `session.sessionNo`，缺失时才回退 `session.id`。

播放页路径与 `WebPlayer.Dir` 对应；如果控制面改了静态目录，需要同步这里。

## 4. 播放窗口与心跳

- 每个会话弹出一个独立 `NSWindow`（1280×800，可全屏），窗口内顶部显示 FPS/码率/RTT/丢包/可用时长；
  播放页加载失败、信令鉴权失败等错误会以红色提示条显示在窗口顶部（不再只有状态点变色）。
- 点窗口关闭按钮会弹确认框；确认后先发 stop，再关窗；取消则继续游戏。
- 窗口内“结束会话”按钮同样走 `stopActiveSession`，成功后关闭窗口并刷新余额/会话列表。
- 心跳任务每 10 秒调用一次 heartbeat：
  - 统计来自 WKWebView 的 JS 桥 `window.webkit.messageHandlers.cgStats`（web-player 每秒推送）；
  - `shouldStop=true`（欠费/超时）时自动 stop 并关闭窗口；
  - 连续 3 次失败只在界面提示，不打断播放；401 时清理登录态；
  - 服务端返回会话已结束（业务码 `40903`/40400）时本地直接关窗收尾，不再刷无效心跳。
- 事件桥 `cgEvent`：`first-frame` / `peer-joined` / `peer-left` / `closed` / `bye` / `error`，
  用于窗口状态文案；其中 `bye` 表示 agent 主动结束会话，客户端会立即 stop 并关窗，避免继续计费。

## 5. 联调顺序

1. 启动控制面（会自动种子 `demo/demo123`、`admin/admin123` 与游戏数据）。
2. 启动 signaling：`cd app/signaling && go run . -f etc/signaling.yaml`。
3. 启动客户端：`swift run --build-system native`（或打开打包后的 .app）。
4. 登录 `demo`，确认大厅余额与游戏库来自控制面；选择画质。
5. 点“开始游戏”→ 控制面创建会话并在后台用 `agent-command` 在 Windows 节点拉起 agent。
6. 播放窗口加载 `<server>/player/?ws=...`：页面连 signaling，agent 发 offer，出画面后顶部 FPS 有值。
7. 观察控制面日志：每 10 秒应有一次 heartbeat；关闭窗口后会话应为 `closed` 且完成结算。
8. “继续”已有会话会走 ticket 重新签发令牌，用于关掉播放窗口后再次进入；
   仅 `running`/`arrears` 可继续（`creating`/`closing` 会被控制面拒绝，按钮已禁用）。

## 6. 已知限制与 TODO

- Cmd+Q 退出时会在 `applicationShouldTerminate` 里先 stop 当前会话，最多等待 3 秒；
  超时（网络异常）则交给控制面 90 秒心跳超时兜底，避免退出被 URLSession 卡住。
- 播放中令牌过期（WS 4001/4004）只在页面内报错，客户端不会自动 ticket 重签；需关闭窗口后点“继续”。
  web-player 会在连续 3 次握手失败后提示“播放令牌可能已过期”，但仍保留重试按钮。
- 管理员账号目前只能看游戏库，管理后台不在此客户端范围内。
- 画质档位必须与控制面校验保持一致；新增档位需同时改 `AppState.qualityOptions` 与 web-player README。
- 用 `swift run` 直接跑时没有 App Bundle，http 域名可能被 ATS 拦截（IP/localhost 一般可用）；
  分发或连非本机域名时请用 `scripts/build-app.sh` 打包后的 .app（已放行 ATS）。
- 不做本地日志落盘与崩溃上报，错误显示在界面和 stderr。
- 没有单元测试（按项目约定）；验证以 `swift build --build-system native` 为准。

## 8. 复检记录

登录/注册、会话列表/继续、心跳、ticket、错误提示、WKWebView 播放页与 UserDefaults 的复检结论、
修复点与验证命令见 [docs/audit/client-mac.md](../docs/audit/client-mac.md)。

## 7. 风险

- 控制面字段命名若与 `docs/control-api.md` 不一致，客户端虽对 `/api/me`、ticket、列表做了容错，
  仍可能需要同步改 `Models.swift`。
- WKWebView 的 WebRTC/H.264 解码依赖系统 WebKit；H.265 等编码不支持。
- 窗口关闭与异步 stop 已加去重保护；网络极慢时窗口先关、服务端稍后结算，属于预期行为。
