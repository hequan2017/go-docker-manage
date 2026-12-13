# 联调手册（控制面 → 信令 → agent/player）

本文按“控制面建会话 + 管理端取 agent 命令”的真实链路走，不依赖手工造 token。

## 0. 端口

| 组件 | 端口 | 说明 |
|---|---|---|
| control | TCP 8090 | REST、管理 API、/player/ 静态页 |
| signaling | TCP 8443 | WS /ws、/api/token、/healthz |
| node-agent | TCP 8091 | VM 池（Windows 节点） |
| agent/player | UDP | WebRTC 媒体（局域网 host candidate） |

## 1. 启动控制面

~~~bash
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml
curl http://127.0.0.1:8090/api/health
~~~

首次启动自动建库并写入种子：admin/admin123、demo/demo123（¥200）、3 节点、8 游戏、2 镜像。

## 2. 启动信令

~~~bash
go run ./app/signaling -f app/signaling/etc/signaling.yaml
curl http://127.0.0.1:8443/healthz
~~~

两边 `Auth.Secret` 必须一致（默认 `dev-stream-secret`），控制面用同一密钥本地签发令牌。

## 3. 建会话（demo 用户）

~~~bash
TOKEN=$(curl -s -X POST http://127.0.0.1:8090/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"demo","password":"demo123"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')

curl -s -X POST http://127.0.0.1:8090/api/sessions \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"gameId":1,"quality":"1080p60"}'
~~~

返回 `session.sessionNo` 与 `stream.token`（播放令牌）、`stream.wsUrl`。

## 4. 启动 agent（Windows 游戏会话内）

管理员登录后取启动命令：

~~~bash
ATOKEN=$(curl -s -X POST http://127.0.0.1:8090/api/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')

curl -s http://127.0.0.1:8090/api/admin/sessions/<id>/agent-command \
  -H "Authorization: Bearer $ATOKEN"
~~~

复制返回的 `command`，在 Windows 上执行（需 NVENC、无边框窗口）。

## 5. 播放

- 原生播放端：`cg-player.exe --signaling <wsUrl> --session <sessionNo> --token <playerToken>`
- 浏览器/Mac：打开 `http://<control>:8090/player/?ws=<wsUrl>&token=<playerToken>&session=<sessionNo>`
- 控制面启用 NodeAgent 后，建会话会自动向 node-agent 申请预热 VM（默认关闭）。

## 6. 验收

- [ ] 建会话后 status=running（或 creating 后转 running）
- [ ] agent 日志出现“已设置远端 answer”、ICE connected
- [ ] 画面 1080p60，F1 叠层 RTT/解码耗时正常
- [ ] 键鼠/滚轮有效，F9 释放鼠标、F11 全屏
- [ ] 停止会话后 status=closed，计费按分钟结算
- [ ] 关闭 agent 后 player 提示断线并可重连

## 7. 黑屏/花屏排查

| 现象 | 排查 |
|---|---|
| 一直等待云端实例 | agent 是否启动、是否连上同一 sessionId |
| offer 后无画面 | agent 是否收到 answer/ice；ICE 是否 connected |
| 花屏后恢复 | 丢包触发 request-keyframe，检查 1s 节流 |
| 键鼠无效 | agent 与游戏权限不一致；反作弊拦截 SendInput |
| 独占全屏黑屏 | 改无边框窗口（Desktop Duplication 限制） |

## 8. UDP 回退（调试）

`--transport udp` 时不走 WebRTC：agent 用 `/api/token` 取令牌、player 发 `client-ready`，
媒体按 16 字节包头分片。仅用于对比测试，正式链路是 WebRTC。

## 9. 时延粗测

`cloudgame/tools/latency-flash` 全屏按 F 闪白，240fps 手机拍屏数帧；每档 20 次取 P50/P95。
