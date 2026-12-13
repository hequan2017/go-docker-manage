# CG 云游戏 Windows 客户端（登录 + 大厅 + 启动器）

Windows 原生客户端（C++17 / Win32 / Direct2D / DirectWrite / WinHTTP），负责**登录、游戏大厅、会话创建**，
真正播放交给同目录的 `cg-player.exe`。不依赖 Qt / ImGui / WebView2 等第三方库，JSON 使用自带的最小解析器。

```
登录页 ──► 大厅（游戏库 / 我的会话）──► 启动会话 ──► CreateProcessW 拉起 cg-player.exe
```

## 目录

| 文件 | 说明 |
|---|---|
| `CMakeLists.txt` | 独立 CMake 工程（Windows 专用） |
| `src/main.cpp` | 入口：Per-Monitor DPI 感知、COM 初始化、消息循环 |
| `src/app.{h,cpp}` | 窗口与消息、页面状态机、登录/大厅业务、拉起播放器 |
| `src/api.{h,cpp}` | WinHTTP 异步客户端：工作线程发请求，结果经窗口消息回 UI 线程 |
| `src/json.{h,cpp}` | 最小 JSON 解析/序列化（含 \uXXXX、代理对、错误定位） |
| `src/quality.{h,cpp}` | 画质档位单一来源：值/标题/说明/短标签、合法性判断 |
| `src/ui.{h,cpp}` | Direct2D 绘制、DirectWrite 排版、布局与命中测试、输入框焦点/光标 |
| `src/config.{h,cpp}` | `%APPDATA%\cg-client\config.json` 读写与服务器地址规范化 |
| `src/util.{h,cpp}` | UTF-8/UTF-16、路径、命令行转义、时间/金额/时长格式化、Win32 错误文本 |

## 构建

要求：Windows 10 1809 及以上、Visual Studio 2022（MSVC）、Windows SDK 10、CMake ≥ 3.20。

```powershell
cmake -S cloudgame/client-win -B build-client -G "Visual Studio 17 2022" -A x64
cmake --build build-client --config Release
# 产物：build-client/Release/cg-client.exe
```

源码含中文，工程已对 MSVC 打开 `/utf-8`。若集成进根工程 `cloudgame/CMakeLists.txt`，
在 `if (WIN32)` 分支中追加 `add_subdirectory(client-win)` 即可（本目录未改动该文件）。

## 运行

1. 启动控制面服务（默认 `:8090`）与 signaling（默认 `:8443`），并确认种子数据已初始化。
2. 把 `cg-client.exe` 与 `cg-player.exe` 放在同一目录，或配置 `playerPath`。
3. 运行 `cg-client.exe`：
   - 服务器地址默认 `http://127.0.0.1:8090`，可在登录页修改；
   - 演示账号（种子数据）：`demo / demo123`；
   - 登录后进入游戏库，点击卡片选择画质，点「启动会话」。

启动成功后客户端执行的命令行：

```
"<目录>\cg-player.exe" --signaling <wsUrl> --session <sessionNo> --token <token> ^
  --control <控制面地址> --control-token <登录 JWT> --session-id <会话数字 id>
```

注意两个容易混淆的参数：`--session` 是服务端返回的 `sessionNo`（信令令牌里的 sid），
`--session-id` 是会话表主键（数字）；`--token` 是串流令牌，`--control-token` 是控制面登录 JWT。
控制面按心跳计费，缺任意一个心跳参数播放器就不会启用心跳，会话会在 90 秒无心跳后被自动结算，
因此启动器会同时透传三项。

查找播放器的顺序：`config.json` 的 `playerPath` → 本程序同目录的 `cg-player.exe`。
配置了 `playerPath` 但文件已被移走时会回退到同目录并在界面提示。
找不到或启动失败时会弹出 MessageBox，**并显示完整命令行**，可手动复制执行；会话本身已在服务端创建。

## 配置文件

路径：`%APPDATA%\cg-client\config.json`（目录不存在会自动创建）。

```json
{
  "serverUrl": "http://127.0.0.1:8090",
  "token": "<JWT>",
  "lastUsername": "demo",
  "playerPath": "",
  "quality": "1080p60"
}
```

| 字段 | 说明 |
|---|---|
| `serverUrl` | 控制面地址，登录页可改；自动补 `http://`、协议小写化、去尾部斜杠 |
| `token` | 登录成功写入，退出登录清空；启动时用于自动恢复登录 |
| `lastUsername` | 回填账号输入框 |
| `playerPath` | 可选，`cg-player.exe` 完整路径 |
| `quality` | 记住上次选择的画质（`720p60` / `1080p60` / `2k60` / `2k144` / `4k60` / `4k144`），非法值回退 `1080p60` |

