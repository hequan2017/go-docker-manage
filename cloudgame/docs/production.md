# 生产化上线：域名 / TLS / wss / TURN

> 前置阅读：[deploy/README.md](../deploy/README.md)（开发态编排）、[security.md](security.md)（密钥与加固清单）。
> 本文只讲「怎么把开发态的 http + ws 变成公网可用的 https + wss，并补齐 TURN 中继」。

## 1. 改动前后

开发态（默认 docker-compose.yml）：

   浏览器 ── http://<host>:8181   后台（admin-web 容器内 nginx）
          ── http://<host>:8090   API + /player/
          ── ws://<host>:8443/ws  信令（明文 WebSocket）
   agent  ── ws://<host>:8443/ws

生产态（叠加 docker-compose.tls.yml）：

   浏览器 / agent / 客户端
      │  http://<域名>:80       → 301 到 https
      │  https://<域名>/        后台 SPA        ┐
      │  https://<域名>/api/    控制面 REST     ├─ edge（nginx:443，唯一公网入口）
      │  https://<域名>/player/ 播放页静态      │
      │  wss://<域名>/ws        信令 WebSocket  ┘
      ▼
   cloudgame-net（容器内网，8090/8443/8181 不再映射到宿主机）
      control:8090   signaling:8443   admin-web:8181

**关键点：signaling 没有 TLS 实现**（app/signaling 只监听明文 HTTP/WS），
所以 TLS 只能在 nginx 终结。客户端侧的变化不是「多一个证书」，而是**协议和地址一起变**：

| 位置 | 开发态 | 生产态 |
|---|---|---|
| 浏览器/客户端信令地址 | ws://<host>:8443/ws | wss://<域名>/ws |
| 控制面下发的 Signaling.BaseURL | ws://127.0.0.1:8443/ws | wss://<域名>/ws |
| 播放页 ?ws= 参数 | ws%3A%2F%2F... | wss%3A%2F%2F<域名>%2Fws |
| Windows agent --server | ws://<host>:8443/ws | wss://<域名>/ws |

HTTPS 页面里连 ws:// 会被浏览器按 mixed content 直接拦掉，
这是最常见的「上线后播放器一直重连」的原因。

## 2. 文件与启动

| 文件 | 作用 |
|---|---|
| deploy/docker-compose.tls.yml | 覆盖文件：加 edge（profile tls）、加 coturn（profile turn）、收回控制面宿主机端口、注入 `CG_*` 密钥与 `CG_ICE_SERVERS` |
| deploy/nginx-tls.conf | 443 站点配置：HTTP→HTTPS、/ws 升级、/api/ 反代、/player/ 静态、SPA |
| deploy/coturn/ | TURN 配置、入口脚本、ICE 下发片段（见该目录 README） |
| deploy/certs/ | 证书目录（自己创建，默认 fullchain.pem + privkey.pem） |

docker-compose.yml **没有改动**；TLS 是叠加的。
需要 Docker Compose ≥ 2.24（覆盖文件用 `!reset` 清空基础编排的端口映射）。启动：

```bash
cd cloudgame/deploy

# 1) 先放证书（见第 3 节），没有证书 edge 起不来
ls certs/fullchain.pem certs/privkey.pem

# 2) 校验语法（不需要 daemon）
docker compose -f docker-compose.yml -f docker-compose.tls.yml \
  --profile tls --profile turn config >/dev/null

# 3) 启动（不带 TURN 就去掉 --profile turn）
docker compose -f docker-compose.yml -f docker-compose.tls.yml \
  --profile tls --profile turn up -d --build
```

> ⚠️ 用了 -f docker-compose.tls.yml 就必须带 --profile tls。
> 覆盖文件无条件收回了 8090/8443/8181 的宿主机端口；如果 edge 没起来，
> 控制面就彻底没有入口了（容器健康但访问不到）。只想跑开发态时不要加 -f。

## 3. 域名与证书

### 3.1 DNS

一条 A/AAAA 记录指向服务器，一个域名就够（后台、API、播放页、wss 共用 443）：

