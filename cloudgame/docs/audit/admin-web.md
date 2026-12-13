# 管理后台（admin-web）全功能复检报告

- 复检日期：2026-12-13
- 范围：`cloudgame/admin-web/**`（Vue3 + Vite + Element Plus + Pinia + vue-router + axios）
- 约束：只改 admin-web 及本报告；未改后端；未破坏 HTTP/WS 契约；未新增单测；中文注释。
- 结论：**8 个页面 + 登录页全部跑通**；发现并修复 7 类问题（定价边界、统计失败兜底、节点默认端口、心跳对账展示、会话轮询泄漏、列表加载失败无提示、自动刷新失败无提示）。`npm run build` 通过；11 个 headless Chrome 场景脚本共 **156 项断言全部通过**。

## 1. 环境与方法

| 项目 | 取值 |
|---|---|
| 控制面 | `cloudgame/control` 源码编译为 `/tmp/audit-admin/control`，监听 `127.0.0.1:18091` |
| 数据库 | 临时 SQLite `/tmp/audit-admin/control.db`，每轮复检前删除重建（不触碰仓库 `data/control.db`） |
| 前端 | `vite --config vite.audit.config.mjs`，监听 `127.0.0.1:15173`，`/api` 代理到 18091 |
| 浏览器 | `/Applications/Google Chrome.app` headless，Node 内置 WebSocket 直连 CDP（无 puppeteer/playwright） |
| 节点池/心跳 | 本地 mock node-agent `127.0.0.1:19100`，按 `docs/node-runtime.md` 返回 `{code,msg,data}` 与 pool/items 结构 |
| 临时文件 | `vite.audit.config.mjs` 与全部脚本、截图均在 `/tmp/audit-admin`，提交前已删除仓库内临时配置 |

未使用 `8090/8443`；未启动 signaling；未修改控制面代码。

复检脚本（`/tmp/audit-admin/*.mjs`，非仓库文件）：

| 脚本 | 覆盖 | 断言数 |
|---|---|---|
| `01-login.mjs` | 登录空校验、错误密码、非管理员拒绝、管理员跳转 | 5 |
| `02-pages.mjs` | 8 个页面桌面/移动端渲染、内容断言、控制台、401/403 | 28 |
| `03-games.mjs` | 游戏搜索/筛选、新建/编辑/上下架/删除、重名、单价边界 | 14 |
| `04-nodes.mjs` | 节点增删改、健康检查、心跳、自报对账、节点池成功/502 | 17 |
| `05-images.mjs` | 镜像创建/编辑/状态流转/父盘校验/引用删除 409 | 15 |
| `06-deploy.mjs` | 部署创建/冲突/不匹配/筛选/详情/领取/失败/重试 | 16 |
| `07-sessions-users.mjs` | 会话创建/筛选/命令/强杀/计费、用户调账/禁用/启用/自我保护 | 22 |
| `08-states.mjs` | 空数据、接口 500、stats 单失败、401 跳转 | 19 |
| `09-responsive.mjs` | 行内加载失败、离开页面停止轮询、移动端弹窗/菜单/抽屉 | 6 |
| `10-extras.mjs` | 趋势双口径、计费/用户筛选、镜像弃用恢复、自动刷新失败、七页行内提示 | 13 |
| `11-network.mjs` | 网络不可达时的统一提示与行内告警 | 1 |

## 2. 功能清单与结论

| 页面 | 功能 | 验证方式 | 结论 |
|---|---|---|---|
| 登录 `/login` | 管理员登录、空校验、错误密码、非 admin 拒绝、`redirect` 回跳 | 真实接口 + 表单操作 | 通过 |
| 总览 `/dashboard` | 6 张 KPI、近 7 日会话/收入趋势（双口径）、最近 5 条会话、部分失败告警 | 真实会话/扣费 + 网络拦截 | 通过 |
| 游戏 `/games` | 列表、关键字/分类筛选、新建、编辑、上下架、删除、重名冲突、单价边界 | 真实写接口 | 通过 |
| 节点 `/nodes` | 列表、新建、编辑、删除、TCP 健康检查、最后心跳、负载、节点池抽屉 | 真实接口 + mock node-agent + 真实心跳 | 通过 |
| 镜像 `/images` | 列表、类型/状态筛选、系统/游戏镜像创建、父盘校验、编辑、就绪/弃用流转、删除引用校验 | 真实写接口 | 通过 |
| 部署 `/deploy` | 列表、状态/节点筛选、新建任务、详情、5 秒自动刷新、节点代理领取/失败回报、失败重试 | 真实接口 + node-agent 任务协议 | 通过 |
| 会话 `/sessions` | 列表、2/5 秒自动刷新、状态/关键字筛选、agent 启动命令、强制结束、终态操作禁用 | 真实会话全生命周期 | 通过 |
| 用户 `/users` | 列表、搜索、禁用/启用、调账（元输入分提交）、当前账号保护、自我降级 403 | 真实写接口 | 通过 |
| 计费 `/billing` | 扣费流水、关键字搜索、50/100/200 条、合计与扣费后余额 | 真实扣费流水 | 通过 |

