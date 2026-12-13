# go-docker-manage · GPU 容器云

[![CI](https://github.com/hequan2017/go-docker-manage/actions/workflows/ci.yml/badge.svg)](https://github.com/hequan2017/go-docker-manage/actions/workflows/ci.yml)

基于 **go-zero 微服务 + Nacos + Docker Engine SDK** 的 GPU 容器创建与管理平台。面向两类角色：

- **普通用户**：注册登录，浏览 GPU 套餐，按小时租用 GPU 容器，启动/停止/查看日志与监控，钱包充值与流水。
- **管理员**：用户与角色管理、GPU 套餐（SKU）上架/定价/库存、节点与 GPU 资源、全部订单、容器与镜像运维、收入总览。

前端为 **Vue3 + Vite + Element Plus**，在同一个应用内提供用户工作台与管理后台。Docker Engine 通过官方 SDK 直连；本地开发默认对接仓库自带的 `mock-dockerd`，把节点地址换成真实 `dockerd` 即可上线，业务代码无需修改。

> 定位：可运行、可演示、可二次开发的开源 GPU 容器云底座。支付为演示用模拟充值，生产环境请接入真实支付与实名/风控。

## 功能一览

| 模块 | 能力 |
|---|---|
| 账号与权限 | 注册 / 登录 / JWT / 修改密码；`user` 与 `admin` 两种角色；管理员启动时自动创建 |
| GPU 市场 | GPU 型号、卡数、CPU、内存、镜像、按小时价格、库存、所属节点；库存原子扣减 |
| GPU 实例 | 创建即启动容器（NVIDIA DeviceRequests + nvidia runtime）、启动/停止/释放、日志、CPU/内存/网络监控 |
| 计费钱包 | 预扣 1 小时、按秒累计、释放时向上取整按小时多退少补；充值、流水、管理员调账 |
| 管理后台 | 用户管理、节点与 GPU 资源、套餐 CRUD/上下架、订单筛选与强制释放、容器/镜像运维、收入指标 |
| 监控中心 | 节点 CPU/内存/网络/PID 实时采样、GPU 配额分配率、容器与实例状态、自动刷新与告警 |
| 基础设施 | go-zero gRPC、Nacos 注册/配置、SQLite 私有库、Docker Compose、Nginx 前端 |

## 架构

![架构图](docs/architecture.svg)

```mermaid
flowchart TB
    browser([浏览器])

    web["web :8180<br/>Vue3 + Element Plus<br/>用户工作台 + 管理后台"]
    gateway["gateway :8888<br/>go-zero REST + JWT + RBAC"]

    nacos[("Nacos :8848<br/>注册中心 + 配置中心")]

    subgraph rpc [gRPC 微服务]
        user["user-rpc :9000<br/>账号 / 角色 / 管理"]
        node["node-rpc :9001<br/>节点 / GPU 资源 / 健康检查"]
        container["container-rpc :9002<br/>容器生命周期"]
        image["image-rpc :9003<br/>镜像列表 / 拉取 / 删除"]
        order["order-rpc :9004<br/>套餐 / 钱包 / 订单计费"]
    end

    userdb[("user.db")]
    nodedb[("node.db")]
    orderdb[("order.db")]

    subgraph engine [Docker Engine API]
        mock["mock-dockerd :2375<br/>开发模拟器"]
        real["真实 dockerd + NVIDIA<br/>tcp://host:2375"]
    end

    browser --> web --> gateway
    gateway -->|gRPC| user
    gateway -->|gRPC| node
    gateway -->|gRPC| container
    gateway -->|gRPC| image
    gateway -->|gRPC| order

    user --- userdb
    node --- nodedb
    order --- orderdb

    container -->|查节点 Docker 地址| node
    image --> node
    container -->|Docker SDK| mock
    image --> mock
    mock -.->|改节点地址即可切换| real
    node -->|/_ping| mock

    user -.-> nacos
    node -.-> nacos
    container -.-> nacos
    image -.-> nacos
    order -.-> nacos
    gateway -.-> nacos
```

### 下单与计费链路

```mermaid
sequenceDiagram
    participant U as 用户
    participant G as gateway
    participant O as order-rpc
    participant C as container-rpc
    participant N as node-rpc
    participant D as dockerd

    U->>G: POST /api/orders {planId, name}
    G->>O: CreateOrder（校验库存/余额，预扣 1 小时）
    O-->>G: order(provisioning)
    G->>C: CreateContainer(cpu/mem/gpu/labels)
    C->>N: GetNode(nodeId)
    N-->>C: dockerApiUrl
    C->>D: ContainerCreate + ContainerStart
    D-->>C: containerId
    C-->>G: containerId
    G->>O: MarkOrderRunning
    O-->>G: order(running)
    G-->>U: 实例运行中

    U->>G: DELETE /api/orders/:id
    G->>O: DeleteOrder（按使用秒数结算，多退少补）
    O-->>G: closed + refund/extra
    G->>D: 删除容器
```

## 目录结构

```
app/
  user/rpc/        用户与角色服务（SQLite + bcrypt，启动自动确保管理员）
  node/rpc/        节点服务（Docker 地址、GPU 型号/数量、/_ping 健康检查）
  container/rpc/   容器服务（CPU/内存/GPU DeviceRequests/日志/stats）
  image/rpc/       镜像服务
  order/rpc/       GPU 套餐、钱包、订单与计费（SQLite）
  gateway/         REST API、JWT、RBAC、下单编排
pkg/
  nacosx/          go-zero 与 Nacos 适配
  dockerx/         Docker SDK 客户端
  errorx/          统一错误码
  zrpcx/           zrpc 客户端构造
mock-dockerd/      Docker Engine API 模拟器（支持 GPU/CPU/内存字段）
web/               Vue3 用户工作台 + 管理后台
deploy/            Compose、Dockerfile、Nginx、Nacos 配置导入
scripts/           deploy.sh 部署、bootstrap-api.sh 初始化演示数据
docs/              API 契约、架构图
```

## 快速开始（本地直连，无需 Nacos）

环境：Go 1.26+、Node.js 20+。

```bash
go build ./...
go test ./...

# 1. 模拟 Docker daemon
go run ./mock-dockerd -addr :2375

# 2. 各微服务（分别在独立终端执行；配置里的 Endpoints 默认直连 127.0.0.1）
(cd app/user/rpc      && go run . -f etc/user.yaml)
(cd app/node/rpc      && go run . -f etc/node.yaml)
(cd app/container/rpc && go run . -f etc/container.yaml)
(cd app/image/rpc     && go run . -f etc/image.yaml)
(cd app/order/rpc     && go run . -f etc/order.yaml)
(cd app/gateway       && go run . -f etc/gateway.yaml)   # REST :8888

# 3. 初始化管理员、演示用户、mock 节点与 GPU 套餐
GATEWAY=http://127.0.0.1:8888 \
NODE_HOST=127.0.0.1 NODE_DOCKER_URL=tcp://127.0.0.1:2375 \
bash scripts/bootstrap-api.sh

# 4. 前端（开发模式，/api 代理到 :8888）
cd web && npm install && npm run dev   # http://127.0.0.1:5173
```

演示账号：

- 管理员：`admin / admin123`
- 普通用户：`demo / demo123`，初始余额 ¥200
- 演示套餐：RTX 4090 单卡（¥5/小时）、A100 80G 双卡（¥24/小时）

首次创建实例时，mock 节点已预置 PyTorch CUDA 镜像；真实节点需要管理员先在「镜像管理」拉取镜像，或保证节点可访问镜像仓库。

## 页面

- `/login`：登录 / 注册
- 用户端：`/market` GPU 市场、`/instances` 我的实例、`/wallet` 钱包与流水
- 管理端：`/admin/dashboard` 总览、`/admin/monitor` 监控中心、`/admin/users` 用户、`/admin/nodes` 节点、`/admin/plans` GPU 套餐、`/admin/orders` 订单、`/admin/containers` 容器、`/admin/images` 镜像

## API

完整契约见 [docs/API.md](docs/API.md)。除公开接口外均需 `Authorization: Bearer <token>`；管理端接口为 `/api/admin/**`，由网关校验 `role=admin`。

| 分类 | 代表接口 |
|---|---|
| 认证 | `POST /api/auth/register`、`POST /api/auth/login` |
| 市场 | `GET /api/plans`、`GET /api/plans/:planId` |
| 钱包 | `GET /api/wallet`、`POST /api/wallet/recharge`、`GET /api/wallet/transactions` |
| 实例 | `POST/GET /api/orders`、`POST /api/orders/:id/start`、`POST /api/orders/:id/stop`、`DELETE /api/orders/:id`、`logs`、`stats` |
| 后台 | `/api/admin/dashboard`、`/api/admin/monitor`、`/api/admin/users`、`/api/admin/plans`、`/api/admin/orders`、`/api/admin/nodes` |

## 计费模型

1. 创建实例时按套餐 `pricePerHourCents` **预扣 1 小时**，并原子占用 1 份库存。
2. 实例运行期间按秒累计；**停止期间不计费**，可随时再启动。
3. 释放时按 `ceil(使用秒数 / 3600)` 向上取整（最低 1 小时）计算最终费用：
   - 最终费用大于预扣：从余额补扣，余额不足时拒绝释放并提示充值；
   - 最终费用小于预扣：差额退回钱包；
   - 管理员强制释放时忽略余额不足，尽力扣款并记录少扣金额。
4. 容器创建失败（镜像缺失、节点不可达等）会自动回滚订单、退款并归还库存。

金额全链路使用 **分**（int64），避免浮点误差。

## 部署（Docker Compose）

```bash
# 默认部署到 root@192.168.112.138，可传参覆盖
bash scripts/deploy.sh root@your-server
```

启动内容：Nacos（standalone）+ nacos-init（导入 6 个 dataId）+ mock-dockerd + 5 个 rpc 服务 + gateway + web（Nginx，:8180）。SQLite、Nacos、mock 状态均挂 Docker volume。初始化脚本会自动创建管理员、demo 用户、mock 节点和两个 GPU 套餐。

- Web：`http://<server>:8180/`
- API：`http://<server>:8888/api/health`
- Nacos 控制台：`http://<server>:8848/nacos`（nacos/nacos）

生产化清单：

- 修改 gateway 的 `Auth.AccessSecret` 与 user-rpc 的 `BootstrapAdmin.Password`（本地 yaml 与 `deploy/nacos-init/configs/` 两处）。
- 将 `/api/wallet/recharge` 替换为真实支付回调；补充实名、发票、退款与对账。
- 节点接入真实 GPU 机器：安装 NVIDIA Driver + nvidia-container-toolkit，Docker 配置 `nvidia` runtime，在后台把节点 Docker API 地址改为 `tcp://host:2375` 或挂载 unix socket。
- 多副本部署时 SQLite 需替换为 PostgreSQL/MySQL，并把余额扣减改为行锁/乐观锁。

## 开发与测试

```bash
go test ./...                  # 全部单测（含订单计费、权限、Docker 模拟器兼容性）
go vet ./...
cd web && npm run build        # 前端构建
```

重新生成 protobuf（protoc + protoc-gen-go + protoc-gen-go-grpc）：

```bash
PATH="$HOME/go/bin:$PATH" .tools/bin/protoc -I app/<svc>/rpc -I .tools/include \
  --go_out=. --go_opt=module=github.com/hequan2017/go-docker-manage \
  --go-grpc_out=. --go-grpc_opt=module=github.com/hequan2017/go-docker-manage \
  app/<svc>/rpc/<svc>.proto
```

## License

见 [LICENSE](LICENSE)。