| 记录 | 用途 |
|---|---|
| console.example.com → 服务器 IP | 后台 /、API /api/、播放页 /player/、信令 /ws |
| turn.example.com → TURN 服务器 IP（可与上面同一台） | TURN 3478 / 5349 |

需要把播放页独立到 play.example.com 时，申请**带两个 SAN 的同一张证书**，
在 nginx-tls.conf 里再加一个 server 块（复制 443 那个，改 server_name），
共享 /etc/nginx/certs 下的同一份证书即可。

### 3.2 放置证书

```bash
mkdir -p cloudgame/deploy/certs
# fullchain = 站点证书 + 中间证书（顺序不能反）
cp fullchain.pem cloudgame/deploy/certs/fullchain.pem
cp privkey.pem   cloudgame/deploy/certs/privkey.pem
chmod 600 cloudgame/deploy/certs/privkey.pem
```

证书放在别处时用 CG_CERT_DIR=/etc/ssl/cloudgame 覆盖（compose 里挂到 /etc/nginx/certs）。
容器内路径写死在 nginx-tls.conf，改挂载点必须同步改那份配置。

### 3.3 三种获取方式

**A. 已有证书（企业 CA / 云厂商）**：直接按 3.2 放好即可。
注意必须是**全链**：只放站点证书时，安卓端和部分 Windows 客户端会报链验证失败。

**B. Let's Encrypt + webroot**（推荐，可自动续期）：

```bash
# 1) 先让 80 端口可被访问：80 的 server 块已经预留了 ACME 路径
sudo mkdir -p /var/www/certbot
# 2) 打开 compose 里的 acme 挂载（docker-compose.tls.yml 中那行注释），
#    让容器的 /var/www/certbot 和宿主机的 /var/www/certbot 是同一个目录
# 3) 首次签发（edge 不用停，走 80 的 /.well-known/ 路径）
docker run --rm -v /etc/letsencrypt:/etc/letsencrypt -v /var/www/certbot:/var/www/certbot \
  certbot/certbot certonly --webroot -w /var/www/certbot \
  -d console.example.com --email ops@example.com --agree-tos --no-eff-email
# 4) 复制到挂载目录并热加载
cp /etc/letsencrypt/live/console.example.com/fullchain.pem cloudgame/deploy/certs/
cp /etc/letsencrypt/live/console.example.com/privkey.pem   cloudgame/deploy/certs/
docker compose -f cloudgame/deploy/docker-compose.yml -f cloudgame/deploy/docker-compose.tls.yml \
  exec edge nginx -s reload
```

续期用 deploy-hook 把证书同步进挂载目录并 reload：

```bash
# /etc/cron.d/certbot-renew 或 systemd timer
certbot renew --quiet --deploy-hook '\
  cp /etc/letsencrypt/live/console.example.com/fullchain.pem /opt/cloudgame/deploy/certs/ && \
  cp /etc/letsencrypt/live/console.example.com/privkey.pem   /opt/cloudgame/deploy/certs/ && \
  docker compose -f /opt/cloudgame/deploy/docker-compose.yml \
                 -f /opt/cloudgame/deploy/docker-compose.tls.yml \
                 exec -T edge nginx -s reload'
```

**C. 自签（只用于内网联调）**：

```bash
openssl req -x509 -newkey rsa:2048 -nodes -days 365 \
  -keyout cloudgame/deploy/certs/privkey.pem \
  -out    cloudgame/deploy/certs/fullchain.pem \
  -subj "/CN=console.example.com" -addext "subjectAltName=DNS:console.example.com"
```

自签下客户端要么导入根证书，要么跳过校验——**不要**把跳过校验的客户端发出去。
另外 wss 用自签证书时，Windows agent 端的 TLS 校验也会失败。

### 3.4 绑定域名（可选但建议）

nginx-tls.conf 默认 server_name _;（任意 Host 都能进，靠证书兜底）。
要严格绑定：把 80 和 443 两个 server 块的 server_name 改成实际域名。
改完 docker compose exec edge nginx -t && docker compose exec edge nginx -s reload。

### 3.5 HSTS

