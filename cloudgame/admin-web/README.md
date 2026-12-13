# 云游戏管理后台（admin-web）

云游戏平台的运营后台，对接控制面 `cloudgame/control`（默认 `http://127.0.0.1:8090`），
覆盖总览、游戏库、节点（含节点池）、镜像、部署任务、会话、用户与计费流水。

技术栈：Vue 3 `<script setup>` + Vite 6 + Element Plus 2 + Pinia + vue-router + axios。
不额外引入图表库，近 7 日趋势用纯 CSS 柱状图实现。

## 快速开始

```bash
cd cloudgame/admin-web
npm install --registry=https://registry.npmmirror.com
npm run dev      # http://127.0.0.1:5173，/api 由 Vite 代理到 http://127.0.0.1:8090
npm run build    # 生产构建，产物在 dist/
```

启动前先在仓库根目录拉起控制面：

```bash
go run ./cloudgame/control -f cloudgame/control/etc/control.yaml
```

开发种子管理员账号为 `admin / admin123`（控制面 `BootstrapAdmin` 首次启动时创建）。
如果 5173 被 `web/` 用户工作台占用，Vite 会自动顺延到 5174，以终端输出地址为准。

## 目录结构

```
admin-web/
├── index.html
├── vite.config.js          # 端口 5173 + /api -> 127.0.0.1:8090 代理
├── package.json
└── src/
    ├── main.js             # 挂载 Pinia / Router / Element Plus（中文语言包）
    ├── App.vue
    ├── router.js           # 路由表 + 管理员路由守卫
    ├── api/index.js        # axios 封装：Bearer token、解包 {code,msg,data}、401 跳登录
    ├── store/auth.js       # 登录态（token + user），只接受 admin 登录
    ├── layout/AdminLayout.vue   # 左侧菜单 + 顶部用户信息 + 退出
    ├── components/
    │   ├── AppIcon.vue     # 内联 SVG 图标，避免额外图标库依赖
    │   ├── LoadErrorAlert.vue  # 列表加载失败的统一行内提示
    │   ├── PageHeader.vue
    │   ├── StatusTag.vue
    │   └── TrendChart.vue  # CSS 柱状图
    ├── utils/
    │   ├── format.js       # 分转元、时间格式化、时长、状态映射
    │   └── data.js         # 列表/统计字段的兼容取值
    ├── styles/index.css
    └── views/
        ├── Login.vue       # 独立登录页
        ├── Dashboard.vue   # 统计卡片 + 近 7 日柱状图 + 最近会话
        ├── Games.vue       # 游戏增删改、上下架
        ├── Nodes.vue       # 节点增删改、健康检查、节点池抽屉
        ├── Images.vue      # PC Farm 镜像登记、状态流转
        ├── Deploy.vue      # 部署任务下发、进度跟踪、失败重试
        ├── Sessions.vue    # 状态筛选、强制结束、agent 启动命令
        ├── Users.vue       # 列表、禁用/启用、调账
        └── Billing.vue     # 计费流水
```

## 页面能力

| 路由 | 页面 | 主要操作 |
|---|---|---|
| `/login` | 登录 | 管理员账号登录；非 admin 账号被拒绝 |
| `/dashboard` | 总览 | 6 张统计卡片、近 7 日会话/收入柱状图（可切换口径）、最近 5 条会话 |
| `/games` | 游戏管理 | 搜索/分类筛选、新建、编辑、上架/下架、删除 |
| `/nodes` | 节点管理 | 新建/编辑/删除、TCP 健康检查（结果弹窗保留原始 JSON）、节点池抽屉（VM 汇总/分组/明细，手动刷新） |
| `/images` | 镜像管理 | 系统/游戏镜像登记、类型与状态筛选、编辑、就绪/弃用状态流转、删除（引用校验） |
| `/deploy` | 部署任务 | 新建重装/更新/重置任务、状态与节点筛选、5 秒自动刷新、详情抽屉、失败重试 |
| `/sessions` | 会话管理 | 状态筛选、关键字搜索、强制结束、查看/复制 agent 启动命令 |
| `/users` | 用户管理 | 搜索、禁用/启用、钱包调账（元输入，分提交） |
| `/billing` | 计费流水 | 最近 50/100/200 条、关键字搜索、本页扣费合计与扣费后余额 |

