# 单实例联调手册（第 2 步验收）

目标：一台 Windows 机器上，agent 采集当前桌面 → NVENC 编码 → UDP 发出；
另一台 Windows 机器（或同机）player 收流解码渲染；signaling 只做房间与信令。

## 0. 拓扑与端口

| 组件 | 端口 | 说明 |
|---|---|---|
| signaling | TCP 8443 | WS `/ws`、HTTP `/api/token`、`/healthz` |
| agent | UDP 随机端口 | 通过 `stream-info.udpPort` 告知 player |
| player | UDP 随机端口 | 通过 `client-ready` 告知 agent |

同一台机器联调也可以，但建议两台：采集端接显示器/假负载，播放端另接键鼠。

## 1. 启动 signaling

```bash
cd app/signaling
go run . -f etc/signaling.yaml
curl http://127.0.0.1:8443/healthz
```

## 2. 签发两个令牌

```bash
curl -s -X POST http://127.0.0.1:8443/api/token \
  -H 'X-Control-Key: dev-control-key' -H 'Content-Type: application/json' \
  -d '{"sessionId":"s1","role":"agent","ttlSeconds":1800}'
curl -s -X POST http://127.0.0.1:8443/api/token \
  -H 'X-Control-Key: dev-control-key' -H 'Content-Type: application/json' \
  -d '{"sessionId":"s1","role":"player","ttlSeconds":1800}'
```

## 3. 启动 agent（游戏用户会话内）

```powershell
.\cg-agent.exe --signaling ws://<signaling-ip>:8443/ws --session s1 --token <agent-token> `
  --width 1920 --height 1080 --fps 60 --bitrate 15000
```

agent 会打印：WS 已连接 → 等待 player → 采集/编码启动。

## 4. 启动 player

```powershell
.\cg-player.exe --signaling ws://<signaling-ip>:8443/ws --session s1 --token <player-token> --fullscreen
```

player 绑定 UDP 后发 `client-ready`，agent 开始发流，窗口出现画面。

## 5. 验收清单

- [ ] 画面 1080p60，窗口标题显示 FPS 与码率
- [ ] F1 叠层：RTT < 20ms（局域网）、解码 < 8ms、丢包 0
- [ ] 键鼠/滚轮操作延迟主观可接受，无粘键
- [ ] F11 全屏、F9 鼠标捕获切换正常
- [ ] 连续 30 分钟不崩、不花屏
- [ ] 关闭 agent，player 显示断线并重连；重启 agent 后恢复

## 6. 黑屏/花屏排查

| 现象 | 排查 |
|---|---|
| player 一直“等待流” | agent 是否收到 client-ready；防火墙是否放行 UDP |
| 有连接无画面 | agent 日志 nvenc 打开失败？DXGI 采集 ACCESS_LOST？ |
| 花屏后恢复 | 丢包导致，检查 request-keyframe 是否触发 |
| 画面卡住但 FPS 正常 | 解码输出格式不匹配（NV12/YUV420P） |
| 键鼠无效 | 游戏以管理员运行而 agent 不是；反作弊拦截 SendInput |
| 独占全屏黑屏 | 改为无边框窗口（Desktop Duplication 限制） |

## 7. 时延粗测（第 3 步前）

拍摄法：agent 侧运行一个按键闪屏的小程序；player 侧用 240fps 手机慢动作拍“按键→画面变化”，
数帧数 ÷ 240 得端到端时延。先在 1080p60/15Mbps 下记录基线。

## 8. 下一步

- 把 UDP 段替换为 libwebrtc（拥塞控制、NACK/FEC、抖动缓冲）。
- 接会话服务：令牌由 session-rpc 签发，agent 由会话管理器拉起。
- 多开：GPU-P 两台 VM + 两个 agent，验证 GPU 编码并发与隔离。
