# client-win（Windows 登录端）全功能复检报告

- 复检日期：2026-12-13
- 范围：仅修改 `cloudgame/client-win/**`，另新增本报告；未改动其他目录（工作树中其他组件的并行改动不属于本次复检）
- 基线：仓库 `HEAD`（复检期间的跨组件并行改动不属本报告）
- 结论：登录/注册、游戏库、六档建会话、会话列表、停止、钱包余额、401/403/404/409/节点不可用/余额不足均通过；
  本目录 8 个源文件通过 Windows/D2D/DWrite/WinHTTP 桩的 `clang -fsyntax-only`，无头 UI 冒烟 148 项、
  应用层冒烟 200 项全部通过。修复 11 处（含 2 个 P0：播放器心跳参数缺失、建会话 10 秒超时过短）。
  未做 Windows 实机编译/运行。

## 1. 功能清单与结论

| 功能 | 接口 / 入口 | 结论 | 主要验证 |
|---|---|---|---|
| 登录 | `POST /api/auth/login` | 通过 | 真实控制面 200/401/403；客户端解析 token+user；密码只校验非空；失败提示不泄漏细节 |
| 注册 | `POST /api/auth/register` | 通过（已修） | 控制面要求 3-32 位用户名、6-64 位密码；客户端原先只校验 4 位密码，已对齐 |
| 自动恢复登录 | `GET /api/me` | 通过 | token 持久化、启动校验；401/403 清 token 回登录页 |
| 余额展示 | `GET /api/me` 的 `balanceCents` | 通过 | `/api/me` 与登录响应均带余额；大厅顶部余额与“--”兜底 |
| 游戏库 | `GET /api/games` | 通过 | 真实 8 条游戏/6 分类；包装字段与直接数组都兼容；空态提示 |
| 六档建会话 | `POST /api/sessions`（`720p60/1080p60/2k60/2k144/4k60/4k144`） | 通过（已修超时） | 真实控制面六档全部 200；档位原样回显；35 秒接收超时 |
| 播放器拉起 | `CreateProcessW` + `cg-player.exe` | 通过（已修心跳参数） | 13 个参数、`--session` 与 `--session-id` 区分、引号转义往返一致 |
| 心跳 | `POST /api/sessions/{id}/heartbeat` | 契约通过；由播放器执行 | curl 200（shouldStop=false）；closed 后 409；启动器把三项参数透传给播放器 |
| 停止会话 | `POST /api/sessions/{id}/stop` | 通过 | 200 `status=closed`；重复停止幂等；客户端二次确认后刷新会话与余额 |
| ticket | `POST /api/sessions/{id}/ticket` | 契约通过；客户端未接 UI | running 200 返回新 token/wsUrl；closed 409；进入“仍存问题” |
| 会话列表 | `GET /api/sessions?limit=50` | 通过 | 真实 6 条会话解析；5 秒轮询；运行中按心跳时间估算实时时长 |
| 钱包 | `GET /api/wallet`、`POST /api/wallet/recharge` | 通过（复检后新增） | 余额/50 条流水弹窗、充值、演示关闭提示；应用层 91 项冒烟通过 |
| 余额不足 | 40901 | 通过 | 真实 `余额不足：…还需 ¥3.00…` 文案原样展示；画质弹窗保留可改档重试 |
| 节点不可用 | 40902 | 通过 | 真实 `没有可用节点…` 文案原样展示 |
| 401 | 40100 | 通过 | 启动器/建会话/停止/ticket 相关请求收到 401 时清 token 回登录页 |
| 403 | 40300 | 通过 | 账号禁用时 `/api/me` 触发退出；越权会话按服务端 msg 提示 |
| D2D 布局 | 1280×800 / 1024×720 / 200% DPI | 通过 | 登录/注册卡片、9 卡网格、15 行会话表、六档弹窗、结束弹窗、Toast 均无非法矩形 |
| 焦点/回车/滚动 | Tab/Shift+Tab/Enter/Esc/滚轮 | 通过 | 焦点循环、光标定位、弹窗打开时禁止滚动背后列表、滚轮边界钳制 |
| 退出登录清理 | `DoLogout` | 通过 | 内存+磁盘 token、大厅数据、错误提示、toast、悬停/按下状态全部清理 |
| WinHTTP 超时/错误 | `api.cpp` | 通过 | 连接拒绝/域名解析/超时/连接中断/证书/非法地址均有中文提示；建会话 35 秒 |

