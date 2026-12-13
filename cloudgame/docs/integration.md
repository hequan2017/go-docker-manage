# 控制面 ↔ node-agent 整合契约

目标：控制面建会话后自动分配 VM 并在 VM 内拉起 agent；节点心跳可被控制面接收。

## 0. 节点身份与令牌（每节点独立）

控制面节点表保存 `agent_token_hash`（令牌的 SHA-256 hex，64 字符），**不保存明文**。管理端约定：

- 创建/更新节点可传 write-only 的 `agentToken`：非空即设置/重置；省略或空字符串表示不修改。
- 清除令牌传 `clearAgentToken: true`；与 `agentToken` 非空同时传返回 400（避免歧义）。
- 同一令牌不能配置给多个节点；重复时返回 409，保证令牌能唯一映射到节点。
- 节点视图只额外返回 `hasAgentToken`，任何接口都不返回明文或哈希。

控制面按令牌哈希定位节点，并把节点身份注入后续处理：

- `/api/node-agent/**`：`X-Node-Token` 命中节点后注入身份。领取任务**忽略 query 的 `nodeId`**，只返回令牌对应节点的任务；回报结果要求 `task.nodeId == 令牌节点`，否则 403。
- `POST /api/admin/nodes/{nodeKey}/heartbeat`：`Authorization: Bearer <节点令牌>` 命中节点后，路径 `nodeKey` 必须是该节点的数字主键、`agentKey` 或 `name`，否则 403。

兼容：节点未配置独立令牌时，仍可用全局 `NodeAgent.Token`（`CG_NODE_TOKEN`）兜底，但启动与每次回退请求都会打 `[安全警告]`；全局令牌**不能**操作已配置独立令牌的节点。生产环境要求每个节点都配置独立令牌。

注意区分两枚令牌：节点令牌用于 node-agent 心跳/领取任务（控制面只存哈希）；控制面主动调用 node-agent 管理接口仍使用全局 `NodeAgent.Token`，对应 node-agent 的 `APIToken`。两者不要混用。

## 1. 节点心跳

`POST /api/admin/nodes/{nodeKey}/heartbeat`

- Header：`Authorization: Bearer <该节点的独立令牌>`（node-agent 配置里的 `Token`；node-agent 现有实现即此格式）。
- nodeKey：控制面节点 ID（数字）或 `AgentKey`（node-agent 的 NodeID，如 `node-1`）。
- Body：`{"activeSessions":2,"capacity":8,"status":"online|degraded"}`。
- 控制面：先按令牌哈希定位节点；路径 nodeKey 必须属于该节点，否则 403；更新 `capacity/status/lastHeartbeatAt/reportedActiveSessions`；返回 `{node}`（含 `hasAgentToken`）。
- 节点模型：`agentKey`（唯一，可空）用于定位；`agentTokenHash` 只存哈希。管理端创建/更新节点可设置。
- 未配置独立令牌的节点可回退全局 `NodeAgent.Token`（仅开发）；已配置独立令牌的节点拒绝全局令牌。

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

## 3. 按会话兜底释放（分配超时 / 5xx）

`POST {AgentURL}/api/vms/release-by-session`

控制面调用 `POST /api/vms` 时，如果网络超时、连接中断或节点返回 5xx，响应里没有 `vmName`；
但 node-agent 可能已经完成了分配并把 VM 置为 `allocated`。此时控制面只能凭 `sessionNo` 回收，
否则该 VM 会停在 `allocated` 无人释放（节点池容量泄漏）。

Body：

```json
{"sessionId":"CG202612130001","reset":true}
```

- `sessionId` 必填，与控制面分配时传给 `POST /api/vms` 的 `sessionId` 相同（即 `session.SessionNo`）。
- `reset` 可选，默认 `true`：软重置回池；`false` 丢弃会话盘并销毁重建。
- 节点按 `VM.SessionID` 查找实例，复用与 `POST /api/vms/{name}/release` 相同的释放语义：
  `allocated → soft_reset/hard_reset/destroy`、`creating → cancel_create`（202）、`resetting → reset_in_progress`（202）。
- 幂等：找不到绑定该会话的 VM 返回 **404**（已释放或从未分配）；实例处于 `ready` 但仍保留该
  `sessionId` 时返回 `200 {action:"noop",released:false}`（正常释放完成会清空绑定，重复调用即 404）；
  重复调用不会触发第二次重置。
- 成功返回 `{sessionId,vmName,vm,action,accepted,released,elapsedMs,pool}`；`accepted=true` 时 HTTP 202，
  表示释放已转后台（软重置失败转硬重置、`reset=false` 销毁等）。

控制面的兜底策略（best effort，固定 3 秒超时，失败只记日志、不影响建会话失败处理）：

| 失败场景 | 兜底动作 |
|---|---|
| 分配请求网络错误 / 超时 / 5xx / 响应无法解析 | 用 `sessionNo` 调 `release-by-session` |
| 202 轮询等待就绪超时 | 除按 `vmName` 释放外，再用 `sessionNo` 调一次 |
| launch 失败且会话没有记录 `vmName` | 用 `sessionNo` 调 `release-by-session` |
| 节点明确 4xx 拒绝（池满/池未配置） | 不调用（节点未产生已分配实例） |

`POST /api/vms/{name}/release` 路径保持不变；两条路径可能同时触发，节点侧幂等，重复释放安全。

## 4. 控制面调用时机

- `NodeAgent.Enabled=true` 且 `LaunchAgent=true`（默认 true）时：
  - 分配返回 200：拿 session.AgentToken + 档位参数调 launch；失败 → 会话 failed、释放 VM、节点并发减一、返回 502。
  - 分配返回 202：轮询到 VM ready/allocated 后先 launch，成功再置 running；失败按上面回滚。
- 未启用 NodeAgent 或 LaunchAgent=false：保持现状（管理端手动取命令）。
- 心跳失败不影响会话。

## 5. 验收

1. node-agent 心跳 10s 一次，控制面节点 `lastHeartbeatAt` 持续更新。
2. 建会话（Enabled=true）→ node-agent 分配 VM → guest 内出现 cg-agent.exe（参数正确）→ 会话 running。
3. launch 失败时：会话 failed、VM 释放、节点 activeSessions 归零、HTTP 502。
4. 同一 sessionNo 重复 launch 不产生第二个进程（unless force）。
5. 模拟分配请求超时（例如节点延迟响应）后，控制面日志出现按会话兜底释放，节点 `/api/vms`
   不再残留该会话的 `allocated` 实例，池恢复 `ready`。
