#!/bin/sh
# coturn 容器入口：把环境变量拼成 turnserver 配置，再 exec turnserver。
#
# 为什么要这一层：coturn 的配置文件不支持变量替换（没有 ${VAR} 语法），
# 如果直接把 realm/密码/证书写进 turnserver.conf，密钥就会进版本库，
# 也做不到同一镜像多环境复用。这里生成 /tmp/turnserver.conf 后交给 coturn。
#
# 输入（全部可选，括号内为默认值）：
#   TURN_REALM          域名/realm（cloudgame）
#   TURN_USER           长期凭证用户名（cloudgame）
#   TURN_PASSWORD       长期凭证密码（change-me-turn-password，生产必须替换）
#   TURN_SECRET         填了就切到 static-auth-secret 临时凭证模式，TURN_USER/PASSWORD 失效
#   TURN_EXTERNAL_IP    bridge/云主机场景必填的公网 IP；宿主机直接有公网 IP 时留空
#   TURN_MIN_PORT       中继端口段起点（49160），必须与 compose 的 ports 一致
#   TURN_MAX_PORT       中继端口段终点（49200），同上
#   TURN_TOTAL_QUOTA    全局分配上限（默认 = 端口数 = MAX-MIN+1）
#   TURN_MAX_BPS        单会话带宽上限，bytes/s，0 = 不限
#   TURN_BPS_CAPACITY   全局带宽上限，bytes/s，0 = 不限
#   TURN_EXTRA_ARGS     额外命令行参数（空格分隔），优先于配置文件
#
# 证书（可选，存在才开 5349）：
#   /etc/coturn/certs/turn.crt     站点证书/全链
#   /etc/coturn/certs/turn.key     私钥
#   /etc/coturn/certs/turn.ca.crt  可选，链证书
set -eu

BASE=/etc/coturn/turnserver.conf
OUT=/tmp/turnserver.conf
CERT_DIR=/etc/coturn/certs

log() { printf '[coturn-entrypoint] %s\n' "$*" >&2; }

if [ ! -f "$BASE" ]; then
  log "缺少基础配置 $BASE，检查 compose 的 volumes 挂载"
  exit 1
fi

REALM="${TURN_REALM:-cloudgame}"
TURN_USER="${TURN_USER:-cloudgame}"
TURN_PASSWORD="${TURN_PASSWORD:-change-me-turn-password}"
TURN_SECRET="${TURN_SECRET:-}"
TURN_EXTERNAL_IP="${TURN_EXTERNAL_IP:-}"
TURN_MIN_PORT="${TURN_MIN_PORT:-49160}"
TURN_MAX_PORT="${TURN_MAX_PORT:-49200}"
TURN_MAX_BPS="${TURN_MAX_BPS:-0}"
TURN_BPS_CAPACITY="${TURN_BPS_CAPACITY:-0}"
TURN_EXTRA_ARGS="${TURN_EXTRA_ARGS:-}"

cp "$BASE" "$OUT"

# ---- 基础项：realm 与监听端口 ----
{
  echo ""
  echo "# ---- 以下由 entrypoint.sh 按环境变量生成，改动会在重启后被覆盖 ----"
  echo "realm=$REALM"
  echo "listening-port=3478"
  echo "min-port=$TURN_MIN_PORT"
  echo "max-port=$TURN_MAX_PORT"
  echo "# 分配总数默认等于中继端口数：端口耗尽时新分配会直接失败，配额比端口大没有意义"
  echo "total-quota=${TURN_TOTAL_QUOTA:-$((TURN_MAX_PORT - TURN_MIN_PORT + 1))}"
} >> "$OUT"

# ---- 对外地址 ----
# bridge 网络里 coturn 只看到 172.x 的内网地址，必须显式告诉它公网 IP，
# 否则下发的 XOR-RELAYED-ADDRESS 是容器地址，客户端连过去必然失败。
if [ -n "$TURN_EXTERNAL_IP" ]; then
  echo "external-ip=$TURN_EXTERNAL_IP" >> "$OUT"
  log "external-ip=$TURN_EXTERNAL_IP"
else
  log "未设置 TURN_EXTERNAL_IP：仅当宿主机直接持有公网 IP 时才成立（bridge 部署会失败）"
fi

# ---- 鉴权 ----
if [ -n "$TURN_SECRET" ]; then
  # TURN REST API 模式：客户端凭证 = base64(过期时间:用户名) + HMAC-SHA1(secret)，
  # 由控制面现算，适合多租户/短时凭证。当前控制面还没有生成逻辑，
  # 只有自己写了签发代码才用这个模式。
  echo "use-auth-secret" >> "$OUT"
  echo "static-auth-secret=$TURN_SECRET" >> "$OUT"
  log "鉴权：static-auth-secret（临时凭证模式）"
else
  # 长期凭证模式：与控制面 IceServers 里的 username/credential 一一对应。
  echo "lt-cred-mech" >> "$OUT"
  echo "user=$TURN_USER:$TURN_PASSWORD" >> "$OUT"
  log "鉴权：长期凭证 user=$TURN_USER"
  case "$TURN_PASSWORD" in
    change-me-turn-password|"")
      log "警告：TURN_PASSWORD 仍是示例值，生产必须替换，否则任何人都能白嫖中继带宽"
      ;;
  esac
fi

# ---- 带宽限制 ----
if [ "$TURN_MAX_BPS" -gt 0 ] 2>/dev/null; then
  echo "max-bps=$TURN_MAX_BPS" >> "$OUT"
  log "单会话带宽上限 max-bps=$TURN_MAX_BPS B/s"
fi
if [ "$TURN_BPS_CAPACITY" -gt 0 ] 2>/dev/null; then
  echo "bps-capacity=$TURN_BPS_CAPACITY" >> "$OUT"
  log "全局带宽上限 bps-capacity=$TURN_BPS_CAPACITY B/s"
fi

# ---- TLS（可选）：有证书才开 5349，没证书就显式关掉，否则 coturn 启动报错 ----
if [ -f "$CERT_DIR/turn.crt" ] && [ -f "$CERT_DIR/turn.key" ]; then
  {
    echo "tls-listening-port=5349"
    echo "cert=$CERT_DIR/turn.crt"
    echo "pkey=$CERT_DIR/turn.key"
    # 只留 TLS1.2/1.3，与 nginx 入口保持一致
    echo "no-tlsv1"
    echo "no-tlsv1_1"
  } >> "$OUT"
  if [ -f "$CERT_DIR/turn.ca.crt" ]; then
    echo "ca-file=$CERT_DIR/turn.ca.crt" >> "$OUT"
  fi
  log "TLS 5349 已启用（证书 $CERT_DIR/turn.crt）"
else
  echo "no-tls" >> "$OUT"
  echo "no-dtls" >> "$OUT"
  log "未找到 $CERT_DIR/turn.crt 与 turn.key，关闭 5349 TLS，只开 3478 udp/tcp"
fi

log "启动 turnserver -c $OUT"
# shellcheck disable=SC2086  # TURN_EXTRA_ARGS 需要按空格拆成多个参数，故意不加引号
exec turnserver -c "$OUT" $TURN_EXTRA_ARGS