443 的 server 块默认下发 Strict-Transport-Security: max-age=31536000; includeSubDomains。
首次上线建议先把 max-age 改成 300 观察一天：一旦证书配错，HSTS 会让浏览器
在 max-age 内完全无法用 http 回退。确认无误后再调大。

## 4. 端口与防火墙

### 4.1 端口矩阵

| 端口 | 协议 | 需要公网 | 用途 |
|---|---|---|---|
| 80 | tcp | 是 | ACME 验证 + 跳转 443 |
| 443 | tcp | 是 | 后台 / API / 播放页 / wss（唯一 HTTP(S) 入口） |
| 3478 | udp | 是 | TURN/STUN 主用 |
| 3478 | tcp | 是 | TURN over TCP（封 UDP 的网络兜底） |
| 5349 | tcp | 可选 | TURN over TLS（coturn 有证书才监听） |
| 5349 | udp | 可选 | TURN over DTLS |
| 49160-49200 | udp | 是 | TURN 中继端口段（按并发放大，见第 7 节） |
| 8090 / 8443 / 8181 | tcp | 否 | 已被 compose 收回，只在 cloudgame-net 内可达 |
| 8091 | tcp | 否 | node-agent API，内网 ACL，绝不公网 |

### 4.2 ufw

```bash
sudo ufw allow 80,443/tcp
sudo ufw allow 3478/udp
sudo ufw allow 3478/tcp
sudo ufw allow 5349/tcp
sudo ufw allow 5349/udp
sudo ufw allow 49160:49200/udp
sudo ufw reload
```

### 4.3 firewalld

```bash
sudo firewall-cmd --permanent --add-port=80/tcp --add-port=443/tcp
sudo firewall-cmd --permanent --add-port=3478/udp --add-port=3478/tcp
sudo firewall-cmd --permanent --add-port=5349/tcp --add-port=5349/udp
sudo firewall-cmd --permanent --add-port=49160-49200/udp
sudo firewall-cmd --reload
```

云主机还要在**安全组**里放同样的规则——两处防火墙都放通才算通。
TURN 中继端口段漏放的表现是：ICE 能协商成功，但一开始推流就黑屏/无声。

## 5. 密钥注入

控制面与信令支持用环境变量覆盖 YAML 里的密钥（OverrideFromEnv），
docker-compose.tls.yml 已经把变量接好，不需要重建镜像：

```bash
# cloudgame/deploy/.env（compose 会自动读取，别提交到仓库）
CG_ENV=production
CG_JWT_SECRET=<openssl rand -hex 32>
CG_STREAM_SECRET=<openssl rand -hex 32>
CG_NODE_TOKEN=<openssl rand -hex 32>
CG_CONTROL_KEY=<openssl rand -hex 32>
TURN_PASSWORD=<openssl rand -hex 16>
CG_ICE_SERVERS='[{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}]'
TURN_EXTERNAL_IP=203.0.113.10
```

```bash
# 生成四个随机值
for k in CG_JWT_SECRET CG_STREAM_SECRET CG_NODE_TOKEN CG_CONTROL_KEY; do
  echo "$k=$(openssl rand -hex 32)"
done
```

要点：

- CG_ENV=production 时，任一密钥仍是仓库默认值（`dev-*`）进程会**直接退出**，这是有意的保护。
- CG_STREAM_SECRET 必须同时给 control 与 signaling（compose 已用同一个变量注入两边），
  不一致的表现是所有播放端 401。
- CG_ICE_SERVERS 用 JSON 数组注入 control/signaling 的 IceServers，空字符串沿用 YAML；
  `urls` 为空或 scheme 非 stun/turn/turns 时进程直接退出（见 6.5）。
- 剩下的默认值（管理员密码、演示账号、CORS）按 security.md 收敛。

## 6. wss 之后客户端怎么改

### 6.1 控制面下发的信令地址

cloudgame/deploy/control.container.yaml：

```yaml
Signaling:
  BaseURL: "wss://console.example.com/ws"     # 原来是 ws://127.0.0.1:8443/ws
```

