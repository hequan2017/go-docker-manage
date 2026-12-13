# CLAUDE.md

## Project

GPU 容器云平台：go-zero gRPC 微服务 + Nacos + Docker Engine SDK，前端为 Vue3 用户工作台与管理后台。普通用户注册后购买 GPU 套餐、按小时租用 GPU 容器；管理员管理用户、节点、GPU 套餐、订单、容器与镜像。

Docker Engine 通过官方 Docker SDK 访问；开发默认指向 `mock-dockerd`（支持 CPU/内存/GPU DeviceRequests 字段）。切换真实 GPU 节点只需改节点的 Docker API 地址，不需要改代码。

代码注释与用户提示使用中文。仓库使用**单一根 `go.mod`**（`github.com/hequan2017/go-docker-manage`），不是 go.work。

已完成：5 个 gRPC 服务、gateway、mock-dockerd、Vue3 双端、Compose 部署、API 文档、计费与权限测试。

## Commands

```bash
go build ./...
go test ./...
go test ./app/order/rpc/internal/logic -v     # 计费/订单单测
go test ./mock-dockerd -run TestCreateGPUContainer -v
go vet ./...
~/go/bin/staticcheck ./...                     # macOS 本地已安装

# 运行单个服务(配置默认 -f 相对路径,需在服务目录执行)
cd app/order/rpc && go run . -f etc/order.yaml
cd app/gateway  && go run . -f etc/gateway.yaml
go run ./mock-dockerd -addr :2375 -data state.json

# 前端
cd web && npm install && npm run dev
cd web && npm run build
```

重新生成 protobuf（protoc 在 `.tools/bin/`，gitignored；插件在 `~/go/bin`）：

```bash
PATH="$HOME/go/bin:$PATH" .tools/bin/protoc -I app/<svc>/rpc -I .tools/include \
  --go_out=. --go_opt=module=github.com/hequan2017/go-docker-manage \
  --go-grpc_out=. --go-grpc_opt=module=github.com/hequan2017/go-docker-manage \
  app/<svc>/rpc/<svc>.proto
```

## Architecture

```
web(Vue3) -> gateway :8888 (REST + JWT + RBAC)
  -> user-rpc :9000      SQLite user.db  账号/角色/用户管理；启动确保 admin 存在
  -> node-rpc :9001      SQLite node.db  节点 CRUD/GPU 型号数量/_ping 健康检查
  -> container-rpc :9002 无状态，查 node 后调用 Docker SDK（CPU/内存/GPU/日志/stats）
  -> image-rpc :9003     无状态，查 node 后调用 Docker SDK
  -> order-rpc :9004     SQLite order.db GPU 套餐/钱包/订单/计费

container-rpc / image-rpc -> node-rpc GetNode -> Docker SDK -> mock-dockerd 或真实 dockerd
```

完整图见 `docs/architecture.svg`，接口契约见 `docs/API.md`。

### Nacos optional pattern

每个服务 `main.go` 的固定启动顺序：

1. `conf.MustLoad` 本地 `etc/<svc>.yaml`；
2. `c.Nacos.OverrideFromEnv()`（容器环境变量注入）；
3. `nacosx.MustLoadRemote(c.Nacos, c.Name, &c)` 覆盖远程 dataId；
4. `zrpc.MustNewServer` 后 `nacosx.MustRegister` 并 defer 注销。

`Nacos.Host == ""` 时全部 Nacos 功能关闭，服务按 `Endpoints` 直连。上游客户端统一用 `pkg/zrpcx.NewClient(upstream, nacosCfg)`。gateway 新增下游时需同步：

- `app/gateway/internal/config/config.go` 的 `Upstreams`
- `app/gateway/internal/svc/servicecontext.go`
- `app/gateway/etc/gateway.yaml`
- `deploy/nacos-init/configs/gateway.yaml`

### Authentication / RBAC

- user-rpc 启动时 `ensureBootstrapAdmin`：admin 不存在则创建；已存在只提升 `role=admin`、`status=active`，**不覆盖密码**。配置在 `BootstrapAdmin`。
- 登录 JWT claims 包含 `uid/username/nickname/role/status`。gateway `roleFromCtx` 读角色；`requireAdmin` 包裹全部 `/api/admin/**`（handler 层）。
- 旧令牌没有 role 时按 user 处理，管理员升级后需重新登录。
- 用户被禁用后，已有 JWT 在过期前仍可访问普通接口；`/api/user/info` 会拒绝。生产可加网关侧状态校验。
- 管理端禁止修改自己的角色/状态（避免误锁后台），且 user-rpc 禁止降级/禁用最后一个可用管理员。

### Order / billing invariants（重要）

- 金额全部用 **分**（int64），不要引入浮点金额。
- 下单：事务内 `UPDATE gpu_plans SET stock=stock-1 WHERE stock>0` + 钱包扣预扣 1 小时 + 创建 `provisioning` 订单 + 流水；失败全部回滚。
- gateway 编排顺序：order-rpc `CreateOrder` → container-rpc 创建并启动容器 → order-rpc `MarkOrderRunning`。任何容器步骤失败必须 `FailOrder`（退款+还库存）并清理容器。
- 停止只累计 `used_seconds`，不结算；启动继续累计。释放时 `ceil(used/3600)`，最低 1 小时，多退少补；补扣余额不足默认拒绝释放（409），管理员 force 可少扣。
- 释放顺序：order-rpc 先结算并关闭订单，再删除容器；删除失败只记录 warning，避免钱已退而订单未关。
- 订单保存套餐快照，改价/删套餐不影响历史订单。
- 订单归属校验在 order-rpc（`user_id`），gateway 把用户订单的日志/监控代理到容器服务前也必须先 `GetOrder`。