> token 为明文保存（JWT 默认 7 天有效）。若需更强保护，可后续改用 DPAPI（`CryptProtectData`）加密。

## 界面与交互

- **登录页**：居中卡片，服务器地址 / 账号 / 密码（注册模式多一个昵称），登录与注册切换。
  错误提示在卡片内显示，网络异常同时出现在右下角 toast。
  登录只校验密码非空（历史账号密码长度可能不足 6 位）；注册按控制面规则本地预校验：
  用户名 3-32 位字母/数字/下划线、密码 6-64 位、昵称最多 32 个字符。
- **大厅顶部栏**：品牌、游戏库 / 我的会话切换、昵称（管理员带标记）、余额、刷新、退出登录。
- **游戏库**：分类筛选 chip + 3 列卡片网格；卡片为**渐变封面 + 首字**（服务端 `cover` 为空时的兜底，
  当前版本不下载网络封面）+ 名称 + 分类 + 价格；点击弹出两列画质卡片，共六档：
  720p60 / 1080p60 / 2K60 / 2K144 / 4K60 / 4K144（4K144 目标 80Mbps，卡片标注“需要万兆/高带宽”）。
- **我的会话**：会话号 / 游戏 / 状态 / 画质 / 时长 / 费用 / 结束按钮；每 5 秒轮询一次，
  运行中会话按「已计费秒数 + 距上次心跳的秒数」估算实时时长；结束前二次确认。
- **主题与排版**：深色主题；所有文字用 DirectWrite；按钮/输入框自绘焦点、悬停与光标（500ms 闪烁）；
  支持 Per-Monitor DPI，窗口默认 1280×800、最小 1024×720。
- **快捷键**：`Tab` / `Shift+Tab` 切换焦点、`Enter` 登录或确认、`Esc` 关闭弹窗、
  `F5` 刷新（大厅）、输入框内 `Backspace` / `Delete` / 方向键 / `Home` / `End` / `Ctrl+←→`。

## 网络与错误处理

- WinHTTP 错误码统一翻译为中文：连接被拒（服务未启动）、域名解析失败、超时、连接中断、HTTPS 证书错误等。
- 创建会话的 `POST /api/sessions` 单独使用 35 秒接收超时（节点分配虚拟机 + 拉起 agent 可能超过
  默认 10 秒）；其他请求仍为 10 秒，避免列表请求长时间占用工作线程。
- 响应统一按 `{code,msg,data}` 解析：
  - HTTP 2xx 且 `code==0` 视为成功；
  - 非 2xx 优先展示服务端 `msg`，为空时按状态码兜底（400 参数、401 登录过期、403 权限、
    404 不存在、409 余额不足/状态冲突、502 无可用节点等）；
  - 直接返回数组的列表接口也做兼容。
- 任意接口返回 401：清空 token、回到登录页并提示「登录已过期」。
- 会话创建失败时保留画质弹窗，方便改档重试；余额不足、无可用节点的提示来自服务端 msg 或状态码兜底。
- 列表解析对包装字段做容错：`data` 为数组，或 `items` / `list` / `games` / `sessions` / `rows` 之一。
- 重新登录会先丢弃磁盘上的旧 token，避免登录失败后下次启动仍拿失效令牌静默重试。

用到的接口：

| 方法 | 路径 | 用途 |
|---|---|---|
| POST | `/api/auth/login` | 登录，取 `token` 与 `user` |
| POST | `/api/auth/register` | 注册，成功后自动登录 |
| GET | `/api/me` | 自动恢复登录、刷新余额 |
| GET | `/api/games` | 游戏库 |
| GET | `/api/sessions?limit=50` | 我的会话 |
| POST | `/api/sessions` | 创建会话，取 `session.sessionNo` / `session.id` 与 `stream.wsUrl/token` |
| POST | `/api/sessions/{id}/stop` | 结束会话并结算 |

心跳（`/heartbeat`）由播放器 `cg-player.exe` 负责，启动器不重复上报。
启动器创建会话后把 `--control` / `--control-token` / `--session-id` 三项透传给播放器；
注意 `--session` 是 `sessionNo`，`--session-id` 才是控制面数字主键，两者不能混用。

## 线程与生命周期

