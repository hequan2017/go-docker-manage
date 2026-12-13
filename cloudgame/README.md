# 云游戏平台（Windows 底层 + 控制面 + 双端）

按云天畅想公开路线落地的 PC 云游戏工程：Windows 节点直跑实例 agent，
NVENC 全显卡编码，WebRTC 传输，控制面负责账号/游戏/会话/计费/管理。

```
Windows 登录端 / macOS 登录端 / Web 播放器
        │  REST :8090              │ WS :8443 + WebRTC
        ▼                         ▼
   control（Go+SQLite）        signaling（Go）
        │                         │ SDP/ICE
        └──────── 管理后台         └──── agent（Windows，NVENC）
```

## 目录

| 路径 | 说明 |
|---|---|
| `docs/README.md` | 文档索引与建议阅读顺序 |
| `protocol/wire.h` | 线格式（媒体包头、输入事件、消息名） |
| `docs/control-api.md` | 控制面 HTTP 契约 |
| `docs/protocol.md` | 信令 / 媒体 / 输入 / 指标契约 |
| `docs/vrtc-design.md` | vRTC：WebRTC + 全显卡 + 自适应 |
| `docs/cloudsky-reference.md` | 对标云天畅想的能力映射 |
| `docs/host-setup.md` | Windows 宿主机与多开路线 |
| `docs/bringup.md` | 单实例联调与验收 |
| `docs/architecture.md` | 总体架构与会话流程 |
| `docs/architecture.html` | 可交互架构图（Archify，hover 追踪 / 视图 / 导出） |
| `docs/architecture.png` | 架构图静态预览 |
| `control/` | 控制面（Go） |
| `host-windows/` | PowerShell 预检/调优/GPU-P/验收 |
| `agent/` | 实例 agent（C++17） |
| `player/` | Windows 播放端（C++17） |
| `client-win/` | Windows 登录端（C++17） |
| `client-mac/` | macOS 登录端（SwiftUI） |
| `web-player/` | Web 播放器（WebRTC） |
| `admin-web/` | 管理后台（Vue3） |
| `deploy/` | control/signaling/admin-web 的 Docker Compose 与 Dockerfile |
| `tools/latency-flash/` | 按键闪屏时延测试 |
| `../app/signaling/` | 信令服务（Go） |

## 快速启动（开发）

```bash
# 控制面（自动建库、种子 admin/admin123、demo/demo123）
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml
# 信令
cd app/signaling && go run . -f etc/signaling.yaml
# 管理后台
cd cloudgame/admin-web && npm install && npm run dev
```

浏览器打开 `http://127.0.0.1:5173`（后台）或 `http://127.0.0.1:8090/player/`（播放器调试页）。

容器化启动（control + signaling + 后台）：

```bash
cd cloudgame/deploy && docker compose up -d --build
# 后台 http://127.0.0.1:8181，控制面 http://127.0.0.1:8090
```

## 状态

- [x] 协议 v1、信令、控制面、管理后台、双端登录端、Web 播放器、Windows agent/player
- [x] 宿主机脚本、GPU-P/DDA、客户机软重置、镜像与部署任务、时延测试工具
- [x] node-agent：预热池、差分盘、软/硬重置、心跳（Go 交叉编译通过）
- [x] 控制面接入 node-agent（200 直接分配 / 202 排队轮询 / 释放）
- [x] 串流令牌统一到 pkg/streamtoken（control 与 signaling 共用）
- [x] 安全加固：密钥环境变量、演示充值开关、心跳对账、欠费停机、预授权/并发限制
- [ ] 每节点独立令牌（go-review P0-5 的最后一公里）
- [ ] Windows 上 libwebrtc/NVENC 实机联调（当前只做静态检查与 stub 语法验证）
- [ ] 零拷贝（D3D11→CUDA→NVENC）与 4K144 实机压测
- [ ] 镜像流水线（母盘制作/分发）与预热池水位接入后台

## 已知限制

- Windows C++ 代码需在 Windows + NVENC + libwebrtc 环境编译验证；开发机为 macOS。
- 控制面为单机 SQLite，生产需换 MySQL/PostgreSQL 并做多副本。
- 当前会话由管理员在后台取命令手动拉起 agent；启用 NodeAgent 后控制面会申请预热 VM，但 VM 内 agent 仍需登录任务拉起。
- 多开受 Windows 授权与 NVENC 并发会话数限制。