### Docker access / GPU

- `pkg/dockerx.New(addr)` 按地址缓存 SDK client，自动协商 API 版本。
- container/image 通过 `nodeclient.Docker(ctx, nodeCli, nodeId)` 查节点并建 client。
- `CreateContainerReq` 扩展了 `cpu_cores`、`memory_mb`、`gpu_count`、`gpu_type`、`runtime`、`labels`；GPU 使用 `container.DeviceRequests`，默认 runtime `nvidia` 并补 `NVIDIA_VISIBLE_DEVICES` / `NVIDIA_DRIVER_CAPABILITIES`。
- 真实 GPU 节点需要 NVIDIA Driver + nvidia-container-toolkit，Docker 配置 `nvidia` runtime。
- 错误统一 `dockerx.ToStatus`；用 `errdefs.IsNotFound/IsConflict/...` 分类，不要匹配字符串。
- `ImagePull` 即使拉取失败也可能返回 HTTP 200，必须检查流内 `{"error": ...}`。
- mock-dockerd 的 `createBody` 直接解码 HostConfig 顶层字段（Docker SDK 的 `Resources` 是内嵌结构，JSON 是扁平的），包含 `NanoCpus`、`Memory`、`DeviceRequests`、`Runtime`。

### Gateway

- 路由手写在 `app/gateway/internal/handler/handlers.go`（用户/公开）和 `handlers_admin.go`（后台），不是 `.api` 生成。
- 用户接口：`/api/user/*`、`/api/plans*`、`/api/wallet*`、`/api/orders*`。
- 管理接口：`/api/admin/{dashboard,monitor,users,plans,orders,nodes,containers,images}`。旧的 `/api/nodes` 用户路由已移除，避免普通用户直接操作 Docker。
- 响应统一 `{code,msg,data}`；`errorx.CodeForbidden` → 403，gRPC `PermissionDenied` → 403。
- `DashboardLogic` 并发聚合节点容器/镜像，并调用 user-rpc/order-rpc 获取用户数、订单、收入；单节点失败只标该节点 error。
- `MonitorLogic` + container-rpc `NodeStats`：一次聚合节点 Docker Info、全部运行容器 stats（CPU 按宿主核数归一化）、镜像数；order-rpc `OrderMonitor` 按节点提供 GPU 分配；gateway 生成告警。前端 `/admin/monitor` 每 15 秒自动刷新。

### Persistence

- user-rpc / node-rpc / order-rpc 各自持有私有 SQLite（GORM + `glebarez/sqlite`，纯 Go，无 CGO）。
- AutoMigrate 在各自 `svc.NewServiceContext` 中执行。
- 用户密码 bcrypt；管理员种子在同一个 context 中创建。
- 订单/钱包更新使用 GORM 事务；库存使用条件 UPDATE 防止超卖。

### Frontend (`web/`)

- Vue3 `<script setup>` + Element Plus + Pinia + vue-router；无额外 UI 依赖。
- 角色菜单：普通用户 `/market`、`/instances`、`/wallet`；管理员 `/admin/*`（含 `/admin/monitor` 监控中心）。路由守卫禁止普通用户进入后台。
- 金额展示用 `cents/100`，保留两位。登录响应 `user.role` 决定默认页。
- API 封装在 `web/src/api/index.js`，接口契约 docs/API.md。

### Deployment

- `deploy/docker-compose.yml`：Nacos + nacos-init + mock-dockerd + 5 rpc + gateway + web(:8180)；order-rpc 有独立 `order-data` volume。
- `deploy/Dockerfile.svc` 通用多阶段构建；`SVC` 参数选择服务。
- `scripts/deploy.sh` rsync + compose；`scripts/bootstrap-api.sh` 幂等创建管理员、demo 用户、mock 节点、两个 GPU 套餐。
- 本地跑 bootstrap 必须覆盖 `NODE_HOST=127.0.0.1 NODE_DOCKER_URL=tcp://127.0.0.1:2375`，否则节点地址是 Compose 主机名。

### Tests

- order-rpc：真实 SQLite 临时库，覆盖预扣、停止/启动、跨小时结算、退款、库存回滚、最后管理员保护、OrderMonitor 聚合。
- gateway monitor 测试：fake 节点/容器 stats/镜像/订单，校验 GPU 分配率、CPU 加权与告警生成。
- gateway dashboard 测试使用 fake gRPC clients，必须提供 UserRpc/OrderRpc，否则 nil panic。
- mock-dockerd 的 `server_test.go` 用真实 Docker SDK 打 httptest；新增 Docker 字段时补兼容性测试。
- user/node 测试用临时 SQLite，并在 `t.Cleanup` 关闭 `DB.DB()`（Windows 文件锁）。

### Gotchas

- go-zero JWT 用 `jwt.WithJSONNumber()`，数字 claim 是 `json.Number`。
- go-zero `httpx.Parse` 要求非 optional 字段存在；前端请求必须带 `Content-Type: application/json`。
- `go build ./mock-dockerd` 在仓库根目录会与同名目录冲突，用 `go build -o /tmp/mock-dockerd ./mock-dockerd`。
- mock-dockerd 新建容器会写启动日志；seed 镜像数量在测试里硬编码，新增 seed 时同步改 `TestImageLifecycle`。