- UI 线程：窗口消息、界面绘制、所有业务状态。
- 两个 HTTP 工作线程：共享请求队列并发执行（刷新时账户 / 游戏库 / 会话可并行），
  结果写入受锁保护的映射后 `PostMessage(WM_APP+0x21)`。
  回调在 UI 线程执行，闭包捕获 `generation`；退出登录 / 窗口销毁时递增代号并清空回调，旧响应直接丢弃。
- API 客户端析构/退出时先 join 工作线程，再清理回调，避免悬空 `this`。
- 渲染目标丢失（`D2DERR_RECREATE_TARGET`，如驱动切换、远程桌面）时自动重建，下一帧重画。

## 验证（开发机 macOS，未做 Windows 真机编译）

- 8 个源文件通过桩头文件 + `clang++ -std=c++17 -fsyntax-only -Wall -Wextra -Wshadow` 检查（Windows/D2D/DWrite/WinHTTP 头由临时桩提供）。
- 无头 UI 冒烟 148 项：登录 / 注册（1280×800、1024×720、200% DPI）、9 卡游戏库与滚动、
  15 行会话表与滚动、六档画质弹窗（两列，含 4K144 的“万兆/高带宽”提示）、结束弹窗、Toast；
  命中 ID、面板边界、绘制矩形、clip/layer 平衡全部通过。
- 应用层冒烟 200 项：真实控制面响应解析（登录 / 游戏 / 会话 / 建会话六档）、
  400/401/403/404/409 文案透传、token 持久化与退出清理、播放器参数转义、35 秒超时、
  心跳三项透传、`--session` 与 `--session-id` 区分、Tab/Enter/Esc 与输入光标。
- 真实接口：临时控制面（127.0.0.1:18190 + 临时 SQLite）逐个 curl 验证登录 / 注册 / 游戏库 /
  六档建会话 / 心跳 / 停止 / ticket / 钱包 / 会话列表 / 余额不足 / 节点不可用 / 401 / 403。
- 详细功能清单与结论见 [`docs/audit/client-win.md`](../docs/audit/client-win.md)。

## 已知限制

- **未在 Windows 上编译验证**：开发机为 macOS，仅用自制的 Windows/D2D/DWrite/WinHTTP 桩头文件做了
  `clang -fsyntax-only -Wall -Wextra` 全量语法检查，并单独验证了 JSON、时间解析、命令行转义等纯逻辑。
  首次在 VS2022 上构建可能需要按 SDK 版本做少量调整。
- 游戏封面只做渐变 + 首字，不下载 `cover` 图片（字段已读取，留作后续）。
- 输入法：只接收最终字符（`WM_CHAR`），没有 IME 组字预览与候选窗定位，中文输入体验不完整。
- 输入框为单行，无选区、剪贴板、撤销、密码可见切换；焦点循环不区分正向/反向样式。
- 滚动仅支持鼠标滚轮，滚动条不可拖拽；无键盘导航（卡片/列表不可 Tab 聚焦）。
- 会话列表只做展示与结束：不含重连（`/ticket`）、会话详情、启动前余额预估；
  若播放器未启动，服务端会话会在 90 秒无心跳后自动结算关闭（符合控制面设计）。
- 退出登录只清理本地登录态，不会结束已启动的播放器/会话；播放器仍会用旧 JWT 心跳并继续计费，
  需要重新登录后在「我的会话」里结束，或直接关闭播放器等 90 秒自动结算。
- 4K144 目标码率 80Mbps，需要万兆/高带宽网络与足够强的硬件解码；客户端只负责选择档位，
  实际编码参数由实例 agent 按控制面下发决定。
- 播放器路径只能改配置文件，没有设置界面；`MessageBox` 是系统 UI，不受深色主题控制。
- 心跳参数把控制面登录 JWT 放在子进程命令行里（`--control-token`），本机其他用户可
  通过进程列表看到；播放器契约要求这样做，更高安全等级需要改成一次性会话令牌或本地 IPC。
  “找不到播放器”弹窗也会显示含令牌的完整命令行，客户端已加提示要求勿截图/分享。

## 后续 TODO

1. 封面图加载（WinHTTP + WIC，带本地缓存）。
2. IME 组字（`WM_IME_*` 消息 + Imm32）与输入框选区/剪贴板。
3. 会话重连（`/api/sessions/{id}/ticket`）、会话详情与费用预估。
4. 播放器路径设置界面、启动前检测播放器是否存在并引导。
5. 列表键盘导航、滚动条拖拽、明暗主题切换。
6. 在 Windows 真机接入 CI 编译与基础 UI 冒烟测试。
7. 降低令牌暴露：播放器心跳改用会话级一次性令牌，或由启动器经命名管道/本地 HTTP 代理转发心跳。