这是**浏览器/客户端用**的地址，必须是域名（不能写容器名 signaling:8443）。
配置是 COPY 进镜像的，改完要重建控制面：

```bash
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls \
  up -d --build control
```

不想重建也可以用 bind mount 覆盖（保持仓库 YAML 不变）：

```yaml
# docker-compose.tls.yml 的 control 服务里追加
    volumes:
      - ./control.container.yaml:/app/etc/control.yaml:ro
```

注意：一旦 bind mount，镜像里的配置就不再生效，后续升级要记得同步这个文件。

### 6.2 CORS 与 Origin 白名单

```yaml
# control.container.yaml
CORS:
  AllowedOrigins:
    - "https://console.example.com"

# signaling.container.yaml（非空后同时约束 HTTP CORS 与 WebSocket 的 Origin 校验）
AllowedOrigins:
  - "https://console.example.com"
```

### 6.3 播放页

    https://console.example.com/player/?ws=wss%3A%2F%2Fconsole.example.com%2Fws&token=<player令牌>&session=<会话ID>

?ws= 的值要 **URL 编码**（: → %3A，/ → %2F）。
播放页本身现在由 edge 直接托管（/player/ → 挂载的 cloudgame/web-player），
不再经过 control，所以即使 control 挂了，播放页也能打开（只是拿不到令牌）。

### 6.4 Windows agent / 其他客户端

agent 连的是同一个 wss://console.example.com/ws，走 443，不需要再放通 8443。
自签证书下 agent 的 TLS 校验会失败，生产必须用受信任证书。

### 6.5 TURN 下发

control 与 signaling 各有一份 IceServers，**两处必须一致**（player 从 signaling 拿，
agent 从 control 拿）。生产优先用 `CG_ICE_SERVERS` 注入同一份 JSON 数组，
`docker-compose.tls.yml` 已把它透传给两个容器，改 TURN 地址/凭证不需要重建镜像：

```bash
export CG_ICE_SERVERS='[
  {"urls":["stun:turn.example.com:3478"]},
  {"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"},
  {"urls":["turn:turn.example.com:3478?transport=tcp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}
]'
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls \
  up -d control signaling
```

多行值适合 shell 的 export；写进 `.env` 时压成一行（JSON 允许无换行）：

```dotenv
CG_ICE_SERVERS='[{"urls":["stun:turn.example.com:3478"]},{"urls":["turn:turn.example.com:3478?transport=udp"],"username":"cloudgame","credential":"<TURN_PASSWORD>"}]'
```

要点：

- 每项 `urls` 不能为空，scheme 只允许 `stun` / `turn` / `turns`；非法值会让 control 与 signaling
  启动时直接退出并打印中文原因。空字符串（或不设置）表示不覆盖，继续使用 YAML 默认值。
- TURN 凭据填 coturn 的长期凭证（静态用户名密码）：`username` / `credential` 对应
  `TURN_USER` / `TURN_PASSWORD`。coturn 开 `TURN_SECRET`（static-auth-secret）时是临时凭证，
  需要服务端按 HMAC 现算，当前 control/signaling 不签发，暂不支持。
- 不设环境变量时仍可改 YAML 兜底（配置 COPY 进镜像，改完需重建或 bind mount）：

```bash
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls \
  build control signaling
```

```yaml
IceServers:
  - urls: ["stun:turn.example.com:3478"]
  - urls: ["turn:turn.example.com:3478?transport=udp"]
    username: "cloudgame"
    credential: "<TURN_PASSWORD>"
  - urls: ["turn:turn.example.com:3478?transport=tcp"]
    username: "cloudgame"
    credential: "<TURN_PASSWORD>"
```

## 7. TURN 带宽与容量

### 7.1 什么时候才需要 TURN

- 同一局域网/同一运营商：多数情况直连，TURN 只做兜底。
- 对称 NAT、企业防火墙、4G/5G 与家宽互连：必须中继，否则 ICE 一直 failed。
- 经验值：公网部署里 **20%~40%** 的会话会落到 TURN 上，按这个比例估容量。

### 7.2 带宽估算