## 2. 验证方式与命令

### 2.1 临时控制面（不占用 8090/8443）

`18090` 复检期间已被另一个审计进程占用，改用 `18190`，避免端口冲突；signaling 只用其地址字符串，不要求在线。

```bash
# 临时配置：ListenOn 0.0.0.0:18190，DB /tmp/cg-audit/control.db
# Signaling.BaseURL ws://127.0.0.1:18443/ws，NodeAgent.Enabled=false
cd /Users/he/devops/go-docker-manage
go build -o /tmp/cg-control ./cloudgame/control
/tmp/cg-control -f /tmp/cg-audit/control.yaml
```

逐接口 curl（示例，`$B=http://127.0.0.1:18190`）：

```bash
B=http://127.0.0.1:18190
curl -sS -H 'Content-Type: application/json' -d '{"username":"demo","password":"demo123"}' $B/api/auth/login
TOKEN=$(jq -r .data.token login.json)
curl -sS -H "Authorization: Bearer $TOKEN" $B/api/me
curl -sS -H "Authorization: Bearer $TOKEN" $B/api/games
for q in 720p60 1080p60 2k60 2k144 4k60 4k144; do
  curl -sS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
       -d "{\"gameId\":1,\"quality\":\"$q\"}" $B/api/sessions
done
curl -sS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{"rttMs":18,"fps":60,"bitrateKbps":15000,"packetLoss":0.2}' \
     $B/api/sessions/<id>/heartbeat
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{}' $B/api/sessions/<id>/stop
curl -sS -X POST -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
     -d '{}' $B/api/sessions/<id>/ticket
curl -sS -H "Authorization: Bearer $TOKEN" $B/api/wallet
curl -sS -H "Authorization: Bearer $TOKEN" "$B/api/sessions?limit=50"
```

错误路径另外验证：无 token/伪造 token（401）、普通用户访问他人会话（403）、禁用账号登录/旧 token（403）、
不存在游戏（404）、非法画质（400）、并发会话上限/余额不足/节点全下线（409）、closed 后再心跳/ticket（40903）。

### 2.2 语法检查（macOS + 自建 Windows/D2D/DWrite/WinHTTP 桩）

```bash
cd cloudgame/client-win
for f in src/*.cpp; do
  clang++ -std=c++17 -fsyntax-only -Wall -Wextra -Wshadow \
    -I/tmp/cg-stub/include -Isrc "$f"
done
```

结果：8/8 通过，无警告。桩头文件与 Fake 后端只放在 `/tmp/cg-stub`，未入仓库（遵守“不写单测”约定）。

### 2.3 无头 UI 冒烟（Fake D2D/DWrite）

```bash
clang++ -std=c++17 -g -O0 -Wall -Wextra -I/tmp/cg-stub/include -Isrc \
  /tmp/cg-stub/ui_smoke.cpp src/ui.cpp src/util.cpp src/quality.cpp \
  /tmp/cg-stub/stub_win.cpp -o /tmp/cg-stub/ui_smoke
/tmp/cg-stub/ui_smoke
# UI 冒烟：148 项检查，0 项失败
```

覆盖：登录/注册（1280×800、1024×720、200% DPI）、9 卡游戏库与分类过滤/空态、15 行会话表、
六档画质弹窗（含 4K144 提示与推荐徽标）、结束弹窗（含忙态）、Toast 长文案；
命中 ID、输入框矩形、面板边界、绘制矩形合法性、clip/layer 配平。

### 2.4 应用层冒烟（真实响应样例 + Fake WinHTTP）

```bash
clang++ -std=c++17 -g -O0 -Wall -Wextra -I/tmp/cg-stub/include -Isrc \
  /tmp/cg-stub/app_smoke.cpp src/app.cpp src/api.cpp src/config.cpp src/json.cpp \
  src/quality.cpp src/ui.cpp src/util.cpp /tmp/cg-stub/stub_win.cpp -o /tmp/cg-stub/app_smoke
/tmp/cg-stub/app_smoke
# 应用层冒烟：200 项检查，0 项失败
```

