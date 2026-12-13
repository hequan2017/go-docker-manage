# 云游戏控制面容器化交付（cloudgame/deploy）

把云游戏平台的服务端控制面打包成三个容器：控制面 `control`、信令 `signaling`、运营后台 `admin-web`。
Windows 实例 agent、播放端和登录端依赖宿主机 GPU/NVENC/桌面环境，**不在这里容器化**（见第 6 节）。

```
浏览器 / 客户端 / Windows agent
   │  http://<host>:8181   管理后台（nginx 静态 + /api 反代）
   │  http://<host>:8090   控制面 REST + /player/ 静态播放页
   │  ws://<host>:8443/ws  信令（WebSocket）
   ▼
cloudgame-net（独立 bridge 网络）
   admin-web(nginx:8181) ──/api/──▶ control(Go:8090) ──▶ /data/control.db（control-data 卷）
   signaling(Go:8443) ◀── WebSocket ──▶ agent / 播放端（Windows，宿主机，不在容器内）
```

## 1. 目录与文件

| 文件 | 作用 |
|---|---|
| `docker-compose.yml` | 三个服务、独立网络 `cloudgame-net`、数据卷 `cloudgame-control-data`、healthcheck |
| `Dockerfile.control` | 多阶段：`golang:1.26` 编译 → `debian:bookworm-slim` 运行；只编译 `./cloudgame/control`；镜像内带 `cloudgame/web-player` |
| `Dockerfile.signaling` | 多阶段：编译 `./app/signaling` → Debian slim 运行 |
| `Dockerfile.admin` | 多阶段：`node:22` 构建 `cloudgame/admin-web` → `nginx:1.27-alpine` 托管 |
| `nginx.conf` | 后台站点配置：监听 8181、`/api/` 反代 `control:8090`、SPA fallback |
| `control.container.yaml` | 控制面容器配置（DB `/data/control.db`、播放页 `/app/cloudgame/web-player`、CORS 放行 8181） |
| `signaling.container.yaml` | 信令容器配置（监听 8443、令牌密钥与控制面对齐） |
| `Dockerfile.*.dockerignore` | Dockerfile 级忽略清单，避免把 `node_modules`、`client-mac/.build` 等本地产物送进构建上下文 |

只新增本目录文件，`cloudgame/control`、`app/signaling`、`cloudgame/admin-web` 源码未做任何修改。

## 2. 前置条件

- Docker 23+ / Compose v2（`docker compose` 子命令）；不要求 GPU，控制面只是普通 CPU 服务。
- 在**仓库根目录**执行命令：`docker-compose.yml` 的构建上下文是 `../..`（根目录才有唯一 `go.mod`）。
- 首次构建要下载 Go 模块和 npm 依赖，5～10 分钟属正常。国内网络可覆盖源：
  `GOPROXY=https://goproxy.cn,direct`、`NPM_REGISTRY=https://registry.npmmirror.com`。

## 3. 构建与启动

```bash
# 0) 只校验语法：不需要 Docker daemon，改完 compose 先跑这个
docker compose -f cloudgame/deploy/docker-compose.yml config

# 1) 构建并后台启动（等价 up -d --build）
docker compose -f cloudgame/deploy/docker-compose.yml up -d --build

# 2) 看状态 / 日志（healthcheck 结果在 STATUS 列）
docker compose -f cloudgame/deploy/docker-compose.yml ps
docker compose -f cloudgame/deploy/docker-compose.yml logs -f control

# 3) 单独重建某个服务
docker compose -f cloudgame/deploy/docker-compose.yml up -d --build control

# 4) 停止（保留数据库） / 停止并清库
docker compose -f cloudgame/deploy/docker-compose.yml down
docker compose -f cloudgame/deploy/docker-compose.yml down -v
```

也可以脱离 compose 单镜像构建（上下文必须是仓库根）：

```bash
docker build -f cloudgame/deploy/Dockerfile.control   -t cloudgame/control:latest .
docker build -f cloudgame/deploy/Dockerfile.signaling -t cloudgame/signaling:latest .
docker build -f cloudgame/deploy/Dockerfile.admin     -t cloudgame/admin-web:latest .
```