## 3. 复检矩阵

| 维度 | 覆盖情况 |
|---|---|
| 空数据 | 7 个列表接口返回 `[]`（浏览器层模拟）后，各页显示 `#empty` 文案；总览 KPI 显示 0/¥0.00 且趋势空态正常 |
| 加载失败 | 所有 `/api/admin/*` 返回 500：各页保留骨架 + 行内 `LoadErrorAlert` + toast；总览显示“部分数据加载失败” |
| 表单校验 | 登录、游戏、节点（端口/agentUrl/AgentKey）、镜像（父盘）、用户调账、部署任务均有必填/边界/格式校验 |
| 创建/编辑/删除 | 游戏、节点、镜像、部署任务、用户调账、会话强杀均走真实接口并校验列表回写 |
| 状态切换 | 游戏上下架、镜像 `building→ready→deprecated→ready`、用户禁用/启用、部署任务失败重试 |
| 分页/筛选 | 筛选与关键字均在前端过滤；计费条数切换实际请求 `limit=50/100/200`；控制面无 `page` 参数（见遗留问题） |
| 401/403 | 未登录跳 `/login?redirect=...`；令牌失效刷新触发 401 跳转；普通用户 token 被守卫清空并踢回登录；管理员自我降级返回 403 |
| 移动端 | 390×844 下 8 页无页面级横向溢出；弹窗 359px、节点池抽屉 374px；菜单抽屉可打开/跳转/自动收起 |
| 控制台错误 | 所有场景无未捕获异常；仅有预期的 4xx/5xx 静态资源网络日志（浏览器自动记录） |

## 4. 修复点

### 4.1 游戏单价边界与控制面不一致（P1）

- 文件：`cloudgame/admin-web/src/views/Games.vue:52-66`、`:421-427`
- 问题：前端允许 0–1000 元/分钟，控制面 `priceLimitCents=10000`（¥100/分钟）且要求 `price > 0`。填 0 或 >100 元时前端通过、后端 400，用户看到“单价需在 1-10000 分/分钟之间”却不知道界面错了。
- 修复：新增 `PRICE_MAX_YUAN=100`；`el-input-number` 改为 `min=0.01 / max=100`，输入框下方提示“0.01–100 元/分钟”；校验器拒绝 ≤0、<1 分、>100 元。
- 验证：输入 200 自动收敛为 `100.00`；输入 0 收敛为 `0.01`；正常 0.06 元创建成功并在列表显示 `¥0.06`。

### 4.2 总览 stats 单独失败时 KPI 显示 0（P1）

- 文件：`cloudgame/admin-web/src/views/Dashboard.vue:17`、`:62`、`:210-215`
- 问题：`load()` 用 `Promise.allSettled`，stats 失败但 sessions/orders 成功时 `hasLoaded=true`，6 张 KPI 全部以 0/¥0.00 渲染，看起来像“真的没有业务”，与告警“部分数据加载失败”矛盾。
- 修复：新增 `statsOk`，仅 stats 成功时 KPI 用真实值；失败时显示 `—`，保留告警与趋势/最近会话。
- 验证：拦截 stats 为 500 后 KPI 全部为 `—`，页面其余区域正常。

### 4.3 新建节点默认 agent 端口错误（P2）

- 文件：`cloudgame/admin-web/src/views/Nodes.vue:33-34`、`:186`
- 问题：默认 `agentPort=9443`，而 node-agent 实际默认监听 `8091`（`cloudgame/node-agent/etc/node-agent.yaml`）。新建节点后直接点健康检查必然 TCP 连接失败。
- 修复：默认值与编辑兜底均改为 `8091`，并加注释说明来源。
- 验证：新建节点默认 8091；改为 mock agent 端口 19100 后健康检查返回“TCP 连接成功”。

### 4.4 节点心跳自报并发未展示（P2）

- 文件：`cloudgame/admin-web/src/views/Nodes.vue:150-156`、`:512-515`
- 问题：控制面心跳只更新 `reportedActiveSessions`（权威 `activeSessions` 不被覆盖），但节点表只显示 `activeSessions`。节点实际已分配 VM 时后台仍显示 `0 / N 路`，无法对账，容易误判节点空闲。
- 修复：新增 `reportedHint(row)`，两者不一致时在负载列显示“自报 N 路”（带 `title` 说明），不改变控制面权威值。
- 验证：模拟心跳 `{activeSessions:2,capacity:5,status:degraded}` 后行显示 `0 / 5 路`、`自报 2 路`、状态“降级”、最后心跳“刚刚”。