TURN 中继是「客户端 → TURN → agent」两段，同一路流在 TURN 机器上**双向各走一遍**，
所以 TURN 出口 ≈ 2 × 视频码率（音频/输入可忽略）。

| 画质 | 视频码率 | 单会话 TURN 占用（×2） | 50 局中继 | 100 局中继 |
|---|---|---|---|---|
| 720p60 | 4–6 Mbps | 8–12 Mbps | 0.6 Gbps | 1.2 Gbps |
| 1080p60 | 8–15 Mbps | 16–30 Mbps | 1.5 Gbps | 3.0 Gbps |
| 1440p60 | 15–25 Mbps | 30–50 Mbps | 2.5 Gbps | 5.0 Gbps |

按 1080p60、30% 中继比例估：**100 并发在线 ≈ 30 局走 TURN ≈ 1 Gbps 出口**。
TURN 机器的网卡/带宽要单独预留，别和控制面抢。

限速参数（deploy/coturn/README.md 有完整说明）：

| 变量 | 含义 | 示例 |
|---|---|---|
| TURN_MAX_BPS | 单会话上限，bytes/s | 1080p60 建议 2500000（≈20 Mbps） |
| TURN_BPS_CAPACITY | 全局上限，bytes/s | 1 Gbps ≈ 125000000 |

### 7.3 中继端口数 = 可同时中继的会话数

coturn 每个分配占一个中继端口，端口数 = TURN_MAX_PORT - TURN_MIN_PORT + 1。

- 默认 49160-49200 → **41 局**，只够联调/小规模。
- 生产**必须放大**：例如 49160-50159（1000 局），同时改
  1）compose 的 TURN_MIN_PORT/TURN_MAX_PORT（端口映射跟着变），
  2）防火墙放通整段。
  total-quota 不用改（entrypoint 自动按端口数算）。
- 端口段上千时，Docker 的 UDP 端口映射会成为启动和转发的瓶颈：
  这时按 deploy/coturn/README.md 1.2 节**独立机器 + host 网络**部署。

## 8. 验证清单

以下命令把 console.example.com / turn.example.com 换成实际域名。

```bash
cd cloudgame/deploy
C=console.example.com

# 1) 编排语法（含 profile，不需要 daemon）
docker compose -f docker-compose.yml -f docker-compose.tls.yml \
  --profile tls --profile turn config >/dev/null && echo "compose OK"

# 2) 容器状态：edge 应为 healthy，控制面端口不再出现在 PORTS 列
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls ps

# 3) 80 跳转
curl -sS -o /dev/null -w '%{http_code} %{redirect_url}\n' http://$C/
# 期望：301 https://console.example.com/

# 4) 证书与协议（subject/dates 应正确，协议应为 TLSv1.3 或 TLSv1.2）
openssl s_client -connect $C:443 -servername $C </dev/null 2>/dev/null \
  | openssl x509 -noout -subject -issuer -dates
openssl s_client -connect $C:443 -servername $C </dev/null 2>/dev/null | grep -E 'Protocol|Cipher'

# 5) 证书链完整（应能看到 s: 站点证书 + 至少一条 i: 中间证书）
openssl s_client -connect $C:443 -servername $C -showcerts </dev/null 2>/dev/null | grep -E '^ [si]:'

# 6) API 经 edge 到 control（控制面自己会查一次 SQLite）
curl -sS https://$C/api/health
# 期望：{"ok":true,...}

# 7) 播放页静态资源（200，且是播放页资源而不是 SPA 的 index.html）
curl -sS -o /dev/null -w '%{http_code} %{content_type}\n' https://$C/player/
curl -sS -o /dev/null -w '%{http_code}\n' https://$C/player/player.js

# 8) 后台 SPA 回退（随便一个前端路由都应返回 index.html）
curl -sS -o /dev/null -w '%{http_code}\n' https://$C/sessions

# 9) WebSocket 升级：应返回 101（令牌无效时是 400/401，但必须不是 404/502）
curl -i -sS --max-time 5 https://$C/ws \
  -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
  -H 'Sec-WebSocket-Version: 13' \
  -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ=='
```

TURN 验证（在能访问 TURN 的机器上）：