健康检查接口（compose 已在用）：

| 容器 | 检查命令 |
|---|---|
| control | `curl -fsS http://127.0.0.1:8090/api/health`（会顺带做一次 SQLite 查询） |
| signaling | `curl -fsS http://127.0.0.1:8443/healthz` |
| admin-web | `wget -q -O /dev/null http://127.0.0.1:8181/`（nginx:alpine 自带 busybox wget） |

## 4. 端口、入口与默认账号

| 组件 | 容器端口 | 宿主机 | 入口 |
|---|---|---|---|
| control | 8090 | 8090 | `http://127.0.0.1:8090/api/health`、`http://127.0.0.1:8090/player/` |
| signaling | 8443 | 8443 | `ws://127.0.0.1:8443/ws`、`http://127.0.0.1:8443/healthz` |
| admin-web | 8181 | 8181 | `http://127.0.0.1:8181/`（登录页 `/login`） |

默认账号由控制面启动时幂等种子写入（见 `control.container.yaml` 的 `BootstrapAdmin` / `Seed`）：

| 账号 | 密码 | 角色 | 说明 |
|---|---|---|---|
| `admin` | `admin123` | admin | 只能用它登录管理后台（`/login` 拒绝非 admin） |
| `demo` | `demo123` | user | 演示普通用户，余额 ¥200，不能进后台 |

首次启动还会种入 3 个演示节点、2 个镜像和 8 款游戏，后台「游戏/节点」页可直接看到。

播放器调试页由**控制面**托管，不在 8181：

```
http://127.0.0.1:8090/player/?ws=ws%3A%2F%2F127.0.0.1%3A8443%2Fws&token=<player令牌>&session=<会话ID>
```

`token` 从创建会话或 `/api/sessions/{id}/ticket` 获取；`ws` 参数要和 `Signaling.BaseURL` 一致。

## 5. 配置与密钥（重要）

基础 `docker-compose.yml` 没有 `environment` 注入；用生产覆盖文件
`docker-compose.tls.yml` 启动时，control/signaling 支持 `CG_JWT_SECRET` / `CG_STREAM_SECRET` /
`CG_NODE_TOKEN` / `CG_CONTROL_KEY` 与 `CG_ICE_SERVERS` 环境变量（已在该文件透传），
其余配置仍只读 YAML。改端口/路径等仍须改两个 `*.container.yaml` 后重新构建镜像。

生产上线前必须替换的占位值：

| 配置项 | 位置 | 默认占位 | 建议 |
|---|---|---|---|
| `Auth.Secret`（JWT） | `control.container.yaml` | `dev-control-jwt-secret` | `openssl rand -hex 32` |
| `Stream.Secret` | `control.container.yaml` | `dev-stream-secret` | 与信令的 `Auth.Secret` **完全一致** |
| `Auth.Secret`（串流令牌） | `signaling.container.yaml` | `dev-stream-secret` | 同上，两处必须相同 |
| `Auth.ControlKey` | `signaling.container.yaml` | `dev-control-key` | `/api/token`、`/api/ice` 的调用密钥 |
| `NodeAgent.Token` | `control.container.yaml` | `dev-node-token` | Windows 节点 `X-Node-Token` |
| `IceServers` | 两个 `*.container.yaml` | Google STUN | 生产用 `CG_ICE_SERVERS` 注入同一份 TURN JSON 数组，无需重建镜像 |
| `BootstrapAdmin.Password` | `control.container.yaml` | `admin123` | 只在**首次建库**时生效；库已存在不会覆盖密码（见 FAQ） |
| `Seed.EnableDemo` | `control.container.yaml` | `true` | 生产改 `false` |

实际读取的环境变量是 `CG_JWT_SECRET`、`CG_STREAM_SECRET`、`CG_NODE_TOKEN`、`CG_CONTROL_KEY`、
`CG_ICE_SERVERS`，对应关系见 [../docs/security.md](../docs/security.md)；
`CG_ICE_SERVERS` 的值、TURN 凭证与校验规则见 [../docs/production.md](../docs/production.md) 6.5。