### 4.5 会话页卸载后轮询继续（P1，资源泄漏）

- 文件：`cloudgame/admin-web/src/views/Sessions.vue:29`、`:128-137`、`:286-290`
- 问题：`scheduleRefresh()` 的 `setTimeout` 回调在 `await load()` 后无条件再次 `scheduleRefresh()`。若请求进行中用户离开页面，`onBeforeUnmount` 清掉的只是旧 timer，回调结束后会重新挂一个新 timer，造成后台永久轮询。
- 修复：新增 `disposed` 标志；`scheduleRefresh`/`handleVisibility`/定时回调重新调度前均检查；卸载时置位。
- 验证：进入会话页产生 2 次请求，切到用户页再等 7 秒，请求数不再增加（before=2/after=2）。

### 4.6 列表加载失败只剩空表（P2）

- 文件：新增 `cloudgame/admin-web/src/components/LoadErrorAlert.vue:1-25`；接入 `Games.vue:308`、`Nodes.vue:466`、`Images.vue:280`、`Deploy.vue:330`、`Sessions.vue:307`、`Users.vue:163`、`Billing.vue:101`
- 问题：7 个列表页的 `catch` 只依赖 axios 的一次性 toast（3 秒消失），随后页面显示“暂无数据”，与控制面故障无法区分；部署页首屏失败甚至只有 toast。
- 修复：统一组件 + 各页 `loadError`，非静默加载失败时在表格上方保留“XXX加载失败：原因”的行内告警，成功后清除。
- 验证：7 页全部 500 时 7/7 行内告警命中；恢复后告警消失。

### 4.7 会话自动刷新失败无提示（P2）

- 文件：`cloudgame/admin-web/src/views/Sessions.vue:20`、`:115-120`、`:333`
- 问题：自动刷新使用 `silent:true`，失败被完全吞掉，页面数据停止更新但“自动刷新 5s”提示仍在，用户会误以为数据是新的。
- 修复：新增 `refreshFailed`，静默失败时在工具栏显示“自动刷新失败，控制面可能不可用”，成功自动清除；不弹 toast、不覆盖已有列表。
- 验证：拦截 sessions 接口 500 后 5 秒内出现该提示，行内加载失败告警不出现；已有数据保留。

### 4.8 其他小修

- `cloudgame/admin-web/README.md`：补齐镜像/部署页面、目录结构、节点池/对账/自动刷新/加载失败设计、契约第 8–10 条、复检记录与遗留风险（原文档只写了 6 个页面）。
- 节点“已过期”判断与心跳时间展示保持原逻辑；健康检查会写 `lastHeartbeatAt`，已在 README 契约第 8 条说明“最后心跳”包含探测时间。
- `cloudgame/admin-web/src/api/index.js`：网络不可达提示原为“请确认控制面（:8090）已启动”，写死端口；改为“请确认控制面服务已启动且地址可达”，适配 18091/容器内 8090 等不同部署。

## 5. 验证命令与结果

```bash
# 构建（仓库内，必须通过）
cd cloudgame/admin-web && npm run build
# 结果：✓ 1715 modules transformed，exit 0

# 临时控制面（18091 + /tmp SQLite）
go build -o /tmp/audit-admin/control ./cloudgame/control
/tmp/audit-admin/control -f /tmp/audit-admin/control.yaml

# 前端（15173，代理到 18091）
cd cloudgame/admin-web && npx vite --config vite.audit.config.mjs

# 浏览器场景（/tmp/audit-admin）
node 01-login.mjs && node 02-pages.mjs && node 03-games.mjs && node 04-nodes.mjs
node 05-images.mjs && node 06-deploy.mjs && node 07-sessions-users.mjs
node 08-states.mjs && node 09-responsive.mjs && node 10-extras.mjs && node 11-network.mjs
```

关键结果：

