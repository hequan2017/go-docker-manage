# 控制面 ↔ node-agent 整合契约

目标：控制面建会话后自动分配 VM 并在 VM 内拉起 agent；节点心跳可被控制面接收。

## 1. 节点心跳

`POST /api/admin/nodes/{nodeKey}/heartbeat`

- Header：`Authorization: Bearer <NodeAgent.Token>`（node-agent 现有实现即此格式）。
- nodeKey：控制面节点 ID（数字）或 `AgentKey`（node-agent 的 NodeID，如 `node-1`）。
- Body：`{"activeSessions":2,"capacity":8,"status":"online|degraded"}`。
- 控制面：常量时间校验 token；更新 `activeSessions/capacity/status/lastHeartbeatAt`；返回 `{node}`。
- 节点模型新增 `agentKey`（唯一，可空），管理端创建/更新节点可设置。

## 2. 在 VM 内拉起 agent

`POST {AgentURL}/api/vms/{vmName}/launch`

Body：
```json
{
  "sessionNo": "CG202612130001",
  "signalingUrl": "ws://10.0.0.5:8443/ws",
  "token": "<agent token>",
  "width": 1920, "height": 1080, "fps": 60, "bitrateKbps": 15000,
  "gameId": "3",
  "force": false
}
```

- node-agent 通过 PowerShell Direct 在 guest 内启动 `C:\cg\agent\cg-agent.exe`，参数：
  `--signaling <url> --session <sessionNo> --token <token> --width ... --height ... --fps ... --bitrate ...`。
- 幂等：同一 VM、同一 sessionNo 已在运行则直接返回 `{ok:true,already:true}`；`force=true` 时先杀旧进程再起。
- 成功返回 `{ok:true,vmName,sessionNo,pid}`；guest 凭据缺失/启动失败返回 4xx/5xx 与中文原因。
- 配置新增：`AgentExe`（默认 `C:\cg\agent\cg-agent.exe`）、`LaunchTimeoutSeconds`（默认 15）。

## 3. 控制面调用时机

- `NodeAgent.Enabled=true` 且 `LaunchAgent=true`（默认 true）时：
  - 分配返回 200：拿 session.AgentToken + 档位参数调 launch；失败 → 会话 failed、释放 VM、节点并发减一、返回 502。
  - 分配返回 202：轮询到 VM ready/allocated 后先 launch，成功再置 running；失败按上面回滚。
- 未启用 NodeAgent 或 LaunchAgent=false：保持现状（管理端手动取命令）。
- 心跳失败不影响会话。

## 4. 验收

1. node-agent 心跳 10s 一次，控制面节点 `lastHeartbeatAt` 持续更新。
2. 建会话（Enabled=true）→ node-agent 分配 VM → guest 内出现 cg-agent.exe（参数正确）→ 会话 running。
3. launch 失败时：会话 failed、VM 释放、节点 activeSessions 归零、HTTP 502。
4. 同一 sessionNo 重复 launch 不产生第二个进程（unless force）。