另外两处要按部署环境调整：

1. `Signaling.BaseURL`（`control.container.yaml`）是**下发给浏览器**的 ws 地址，必须是浏览器可达的地址。
   本机调试保持 `ws://127.0.0.1:8443/ws`；局域网/公网改成 `ws://<宿主机IP或域名>:8443/ws`，
   TLS 终结后改 `wss://`。用容器名 `signaling:8443` 浏览器解析不了。
2. `CORS.AllowedOrigins`（`control.container.yaml`）默认只放行 `localhost:8181` / `127.0.0.1:8181`。
   后台经 nginx 同源反代 `/api`，正常使用**不需要**跨域；用 IP/域名直连 8090 调试时把实际来源加进来。
   `signaling.container.yaml` 的 `AllowedOrigins` 留空 = 允许全部，收敛时同时约束 CORS 与 WebSocket Origin。

## 6. 不在容器内的组件

| 组件 | 位置 | 为什么不在容器 |
|---|---|---|
| 实例 agent（`cloudgame/agent`） | Windows 节点 | 需要 DXGI 采集、NVENC 编码、WASAPI 与输入注入，必须有 GPU 和桌面会话 |
| Windows 播放端（`cloudgame/player`）、登录端（`cloudgame/client-win`） | 用户 PC | 需要 D3D11 解码与本地窗口 |
| macOS 登录端（`cloudgame/client-mac`） | 用户 Mac | SwiftUI + WKWebView 客户端 |
| `node-agent`（`cloudgame/node-agent`） | Windows 节点 | 管理 Hyper-V VM 池/差分盘，必须在 Hyper-V 宿主机上跑 |
| WebRTC 媒体面 | agent ↔ 播放端直连 | 媒体不经过 control/signaling，容器只做信令与 API |

因此本编排只保证「账号/游戏/会话/计费/后台/信令」可用：
在后台创建会话、复制启动命令、在 Windows 节点拉起 agent，才能看到真实画面。
没有 Windows 节点时，控制面仍可启动并跑通登录、游戏列表、后台管理等接口。

## 7. 数据持久化

- SQLite 在命名卷 `cloudgame-control-data` → 容器内 `/data/control.db`，`down` 不会丢数据，`down -v` 会清库。
- 卷首次创建时继承镜像里 `/data` 的属主（非 root 的 `app` 用户）；如果改成 bind mount，记得 `chown` 到容器用户。
- 备份/恢复：

```bash
# 备份
docker run --rm -v cloudgame-control-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/control-db-$(date +%Y%m%d).tgz -C /data control.db
# 恢复：先 down，再解包回卷，最后 up
```

## 8. 构建细节

- 构建上下文是仓库根（`context: ../..`），三个 Dockerfile 都在本目录；用 `-f` 指定即可。
- 每个 Dockerfile 都有同名 `.dockerignore`（如 `Dockerfile.control.dockerignore`），
  只保留该服务需要的源码，避免 `admin-web/node_modules`（130MB+）、`client-mac/.build`（280MB+）进上下文。
  该能力依赖 BuildKit（Docker 23+ 默认开启）；老版本会忽略它，只是上下文变大，不影响构建结果。
- control/signaling 用 `CGO_ENABLED=0` 编译静态二进制，运行镜像是 Debian slim + `ca-certificates`/`tzdata`/`curl`。
- 三个容器都以非 root 用户 `app` 运行；`TZ=Asia/Shanghai`。
- `Dockerfile.admin` 用 `npm ci` 安装依赖，`package-lock.json` 必须和 `package.json` 同步更新。

## 9. 常见问题

**Q：`docker compose config` 报错 `yaml: ...`？**
YAML 缩进/引号问题。`config` 不需要 daemon，改完先本地校验再上机器。

