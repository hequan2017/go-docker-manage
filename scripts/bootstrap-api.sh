#!/usr/bin/env bash
# 部署后初始化:管理员登录、演示用户、mock 节点、GPU 套餐与余额(幂等)
set -e
GW="${GATEWAY:-http://127.0.0.1:8888}"
NODE_HOST="${NODE_HOST:-mock-dockerd}"
NODE_DOCKER_URL="${NODE_DOCKER_URL:-tcp://mock-dockerd:2375}"

echo "==> waiting gateway"
for _ in $(seq 1 60); do
  curl -sf "$GW/api/health" >/dev/null 2>&1 && break
  sleep 1
done

echo "==> login admin (user-rpc 启动时自动确保 admin/admin123)"
TOKEN=$(curl -s -X POST "$GW/api/auth/login" -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"admin123"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
if [ -z "$TOKEN" ]; then echo "admin login failed"; exit 1; fi
AUTH="Authorization: Bearer $TOKEN"
echo "    ok"

echo "==> ensure demo user (demo/demo123)"
curl -s -X POST "$GW/api/auth/register" -H 'Content-Type: application/json' \
  -d '{"username":"demo","password":"demo123","nickname":"演示用户"}' >/dev/null || true
DEMO_TOKEN=$(curl -s -X POST "$GW/api/auth/login" -H 'Content-Type: application/json' \
  -d '{"username":"demo","password":"demo123"}' | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')
if [ -n "$DEMO_TOKEN" ]; then
  DEMO_BAL=$(curl -s "$GW/api/wallet" -H "Authorization: Bearer $DEMO_TOKEN" | sed -n 's/.*"balanceCents":\([0-9]*\).*/\1/p')
  if [ -z "$DEMO_BAL" ] || [ "$DEMO_BAL" -lt 100 ]; then
    curl -s -X POST "$GW/api/wallet/recharge" -H "Authorization: Bearer $DEMO_TOKEN" \
      -H 'Content-Type: application/json' -d '{"amountCents":20000}' >/dev/null || true
    echo "    demo wallet topped up (¥200)"
  fi
fi

echo "==> ensure mock node"
if ! curl -s "$GW/api/admin/nodes" -H "$AUTH" | grep -q 'mock-node-1'; then
  NODE_BODY=$(printf '{"name":"mock-node-1","host":"%s","dockerApiUrl":"%s","description":"模拟 Docker 节点","gpuModel":"RTX 4090","gpuCount":8}' "$NODE_HOST" "$NODE_DOCKER_URL")
  curl -s -X POST "$GW/api/admin/nodes" -H "$AUTH" -H 'Content-Type: application/json' -d "$NODE_BODY"
  echo
fi

NODE_ID=$(curl -s "$GW/api/admin/nodes" -H "$AUTH" | sed -n 's/.*"id":\([0-9]*\),"name":"mock-node-1".*/\1/p' | head -1)
if [ -z "$NODE_ID" ]; then echo "cannot resolve mock node id"; exit 1; fi
echo "    node id: $NODE_ID"
# 兼容旧部署:补写 GPU 资源声明与节点地址
NODE_BODY=$(printf '{"name":"mock-node-1","host":"%s","dockerApiUrl":"%s","description":"模拟 Docker 节点","gpuModel":"RTX 4090","gpuCount":8}' "$NODE_HOST" "$NODE_DOCKER_URL")
curl -s -X PUT "$GW/api/admin/nodes/$NODE_ID" -H "$AUTH" -H 'Content-Type: application/json' -d "$NODE_BODY" >/dev/null

echo "==> ensure GPU plans"
PLANS=$(curl -s "$GW/api/admin/plans" -H "$AUTH")
if ! echo "$PLANS" | grep -q 'RTX 4090 单卡'; then
  PLAN_BODY=$(cat <<EOF
{"name":"RTX 4090 单卡","gpuModel":"RTX 4090","gpuCount":1,"cpuCores":8,"memoryMb":32768,"pricePerHourCents":500,"image":"pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime","stock":4,"nodeId":$NODE_ID,"status":"active","description":"24G 显存,适合推理、微调与课程实验"}
EOF
)
  curl -s -X POST "$GW/api/admin/plans" -H "$AUTH" -H 'Content-Type: application/json' -d "$PLAN_BODY" >/dev/null
  echo "    created RTX 4090 plan"
fi
if ! echo "$PLANS" | grep -q 'A100 80G 双卡'; then
  PLAN_BODY=$(cat <<EOF
{"name":"A100 80G 双卡","gpuModel":"A100","gpuCount":2,"cpuCores":16,"memoryMb":65536,"pricePerHourCents":2400,"image":"pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime","stock":2,"nodeId":$NODE_ID,"status":"active","description":"双卡 A100,适合大模型训练与多卡并行"}
EOF
)
  curl -s -X POST "$GW/api/admin/plans" -H "$AUTH" -H 'Content-Type: application/json' -d "$PLAN_BODY" >/dev/null
  echo "    created A100 plan"
fi

echo "==> health check node"
curl -s -X POST "$GW/api/admin/nodes/$NODE_ID/health" -H "$AUTH"
echo
echo "==> dashboard"
curl -s "$GW/api/admin/dashboard" -H "$AUTH"
echo
echo "bootstrap done."
echo "  Web UI : http://<server-ip>:8180/"
echo "  admin  : admin / admin123"
echo "  demo   : demo  / demo123 (余额 ¥200)"