## 接口约定

- 所有请求走 `baseURL = /api`，开发环境由 Vite 代理到 `http://127.0.0.1:8090`。
- 响应统一 `{ code, msg, data }`：`code === 0` 时返回 `data`，否则抛出业务错误并统一 `ElMessage` 提示。
- 请求头自动带 `Authorization: Bearer <token>`；HTTP 401 清空本地登录态并跳转 `/login?redirect=...`。
- 金额全部以**分**（int64）传输：页面展示用 `money(cents)` 转成 `¥xx.xx`，表单输入按元、提交前 `toCents()` 四舍五入。
- 时间统一用 `formatDateTime()` 展示为 `YYYY-MM-DD HH:mm`，解析失败时回退原始字符串。

## 关键设计

- **登录态**：`store/auth.js` 保存 token 与 user；`login()` 内再次校验 `user.role === 'admin'`，
  防止普通用户拿到 token 后闯入后台。
- **路由守卫**：无 token 重定向登录并带 `redirect`；有 token 但无用户信息时先调 `/api/me`；
  非 admin 直接清空登录态并提示“该后台仅限管理员访问”。
- **统一解包与错误**：业务错误在响应拦截器集中提示，登录接口用 `silent` 关闭全局提示，由页面展示。
- **空状态与 loading**：所有表格用 `v-loading`，并配置 `#empty` 空状态；总览首次加载前卡片显示 `—`。
- **加载失败**：首屏/手动刷新失败时，表格上方保留行内错误提示（`LoadErrorAlert`），不会只剩一个空表；
  会话与部署的自动轮询失败只显示轻量提示，不覆盖已有列表；总览的 stats 接口单独失败时 KPI 显示 `—` 而不是 0。
- **字段容错**：`utils/data.js` 的候选键取值兼容列表包体（数组或 `items/list/records`）与统计字段，
  后端字段微调时页面不会整页空白；关键字段已按控制面实际返回核对。
- **上下架/编辑按全量回写**：控制面使用 `PUT` 更新，前端提交完整业务字段，
  避免后端按整体覆盖时丢失未展示字段。
- **节点池与对账**：节点行展示控制面权威的 `activeSessions`；心跳上报的 `reportedActiveSessions`
  只用于对账，与权威值不一致时在负载列显示“自报 N 路”，避免误判节点空闲。
- **自动刷新**：会话页无创建中会话时 5 秒、存在 `creating` 时 2 秒刷新；部署页 5 秒刷新，
  离开页面即停止，避免后台持续请求。

## 与后端契约的对齐（已按控制面源码与实际响应核对）

1. `game.status` 为 `online` / `offline`；后端同时兼容 `on/off/active/inactive`，读取侧保留兼容映射。
2. `game.tags` 后端是 `stringList`，同时接受 `["moba","竞技"]` 与 `"moba,竞技"`；
   新建提交逗号分隔字符串，编辑时按列表返回的数组回写，两种写法均已验证通过。
3. `sessionView` 实际返回 `username`、`gameName`、`nodeName` 等字段，会话表直接展示，缺失时才回退 `#id`。
4. `GET /api/admin/sessions/{id}/agent-command` 返回
   `{ sessionNo, wsUrl, token, command, width, height, fps, bitrateKbps, expiresAt }`；
   弹窗展示命令与信令地址/令牌/过期时间并支持复制，同时兼容纯字符串返回作为兜底。
5. `/api/admin/orders` 只返回 `type=consume` 的会话扣费流水，字段为
   `id/userId/username/sessionId/sessionNo/amountCents/balanceAfterCents/remark/createdAt`，
   因此计费流水页不提供类型筛选，改为展示扣费金额与扣费后余额。
6. `/api/admin/stats` 返回
   `onlineSessions/todaySessions/todayRevenueCents/userCount/nodeCount/onlineNodes/gameCount/avgDurationSeconds`；
   没有按日趋势字段，近 7 日图由当前会话与最近 200 条流水在本地按本地日期聚合。