- `01-login`：5/5；空表单提示、错误密码“用户名或密码错误”、demo 账号“仅限管理员账号登录”、admin 跳 `/dashboard`。
- `02-pages`：28/28；8 页桌面 + 移动端渲染，`document.documentElement.scrollWidth == innerWidth`，0 未捕获异常。
- `03-games`：14/14；8 条种子 → 搜索 1 条、分类筛选 2 条、创建/编辑/上下架/删除、重名 409、单价收敛。
- `04-nodes`：17/17；健康检查成功、池汇总 `就绪 2 / 已分配 1 / 上限 8 / 池内 VM 3`、VM 明细 3 台、502 中文原因、心跳回写。
- `05-images`：15/15；父盘校验、`构建中→就绪`、被引用删除 409、删除游戏盘后可删系统盘。
- `06-deploy`：16/16；创建/同节点冲突 409/动作不匹配 409、失败回报后 5 秒内显示失败与“失败重试”、重试回到等待中、最终成功。
- `07-sessions-users`：22/22；demo 建会话 → 列表 → 启动命令含 `cg-agent.exe`/令牌/过期时间 → 心跳 → 强杀结算 ¥0.06 → 计费流水 → 调账/禁用/启用/自我保护 403。
- `08-states`：19/19；7 页空数据、7 页 500、stats 单失败 KPI 全 `—`、401 跳转。
- `09-responsive`：6/6；行内错误、离开页面停止轮询、移动端弹窗 359px、菜单抽屉、节点池抽屉 374px。
- `10-extras`：13/13；趋势双口径、计费/用户筛选、镜像弃用/恢复、部署与会话自动刷新失败提示、7 页行内告警。
- `11-network`：1/1；请求直接断网时提示“网络连接失败，请确认控制面服务已启动且地址可达”，游戏页同时保留行内告警。

## 6. 仍存问题与风险

| 级别 | 问题 | 说明/建议 |
|---|---|---|
| P2 | 没有服务端分页 | 控制面只提供 `limit`（上限 200），前端一次拉全量后本地筛选。数据量超过 200 条时会话/游戏/镜像/用户/部署列表不完整；建议控制面补 `page/pageSize` 或游标分页。 |
| P2 | 节点池抽屉不自动刷新 | 当前手动“刷新池状态”；多次排障时需反复点击，可加 10–15 秒轮询或 SSE。 |
| P2 | 移动端表格依赖横向滚动 | 390px 下只显示首列 + 固定操作列，其余列需在表格内横向滑动；未做卡片式移动布局。 |
| P3 | 硬编码端口文案 | 登录页“control :8090 · signaling :8443”、布局底部“控制面 :8090”、总览副标题仍写 8090；实际地址由代理/部署决定，建议后续改为中性文案或读取运行时配置。 |
| P3 | 健康探测污染“最后心跳” | 控制面 `/health` 同时写 `status` 与 `lastHeartbeatAt`，探测失败也会显示“刚刚”；已在本报告与 README 说明，后端如区分 `lastProbedAt` 可彻底解决。 |
| P3 | 计费“流水号”实为 `#id` | `/api/admin/orders` 没有 orderNo，页面显示 `#2`；可改列名为“流水 ID”。 |
| P3 | 容量/动作兼容性依赖后端 409 | 节点容量小于当前并发、reinstall+game 镜像等组合由控制面返回中文 409，前端只弹 toast；可在选择时提前禁用，但当前信息已足够。 |
| P3 | 会话/部署 2–5 秒轮询 | 无 WebSocket/SSE；页面隐藏时暂停、离开即停止，已控制开销。 |
| P3 | 趋势图数据来源受 200 条限制 | 近 7 日聚合使用最近 200 条会话/流水，极端高并发日可能少算；控制面补按日趋势字段后可移除本地聚合。 |
| 未验证 | Safari/Firefox | 本次仅 headless Chrome；Element Plus 与 CSS 未见兼容性写法问题。 |
| 未验证 | 真实 Windows node-agent | 节点池成功路径用 mock 覆盖；真实 Hyper-V/GPU-P 返回结构应一致但未实机验证。 |
| 未验证 | signaling/WebRTC 媒体链路 | 不在 admin-web 范围。 |

## 7. 变更文件

| 文件 | 变更 |
|---|---|
| `src/components/LoadErrorAlert.vue` | 新增，列表加载失败统一行内提示 |
| `src/views/Games.vue` | 单价边界与控制面一致；加载失败行内提示 |
| `src/views/Dashboard.vue` | stats 单独失败时 KPI 显示 `—` |
| `src/views/Nodes.vue` | 默认端口 8091；自报并发对账展示；加载失败行内提示 |
| `src/views/Images.vue` | 加载失败行内提示 |
| `src/views/Deploy.vue` | 首屏加载失败行内提示（保留已有自动刷新失败提示） |
| `src/views/Sessions.vue` | 修复卸载后轮询泄漏；自动刷新失败提示；加载失败行内提示 |
| `src/views/Users.vue` | 加载失败行内提示 |
| `src/views/Billing.vue` | 加载失败行内提示 |
| `src/api/index.js` | 网络不可达提示去掉写死的 :8090 |
| `README.md` | 补齐页面/设计/契约/复检记录与遗留风险 |

未改：`src/router.js`、`src/store/auth.js`、`src/utils/*`、`src/layout/AdminLayout.vue`、`vite.config.js`、控制面与 signaling。
