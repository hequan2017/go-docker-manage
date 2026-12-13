# PC Farm 管理 API（镜像 / 部署任务）

沿用控制面 `:8090` 的统一响应 `{code,msg,data}` 与 `Authorization: Bearer <JWT>`。
管理接口要求 `role=admin`；节点代理接口用 `X-Node-Token`。

## 1. 镜像

`image`：
```json
{
  "id": 1,
  "name": "win11-23h2-base",
  "kind": "system",            // system | game
  "version": "2026.12.1",
  "parentId": 0,                 // game 层填写父 system 镜像
  "path": "C:\\cg\\images\\win11-23h2-base\\system.vhdx",
  "sizeGb": 40,
  "status": "ready",            // building | ready | deprecated
  "notes": "驱动 552.22 + cg-agent 0.1",
  "createdAt": "2026-12-13T10:00:00+08:00"
}
```

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/admin/images?kind=&status= | 列表 |
| POST | /api/admin/images | 新建 `{name,kind,version,parentId,path,sizeGb,notes}` |
| PUT | /api/admin/images/{id} | 更新同上字段 |
| DELETE | /api/admin/images/{id} | 删除（有引用/任务时 409） |
| POST | /api/admin/images/{id}/status | `{status}`：building/ready/deprecated |

## 2. 部署任务

`deployTask`：
```json
{
  "id": 1,
  "nodeId": 2,
  "nodeName": "华东-1",
  "imageId": 3,
  "imageName": "win11-23h2-base",
  "action": "reinstall",        // reinstall | update | reset
  "status": "pending",          // pending | running | success | failed
  "progress": 0,                 // 0-100
  "message": "等待节点执行",
  "createdAt": "...",
  "startedAt": null,
  "finishedAt": null
}
```

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/admin/deploy-tasks?status=&nodeId=&limit= | 列表 |
| POST | /api/admin/deploy-tasks | `{nodeId,imageId,action}`，创建 pending 任务 |
| POST | /api/admin/deploy-tasks/{id}/retry | 失败任务重置为 pending |
| GET | /api/admin/deploy-tasks/{id} | 详情 |

约束：同一节点同时只允许 1 个未完成任务（409）；创建时校验节点与镜像存在。

## 3. 节点代理接口

节点代理（node-agent）轮询取任务、回报进度；`X-Node-Token` 必须等于配置 `NodeAgent.Token`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | /api/node-agent/tasks?nodeId= | 取该节点 pending 任务并置 running，返回 `{task}`；无任务返回 `{task:null}` |
| POST | /api/node-agent/tasks/{id}/result | `{status:success\|failed,progress,message}`，置终态 |

## 4. 配置

```yaml
NodeAgent:
  Token: dev-node-token
```

## 5. 与执行层的关系

- 本接口只负责“登记镜像 + 下发任务 + 记录进度”，真正重装由 node-agent 调用 host-windows 脚本执行。
- 任务执行顺序：reinstall = 关机 → 换母盘/重建差分盘 → 开机 → 回报；reset = 软重置。
- 镜像目录仍以 `C:\cg\images\<image>\system.vhdx` 为准（见 node-runtime.md）。