7. 会话列表接口默认 `limit=50`（上限 200），前端显式传 200，保证状态统计覆盖更多记录。
8. `/api/admin/nodes` 返回 `activeSessions`（控制面权威）与 `reportedActiveSessions`（心跳自报），
   页面分别展示；健康检查会同时写 `status` 与 `lastHeartbeatAt`，因此“最后心跳”列也包含探测时间。
9. `/api/admin/nodes/{id}/pool` 返回 `{pool, items, total}`，pool 为 node-agent 的 `GET /api/pool` 数据，
   items 为 `GET /api/vms` 明细；未配置 agentUrl 或上游失败统一 502，抽屉内展示中文原因。
10. 游戏单价控制面上限为 `priceLimitCents=10000`（¥100/分钟）且必须大于 0，
    前端输入框按 0.01–100 元收敛并在校验器里兜底。

## 验证

见本文件末尾的“验证记录”一节（安装与构建命令、结果、未验证项）。

## TODO

- 列表分页：控制面目前只提供 `limit`（上限 200），当前一次拉取后在客户端筛选；数据量上来后建议补 `page/pageSize`。
- 游戏封面文件上传：目前只支持填图片 URL，后续可接对象存储。
- 角色调整：用户管理目前只做禁用/启用与调账，刻意不做角色提升，避免误锁后台。
- 节点池自动刷新：抽屉内目前为手动刷新，后续可按需加轮询或 SSE。

## 验证记录

本地环境：macOS，Node `v25.6.1`，npm `11.9.0`，Vite `6.4.6`，headless Chrome（CDP 驱动）。

| 项目 | 命令 | 结果 |
|---|---|---|
| 依赖安装 | `npm install --registry=https://registry.npmmirror.com --no-audit --no-fund` | 成功 |
| 生产构建 | `npm run build` | 成功，exit 0，1715 个模块 |
| 浏览器全量复检 | `npm run dev`（临时端口 15173）+ headless Chrome | 11 个场景脚本、156 项断言全部通过；桌面 1440×900 与移动端 390×844，无未捕获异常 |
| 真实控制面联调 | `cloudgame/control` + 隔离的临时 SQLite（临时端口 18091） | 登录、读写接口、节点池、部署任务、会话计费、401/403 全部通过 |

复检覆盖：

- 登录：空表单校验、错误密码、非管理员拒绝、管理员跳转；401 跳登录并带 `redirect`，403 踢回登录页；
- 总览：6 张 KPI、趋势图会话/收入双口径、最近会话；列表接口部分失败时的告警与 KPI 兜底；
- 游戏：搜索/分类筛选、新建/编辑/上下架/删除、重名冲突、单价 0.01–100 元边界；
- 节点：新建/编辑/删除、TCP 健康检查、心跳回写、`reportedActiveSessions` 对账展示、节点池抽屉成功/502 两种路径；
- 镜像：系统/游戏镜像创建（父盘校验）、编辑、就绪/弃用状态流转、被引用删除 409；
- 部署：新建/冲突/动作与镜像不匹配、筛选、详情、节点代理领取与失败回报、失败重试、自动刷新失败提示；
- 会话：创建、自动刷新、状态/关键字筛选、agent 启动命令、强制结束、终态操作禁用；
- 用户：调账、禁用/启用、当前账号保护、自我降级 403；
- 计费：扣费流水、关键字搜索、50/100/200 条切换；
- 空数据、接口 500、网络不可达、移动端宽度、菜单抽屉、移动端弹窗/抽屉宽度。

完整的逐页功能清单、验证命令、修复点与遗留风险见 `cloudgame/docs/audit/admin-web.md`。

未验证：

- Safari / Firefox 下的表现（本次仅 headless Chrome）；
- 200 条以上记录的滚动性能与服务端分页（控制面暂未提供分页参数）；
- 真实 Windows node-agent 的节点池成功路径（本次用本地 mock node-agent 覆盖 `/api/pool` 与 `/api/vms`）；
- signaling / WebRTC 媒体链路（不在本管理后台范围内）。
