# TURN 中继（coturn）

跨网、对称 NAT、企业防火墙后面，agent 与播放端点对点打不通时，媒体必须经 TURN 中继。
本目录提供容器化的 coturn 配置，以及控制面/信令侧的 ICE 下发片段。

| 文件 | 作用 |
|---|---|
| `turnserver.conf` | 静态调优项（日志/配额/生存期），不含任何密钥，只读挂进容器 |
| `entrypoint.sh` | 把环境变量拼成 `/tmp/turnserver.conf` 后 `exec turnserver`；密钥因此不进版本库 |
| `ice-servers.yaml` | 下发给 agent/player 的 STUN/TURN 片段，control 与 signaling 各贴一份 |

compose 里的定义在 `../docker-compose.tls.yml` 的 `coturn` 服务（`profiles: ["turn"]`）。

## 1. 两种部署形态

### 1.1 小规模 / 联调：跟控制面放同一台机器

```bash
cd cloudgame/deploy
export TURN_PASSWORD=$(openssl rand -hex 16)
export TURN_EXTERNAL_IP=<这台机器的公网 IP>
docker compose -f docker-compose.yml -f docker-compose.tls.yml \
  --profile tls --profile turn up -d
```

bridge 网络 + 端口映射，默认只放出 41 个中继端口（49160-49200），
也就是**最多同时 41 局**走中继。端口段放大后 Docker 的端口映射数量会线性增长，
所以规模上去以后用 1.2。

### 1.2 生产：独立 TURN 机器 + host 网络（推荐）

TURN 是纯带宽消耗型服务，和业务容器混布会互相抢出口带宽；端口段几百上千个时
Docker 的 userland 端口映射也会成为瓶颈。推荐单独一台机器、host 网络：

```yaml
# 在 TURN 机器上单独放这个 compose（不需要本仓库其他文件，只需本目录两个配置）
services:
  coturn:
    image: coturn/coturn:4.6.2
    container_name: coturn
    restart: unless-stopped
    # host 网络：不再需要写任何 ports，也绕开 docker 的 UDP 端口映射开销
    network_mode: host
    entrypoint: ["/bin/sh", "/entrypoint.sh"]
    environment:
      TURN_REALM: cloudgame
      TURN_USER: cloudgame
      TURN_PASSWORD: ${TURN_PASSWORD:?必须设置}
      TURN_EXTERNAL_IP: ${TURN_EXTERNAL_IP:?公网 IP}
      # 生产按并发放大：端口数 = 可同时中继的会话数
      TURN_MIN_PORT: "49160"
      TURN_MAX_PORT: "50159"     # 1000 个端口
      TURN_MAX_BPS: "2500000"    # 单会话上限 2.5 MB/s（约 20 Mbps）
    volumes:
      - ./turnserver.conf:/etc/coturn/turnserver.conf:ro
      - ./entrypoint.sh:/entrypoint.sh:ro
      - ./certs:/etc/coturn/certs:ro
```

`total-quota` 不用手改：entrypoint 会按 `MAX-MIN+1` 自动算（上例 1000）。
防火墙要整段放通 UDP 49160-50159，详见 `../docs/production.md` 第 5 节。

## 2. 环境变量

| 变量 | 默认 | 说明 |
|---|---|---|
| `TURN_REALM` | `cloudgame` | 认证域，客户端不可见，换值等于换一套凭证 |
| `TURN_USER` | `cloudgame` | 长期凭证用户名；与 IceServers 的 `username` 一致 |
| `TURN_PASSWORD` | `change-me-turn-password` | 长期凭证密码；**生产必须替换**（日志会警告） |
| `TURN_SECRET` | 空 | 填了就切到 `static-auth-secret` 临时凭证模式，用户名/密码失效 |
| `TURN_EXTERNAL_IP` | 空 | bridge/云主机场景必填公网 IP；host 网络直持公网 IP 时留空 |
| `TURN_MIN_PORT`/`TURN_MAX_PORT` | 49160/49200 | 中继端口段，必须与 compose `ports` 一致 |
| `TURN_TOTAL_QUOTA` | 空（=端口数） | 全局分配上限，只能调小 |
| `TURN_MAX_BPS` | 0 | 单会话带宽上限，bytes/s，0 = 不限 |
| `TURN_BPS_CAPACITY` | 0 | 全局带宽上限，bytes/s，0 = 不限 |
| `TURN_EXTRA_ARGS` | 空 | 追加命令行参数（空格分隔），优先于配置文件 |