```bash
# STUN 是否响应
turnutils_stunclient turn.example.com

# TURN UDP / TCP / TLS 中继（有分配成功输出即可，-v 看细节）
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -p 3478 turn.example.com
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -t -p 3478 turn.example.com
turnutils_uclient -v -u cloudgame -w '<TURN_PASSWORD>' -T -p 5349 turn.example.com   # 有证书时

# 5349 TLS 握手（自签证书会提示 verify error，联调时可忽略）
openssl s_client -connect turn.example.com:5349 -servername turn.example.com </dev/null 2>/dev/null | head -5
```

容器内检查 nginx 配置：

```bash
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls exec edge nginx -t
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls exec edge \
  wget -qO- http://signaling:8443/healthz     # 内网直连信令，验证上游存活
```

端到端：后台登录（/login）→ 创建会话 → 复制启动命令到 Windows 节点拉起 agent →
打开 https://$C/player/?ws=wss%3A%2F%2F$C%2Fws&token=...&session=... 看到画面。
浏览器开发者工具里应能看到：wss://$C/ws 101、/api/sessions 200、ICE 选中 relay（走 TURN 时）。

## 9. 运维

edge 内部有一个 `GET /nginx-status`（stub_status），只允许 127.0.0.1 访问，
供 compose healthcheck 用；公网访问会得到 403，不需要额外处理。

```bash
# 日志
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls logs -f edge

# 重载证书/配置（WebSocket 长连接会被断开重连，正好覆盖证书轮换）
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls exec edge nginx -t
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls exec edge nginx -s reload

# 备份数据库（TLS 改造不涉及数据卷，仍然只有 control-data）
docker run --rm -v cloudgame-control-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/control-db-$(date +%Y%m%d).tgz -C /data control.db
```

回滚到开发态（恢复 8090/8443/8181 直连）：

```bash
docker compose -f docker-compose.yml -f docker-compose.tls.yml --profile tls down
docker compose -f docker-compose.yml up -d
```

## 10. 上线检查清单

- [ ] DNS 已生效（dig +short console.example.com）
- [ ] certs/fullchain.pem 含中间证书，privkey.pem 权限 600
- [ ] 80 → 443 跳转正常，ACME 路径可访问（用 LE 时必须）
- [ ] 证书链完整、协议 ≥ TLS1.2（第 8 节命令 4/5）
- [ ] 防火墙与安全组：80/443、3478/udp+tcp、（可选）5349、中继端口段
- [ ] CG_ENV=production + 四个 `CG_*` 密钥均为随机值，control/signaling 的 stream secret 一致
- [ ] Signaling.BaseURL 已是 wss://域名/ws，CORS/AllowedOrigins 已收敛到域名
- [ ] control 与 signaling 的 IceServers 一致（优先同一份 `CG_ICE_SERVERS`），TURN 凭证正确
- [ ] 8090/8443/8181 不再对公网可访问（宿主机 ss -lntp | grep -E '8090|8443|8181' 应为空）
- [ ] 管理员密码已改、演示账号已禁用（见 security.md）
- [ ] 播放端走 TURN 能出画面（弱网/4G 各测一次）

## 11. 已知限制

- **edge 是单点**：一台 nginx 挂了全站不可用。多副本需要外部 LB + 共享证书；
  当前配置没有做健康检查负载均衡。
- **signaling 单副本**：房间状态在内存里，多副本会互相看不到房间；不能简单加副本。
- **TURN 桥接模式的端口数**有限（默认 41 局），大规模必须独立部署 + host 网络。
- **配置烘焙进镜像**：control.container.yaml / signaling.container.yaml 里的
  CORS、AllowedOrigins 等改完必须重建镜像或 bind mount；密钥与 IceServers 已支持环境变量注入
  （`CG_ICE_SERVERS`）。
- **证书热更新**：nginx reload 即可；coturn 只在启动时读证书，续期后要重启容器。
- 播放页的 ?ws= 参数仍把令牌放在 URL query 里（见 security.md 第 5 节），
  会进浏览器历史与反代日志，后续建议改首帧握手。