覆盖：真实控制面响应（登录 / 游戏 / 会话 / 建会话六档）解析、真实 400/401/403/404/409 文案透传、
token 持久化与登录失败清理、播放器参数转义与 13 参数、35 秒超时与复位、心跳三项、
`--session`/`--session-id` 区分、Tab/Enter/Esc、光标定位、退出清理。

## 3. 修复点

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| P0-1 | `src/app.cpp:1222-1249`、`src/app.h:80-82`、`src/app.cpp:1159` | 拉起播放器只传 `--signaling/--session/--token`，播放器不会启用心跳，会话 90 秒被控制面自动结算 | 从建会话响应取 `session.id`，追加 `--control <serverUrl> --control-token <用户 JWT> --session-id <数字 id>`；三项齐全才追加，避免半套参数让播放器启动失败 |
| P0-2 | `src/app.cpp:24`、`src/app.cpp:1184`、`src/api.h:46-49,64-68`、`src/api.cpp:238-245,366-373` | 建会话沿用 10 秒接收超时；节点分配 VM + 拉起 agent 可能更久，服务端已建会话但客户端报失败 | 增加单请求接收超时：`POST /api/sessions` 用 35 秒；同一工作线程的后续请求复位 10 秒，避免超时“粘住” |
| P1-1 | `src/app.cpp:39-61,694-719` | 注册只校验密码 ≥4 位，与控制面 6-64 位（UTF-8 字节）、用户名 3-32 位、昵称 ≤32 字符不一致，用户要等服务端报错 | 注册模式本地预校验，密码按 UTF-8 字节数；登录只要求密码非空（历史账号可能 <6 位） |
| P1-2 | `src/app.cpp:722-726` | 重新登录前先 `SaveConfig()`，旧 token 可能继续留在磁盘；登录失败后下次启动仍拿失效 token 静默重试 | 开始新一轮登录时清空并落盘旧 token |
| P1-3 | `src/api.cpp:115-155` | WinHTTP 错误映射覆盖不全（证书细分、无效响应、重定向、代理错误等） | 补充 9 类错误的中文可操作提示 |
| P1-4 | `src/app.cpp:1227-1262` | 配置的 `playerPath` 失效时直接失败，不按 README 的“先配置、再同目录”顺序回退 | 回退到同目录 `cg-player.exe` 并 toast 提示；两处都缺失才弹窗 |
| P2-1 | `src/app.cpp:398-400` | 弹窗打开时滚轮仍会滚动背后的列表 | 弹窗非 None 时忽略滚轮 |
| P2-2 | `src/app.cpp:562-568` | 切到注册模式时焦点跳到最后一个“昵称”输入框 | 焦点固定回账号输入框 |
| P2-3 | `src/app.cpp:915-932` | 退出登录未清 toast/悬停/按下状态，旧提示会带登录页 | 一并清理 UI 交互状态 |
| P2-4 | `src/config.cpp:67-86` | 服务器地址协议保留大小写；播放器只认小写 `http://`/`https://`，大写会启动失败 | 协议统一小写，保留主机大小写与路径前缀 |
| P2-5 | `src/app.cpp:1256-1258,1278-1280` | “手动启动”弹窗现在含登录 JWT 与串流令牌，无任何提醒 | 增加“请勿截图或分享”的提示；日志侧无 token 输出（本目录没有日志代码） |

## 4. 真实接口记录（2026-12-13，18190 临时库）