### TURN_SECRET 模式注意

`static-auth-secret` 的凭证是 `base64(过期时间:用户名)` + `HMAC-SHA1(secret)`，
必须由服务端每次现算。当前控制面只会下发静态 `username/credential`，
所以**默认别开 `TURN_SECRET`**，否则播放端拿到写死的凭证会被 401。
要上临时凭证，先改 `cloudgame/control` 的 ICE 下发逻辑。

## 3. 证书（5349，可选）

只有 3478 的明文 UDP/TCP 也能用；某些企业网只放 443/5349，才需要 TURN over TLS。

```bash
mkdir -p cloudgame/deploy/coturn/certs
# 复用入口域名证书（fullchain 即 turn.crt）
cp /etc/letsencrypt/live/console.example.com/fullchain.pem cloudgame/deploy/coturn/certs/turn.crt
cp /etc/letsencrypt/live/console.example.com/privkey.pem   cloudgame/deploy/coturn/certs/turn.key
# 可选：链证书
cp /etc/letsencrypt/live/console.example.com/chain.pem     cloudgame/deploy/coturn/certs/turn.ca.crt
```

自签只用于联调（客户端要跳过校验）：

```bash
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout certs/turn.key -out certs/turn.crt \
  -subj "/CN=turn.example.com" -addext "subjectAltName=DNS:turn.example.com"
```

证书不存在时 entrypoint 会写 `no-tls`/`no-dtls`，5349 不监听——不会启动失败。
续期后要重启容器才会重新读证书（证书是启动时读入的，没有热加载）。

## 4. 验证

```bash
# 容器日志：应能看到 realm/external-ip/TLS 的判定结果
docker logs cloudgame-coturn 2>&1 | head -20

# STUN 连通性（coturn 自带 turnutils_stunclient；宿主机装 coturn 也有）
turnutils_stunclient turn.example.com

# TURN UDP 中继：应输出 allocate/relay 地址，最后 "success"
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -p 3478 turn.example.com

# TURN over TCP（封 UDP 的网络）
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -t -p 3478 turn.example.com

# TURN over TLS（5349；不同版本参数名可能不同，必要时 -h 看用法）
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -T -p 5349 turn.example.com

# 只看 TLS 握手
openssl s_client -connect turn.example.com:5349 -servername turn.example.com </dev/null 2>/dev/null | head -5
```

容器里没装 `turnutils_*` 时，用官方镜像临时跑一个：

```bash
docker run --rm --network host --entrypoint turnutils_uclient coturn/coturn:4.6.2 \
  -v -u cloudgame -w '<TURN_PASSWORD>' -p 3478 127.0.0.1
```

## 5. 常见问题

**客户端 ICE 一直 failed，日志里有 allocate 但没流量**
`TURN_EXTERNAL_IP` 没设或设错。bridge 部署时 coturn 下发的 relay 地址是容器内网 IP，
客户端连不上。用 host 网络且机器直接持有公网 IP 时才留空。

**只有部分用户能连上**
他们所在网络封了 3478/udp。确认 3478/tcp 和（可选）5349 都放通了，
并在 IceServers 里保留 `?transport=tcp` 那条兜底。

**中继端口耗尽**
日志出现 `Cannot allocate relay address`。同时调大 `TURN_MAX_PORT`、compose 端口映射、
防火墙放通段；`total-quota` 会自动跟着端口数走。

**带宽被打满，控制面都访问不了**
本机混布时 TURN 和 nginx 抢出口。给 TURN 单独限速：`TURN_BPS_CAPACITY`（全局）
与 `TURN_MAX_BPS`（单会话），或干脆按 1.2 独立部署。