**Q：`up` 报 `Cannot connect to the Docker daemon`？**
本机 Docker/OrbStack 没启动。先启动 Docker Desktop/OrbStack/colima，再 `up -d --build`。

**Q：8181 打开是 502 或页面提示「网络连接失败，请确认控制面（:8090）已启动」？**
control 没起来或 healthcheck 未通过：`docker compose ... ps`、`logs control`；
再 `curl http://127.0.0.1:8090/api/health` 确认。nginx 的 `/api/` 依赖服务名 `control`，不要改服务名。

**Q：`http://127.0.0.1:8090/player/` 返回 404？**
镜像里没带播放页：确认 `Dockerfile.control` 的 `COPY cloudgame/web-player ...` 与 `control.container.yaml` 的
`WebPlayer.Dir: /app/cloudgame/web-player` 一致；日志里会打印「Web 播放器目录不存在」。

**Q：后台能登录，但创建会话后播放器一直「正在重连」？**
1) `Signaling.BaseURL` 还是 `127.0.0.1`，换机器/手机访问时浏览器连不到自己的本机；改成宿主 IP。
2) `signaling` 的 `Auth.Secret` 与 control 的 `Stream.Secret` 不一致 → 令牌校验失败（日志有 401）。
3) 8443 未放行，或中间代理没转发 WebSocket 的 `Upgrade`/`Connection` 头。

**Q：管理后台登录提示「没有权限」？**
后台只接受 `role=admin`。`demo` 是普通用户，只能用 C 端接口；用 `admin / admin123` 登录。

**Q：`/data` 权限错误 `attempt to write a readonly database`？**
把命名卷换成了 bind mount，宿主机目录属主不是容器 `app` 用户。`chown` 后重启，或改回命名卷。

**Q：构建卡在 `go mod download` / `npm ci`？**
配代理：`GOPROXY=https://goproxy.cn,direct NPM_REGISTRY=https://registry.npmmirror.com docker compose ... up -d --build`。

**Q：端口冲突（8090/8443/8181 已被占用）？**
改 `docker-compose.yml` 的 `ports` 左值；注意 `Signaling.BaseURL`、`CORS.AllowedOrigins` 也要跟着改。

**Q：改了 `BootstrapAdmin.Password`，登录密码却没变？**
控制面的种子是幂等的：管理员已存在时只修正角色/状态，**不覆盖密码**（避免重启冲掉后台改动）。
改默认密码有两种办法：删卷重建库（`down -v` + `up -d`，会清空所有业务数据），
或直接 `sqlite3 control.db` 更新 `users.password_hash`（bcrypt 哈希）。生产更推荐部署前就把强口令写进配置。

**Q：想改密钥但 compose 的 environment 不生效？**
确认是用 `docker-compose.tls.yml` 覆盖文件启动并已在同一 shell `export`（基础 `docker-compose.yml` 不注入 environment）。
没接环境变量的配置项仍需改 `control.container.yaml` / `signaling.container.yaml` 后
`up -d --build` 重建镜像（配置是 COPY 进镜像的，不是挂载）。

## 10. 生产安全清单

> 完整的公网化步骤（域名、证书、443 终止、wss 改造、TURN 部署与验证命令）
> 见 [../docs/production.md](../docs/production.md)，本清单只是要点速查。

1. 替换第 5 节所有密钥，控制面与信令的共享密钥保持一致。
2. 前置反向代理终止 TLS：8181/8090 用 https，8443 用 `wss://`，并同步改 `Signaling.BaseURL`。
3. 收敛 `CORS.AllowedOrigins` 与 `signaling.container.yaml` 的 `AllowedOrigins` 到实际域名。
4. `Seed.EnableDemo: false`；把 `admin` 默认密码换成强口令（首次建库前改配置，库已存在需重建或改库）。
5. 不要把 8090/8443/8181 直接暴露到公网；只暴露反代端口。
6. 自建 TURN，用 `CG_ICE_SERVERS` 给 control/signaling 注入同一份 `IceServers`，跨网/弱网才稳定。
7. 定期备份 `cloudgame-control-data` 卷。
