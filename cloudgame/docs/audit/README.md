# 组件复检报告索引

八个组件逐一做了功能复检：真实进程/真实接口优先，C++ 用桩头文件做语法与逻辑检查；每个报告含功能清单、验证方式、修复点（文件:行）与剩余风险。

| 组件 | 报告 | 结论摘要 |
|---|---|---|
| 控制面 | [control.md](control.md) | 全部接口跑通；修复 5 处（JSON 404、删节点残留任务、TOCTOU、任务终态文案、跨分钟流水备注）；e2e 11 项通过 |
| signaling | [signaling.md](signaling.md) | 140 项断言；修复环境变量注入无法启动、优雅退出 4003；0 data race |
| node-agent | [node-agent.md](node-agent.md) | 14 项功能、9 个修复（重置超时基准、重复释放误重置、冷启动释放、Close 取消、launch gate 泄漏等）；race×3 通过 |
| 管理后台 | [admin-web.md](admin-web.md) | 9 页、156 项断言；修复单价上限、stats 失败占位、节点默认端口、卸载轮询、统一错误条等 |
| Windows 登录端 | [client-win.md](client-win.md) | 修复 P0 心跳参数缺失、建会话 10s 超时；六档画质、错误映射、UI 148 项冒烟 |
| macOS 登录端 | [client-mac.md](client-mac.md) | 修复 P0 数字 id 当 sessionNo 导致 4004；swift build + 真实 signaling 通过 |
| Web 播放器 | [web-player.md](web-player.md) | DataChannel 提前到 answer 前、连续 offer 接管、失焦释放输入、1MiB SDP 实测 |
| 实例 agent | [agent.md](agent.md) | 6 个编译级/逻辑问题（std::min、RTCError 可变参、source 未 live、重入房不重发 offer、码率不生效、stats 恒 0）；**音频 sink 未接（P0）** |
| 播放端 | [player.md](player.md) | H264 answer 能力、ICE 代际、软解回退、输入重复/除零、控制面心跳；**新增 --control/--control-token/--session-id** |

## 复检后仍需处理

- **WebRTC 音频**：agent 的 AudioTrackSink 未注册，PCM 未进入 WebRTC；需自定义 AudioDeviceModule 或虚拟声卡方案。
- **Windows 实编**：libwebrtc M120 头文件/链接、NVENC/DXGI/WASAPI 需真机确认。
- **节点身份**：节点令牌仍全局共享。
- **部署执行**：node-agent 尚未轮询并执行部署任务。
- **列表分页**：控制面仅 limit，无 page/pageSize。
