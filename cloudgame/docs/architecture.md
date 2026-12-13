# 云游戏平台总体架构

面向 PC 游戏云化：Windows 节点跑实例 agent，用户通过 Windows/macOS/Web 客户端登录、选游戏、
创建会话，控制面调度节点并签发令牌，信令服务撮合 agent 与播放端，媒体走 WebRTC。

```mermaid
flowchart LR
  subgraph clients[用户端]
    win[Windows 登录端]
    mac[macOS 登录端]
    web[Web 播放器]
  end

  subgraph control[控制面]
    api[control :8090<br/>账号/游戏/会话/计费/管理 API]
    db[(SQLite)]
    admin[管理后台 Vue3]
  end

  subgraph realtime[实时面]
    sig[signaling :8443<br/>WS 房间/令牌/SDP 中继]
    agent[Windows 实例 agent<br/>DXGI→NVENC→WebRTC]
    player[播放端<br/>WebRTC→解码→渲染]
  end

  admin --> api
  win --> api
  mac --> api
  api --> db
  win --> sig
  mac --> sig
  web --> sig
  agent --> sig
  sig -. SDP/ICE .-> agent
  sig -. SDP/ICE .-> player
  agent == WebRTC 媒体 ==> player
```

## 组件与端口

| 组件 | 技术 | 端口 | 职责 |
|---|---|---|---|
| control | Go + SQLite | 8090 | 账号、游戏库、节点、会话、计费、镜像/部署任务、管理 API、托管 web-player |
| node-agent | Go（Windows） | 8091 | VM 池、差分盘、软/硬重置、镜像/任务执行（规划） |
| signaling | Go + WebSocket | 8443 | 房间、令牌校验、SDP/ICE 中继、心跳 |
| 实例 agent | C++17 / Windows | UDP 随机 | 采集、NVENC、WASAPI、输入注入、WebRTC 推流 |
| Windows 播放端 | C++17 / D3D11 | — | 登录端拉起，收流解码渲染 |
| Windows 登录端 | C++17 / Win32 | — | 登录、大厅、启动会话、拉起播放器 |
| macOS 登录端 | SwiftUI + WKWebView | — | 登录、大厅、内嵌 Web 播放器 |
| Web 播放器 | HTML/JS WebRTC | — | 浏览器/内嵌播放、输入上行 |
| 管理后台 | Vue3 + Element Plus | 5173 | 总览、游戏、节点、会话、用户、计费 |

## 会话建立流程

1. 客户端登录 control，拿 JWT，拉游戏列表。
2. 客户端 `POST /api/sessions`：control 选节点、算价、校验余额、建会话（启用 NodeAgent 时向 node-agent 申请预热 VM）、
   用共享密钥签发 agent/player 两枚令牌，返回 `wsUrl + playerToken`。
3. 节点侧 agent 用 agent 令牌连 signaling（当前由管理员在后台取启动命令手动拉起，
   下一步由节点服务自动拉起）。
4. 播放端用 player 令牌连 signaling；signaling 撮合房间，转发 offer/answer/ice。
5. WebRTC 建连，媒体直连（同机房/边缘）；客户端每 10s 心跳，control 按分钟扣费。
6. 结束：客户端 stop 或心跳超时，control 结算、置 closed，agent 释放会话。

## 数据与计费

- 金额单位分；游戏定价 `pricePerMinuteCents`，按画质乘系数（720p 1.0 / 1080p 1.2 / 2k60 1.6 / 2k144 2.2 / 4k144 3.0）。
- 预授权 30 分钟费用，不冻结余额；心跳逐分钟扣款；停止按向上取整分钟结算。
- 余额不足 → `arrears`，客户端收到 `shouldStop` 后结束；90 秒无心跳自动结算。

## 开发运行顺序

```bash
# 1. 控制面（自动建库 + 种子）
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml
# 2. 信令
cd app/signaling && go run . -f etc/signaling.yaml
# 3. 管理后台
cd cloudgame/admin-web && npm install && npm run dev
# 4. Windows 节点：node-agent（:8091）+ 登录端/播放器/agent（见各自 README）
```

## 与 6 步计划的对应

| 计划 | 落点 |
|---|---|
| 第 1 步 宿主机底座 | `host-windows/`、`docs/host-setup.md` |
| 第 2 步 单实例串流 | `agent/`、`player/`、`app/signaling/`、`web-player/` |
| 第 3 步 测量与弱网 | `tools/latency-flash/`、`host-windows/netem/`、stats 字段 |
| 第 4 步 节点与镜像 | 待做（GPU-P 模板已有） |
| 第 5 步 调度与会话接口 | `control/` 已含基础调度/会话 API |
| 第 6 步 业务 MVP | `control/` + `admin-web/` + 两端客户端 |