| 场景 | HTTP | 结果摘要 |
|---|---|---|
| demo 登录 | 200 | `token` + `user.balanceCents=20000` |
| `/api/me` | 200 | `username=demo/nickname=演示玩家/balanceCents=20000` |
| `/api/games` | 200 | 8 条，分类 moba/fps/rpg/racing/sports/casual |
| 六档建会话 | 200 ×6 | `quality` 原样回显；`stream.wsUrl=ws://127.0.0.1:18443/ws`；`remainingSeconds=1800` |
| 心跳（running） | 200 | `status=running, shouldStop=false` |
| ticket（running） | 200 | 新 `token` + `wsUrl` |
| 停止 | 200 | `status=closed`；重复停止仍 200 幂等 |
| 心跳/ticket（closed） | 409 | `会话状态为 closed，无法…` |
| 会话列表 | 200 | 6 条，`sessionNo/status/quality/usedSeconds/billedCents/lastHeartbeatAt` 完整 |
| `/api/wallet` | 200 | 余额 + 最近流水 |
| 无 token / 伪造 token | 401 | `缺少 Authorization: Bearer <JWT>` / `令牌无效或已过期` |
| 普通用户访问他人会话 | 403 | `无权访问他人的会话` |
| 禁用账号登录 / 旧 token | 403 | `账号已被禁用` |
| 不存在游戏 | 404 | `游戏不存在` |
| 非法画质 | 400 | `不支持的画质档位 …` |
| 并发会话上限 | 409 | `每位用户同时最多 2 个未结算会话…` |
| 余额不足 | 409 | `余额不足：…本次还需 ¥3.00，当前余额 ¥1.00` |
| 节点全下线 | 409 | `没有可用节点：无在线且未满容量的节点，请稍后重试` |
| 注册密码 4 位 / 用户名 2 位 / 重名 | 400/400/409 | 与控制面规则一致，客户端已前置拦截 |

## 5. 仍存问题与风险

1. **未做 Windows 实机编译/运行**：仅桩头文件 + Fake 后端；MSVC `/W4`、SDK 版本、真实 WinHTTP 代理/证书、
   真实 D2D 在远程桌面/驱动切换下的表现仍需 Windows 真机验证。
2. **ticket 未接 UI**：只验证了接口契约；大厅仍无“重连”入口，播放器退出后只能重新建会话。
3. **心跳 JWT 暴露面**：`--control-token` 是本机命令行可见的 7 天用户 JWT；播放器契约要求如此。
   更安全的方案是会话级一次性心跳令牌或启动器本地代理，需跨组件改造；弹窗已加勿分享提示。
4. **钱包页**：复检后已补余额/流水/充值弹窗；演示充值关闭时隐藏入口。
5. **心跳依赖播放器**：播放器未启动、被杀或 JWT 过期时心跳停止，会话会在 90 秒后自动结算；
   这是控制面设计，不是启动器可单独修复的问题。
6. **输入体验**：无 IME 组字、选区、剪贴板、密码可见切换；滚动条不可拖拽；卡片/列表不可 Tab 聚焦。
7. **封面**：只做渐变 + 首字，不下载 `cover`。
8. **网络健壮性**：单次请求无自动重试/退避；断线后需用户点刷新；409/502 只做提示。
9. **配置安全**：`config.json` 明文存 JWT（文档已注明，后续可 DPAPI）。
10. **退出登录不结束会话**：`DoLogout` 只清本地登录态；已拉起的播放器继续用旧 JWT 心跳并计费，
    需要重新登录后手动结束，或关闭播放器等 90 秒自动结算。启动器未持有播放器句柄，无法自动收尾。
11. **公共游戏接口**：`/api/games` 本身不鉴权，客户端带 401 token 也能取到列表；这不是客户端缺陷，
    但意味着“登出后游戏库仍可读”，与服务端设计有关。
12. **超时覆盖**：35 秒覆盖常规节点分配（5s）+ agent 拉起（15s），若节点代理配置了更长的排队/拉起时间，
    仍可能客户端先超时；服务端 90 秒回收会兜底。

## 6. 构建与运行备注

```powershell
cmake -S cloudgame/client-win -B build-client -G "Visual Studio 17 2022" -A x64
cmake --build build-client --config Release
# 产物 build-client/Release/cg-client.exe，与 cg-player.exe 放同目录
```

- 默认服务器 `http://127.0.0.1:8090`，登录页可改；本次审计用 `18190` 临时配置。
- 播放器查找顺序：`config.json` 的 `playerPath` → 程序同目录 `cg-player.exe`；配置失效时回退并提示。
- 完整启动命令（含心跳参数）见 `cloudgame/client-win/README.md`。
