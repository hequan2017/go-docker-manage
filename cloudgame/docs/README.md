# 文档索引

## 建议阅读顺序

1. [总体架构](architecture.md) → [架构图](architecture.html)（可交互）/ [PNG](architecture.png)
2. [Windows 宿主机](host-setup.md) → [节点运行时（预热池/差分盘）](node-runtime.md)
3. [串流协议](protocol.md) → [vRTC 设计](vrtc-design.md) → [对标云天](cloudsky-reference.md)
4. [控制面 API](control-api.md) → [PC Farm API](pc-farm-api.md) → [控制面与节点整合](integration.md)
5. [联调手册](bringup.md) → [PC Farm 与镜像](pc-farm.md)
6. [生产化上线](production.md)（域名/TLS/wss/TURN）

## 全量列表

| 文档 | 内容 |
|---|---|
| [architecture.md](architecture.md) | 组件、端口、会话建立流程、与 6 步计划的对应 |
| [architecture.html](architecture.html) | 可交互架构图（Archify，hover 追踪/视图/导出） |
| [bringup.md](bringup.md) | 从控制面建会话到 agent/player 出画面的联调步骤与排查 |
| [cloudsky-reference.md](cloudsky-reference.md) | 云天畅想公开路线拆解、Windows 映射、差距与补齐顺序 |
| [control-api.md](control-api.md) | 控制面 REST 契约：账号、游戏、会话、计费、管理、镜像/部署 |
| [cpp-review.md](cpp-review.md) | agent/player 跨端一致性审查（P0/P1 与实机验证清单） |
| [go-review.md](go-review.md) | control/signaling/node-agent 安全与一致性审查 |
| [host-setup.md](host-setup.md) | Windows 宿主机准备、GPU-P/DDA、4K144 档位、网络调优 |
| [integration.md](integration.md) | 节点心跳、VM 分配/拉起、分配超时兜底释放的接口契约 |
| [node-runtime.md](node-runtime.md) | 三层磁盘、池状态机、软/硬重置、预热补池、租约回收 |
| [pc-farm.md](pc-farm.md) | 镜像分层、重装 vs 回滚、快速启动、管理面能力 |
| [pc-farm-api.md](pc-farm-api.md) | 镜像登记、部署任务、节点代理领取/回报接口 |
| [production.md](production.md) | 域名与证书、443 TLS 终止、wss 客户端改造、TURN 带宽与防火墙 |
| [ci.md](ci.md) | CI 四个 job 覆盖范围、Windows 构建边界与本地复现 |
| [security.md](security.md) | 密钥注入、演示开关、网络边界、上线检查清单 |
| [audit/README.md](audit/README.md) | 八个组件的全功能复检报告索引 |
| [protocol.md](protocol.md) | 信令消息、令牌、UDP 媒体封装、输入事件、统计字段 |
| [vrtc-design.md](vrtc-design.md) | WebRTC 传输、全显卡链路、自适应、时延预算 |

## 代码目录

| 目录 | 说明 |
|---|---|
| `control/` | 控制面（Go + SQLite）：账号/游戏/会话/计费/镜像/部署 |
| `agent/` | Windows 实例 agent（C++17）：DXGI + NVENC + WASAPI + WebRTC |
| `player/` | Windows 播放端（C++17）：WebRTC + D3D11 + Raw Input |
| `node-agent/` | Windows 节点代理（Go）：VM 池、差分盘、软/硬重置、launch |
| `host-windows/` | PowerShell：预检、调优、GPU-P/DDA、验收 |
| `guest/` | 客户机脚本：软重置、agent 安装、黄金镜像准备 |
| `client-win/` `client-mac/` | 两端登录端 |
| `web-player/` | Web 播放器（WebRTC） |
| `admin-web/` | 管理后台（Vue3） |
| `deploy/` | control/signaling/admin-web 容器化 |
| `tools/` | 时延测试、e2e 冒烟 |
| `../app/signaling/` | 信令服务（Go） |
