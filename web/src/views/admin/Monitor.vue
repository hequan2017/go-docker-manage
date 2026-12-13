<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { memoryText } from '../../utils/format'

const router = useRouter()

const data = ref(null)
const loading = ref(false)
const refreshing = ref(false)
const loadError = ref('')
const autoRefresh = ref(true)
const countdown = ref(15)
const busy = ref(false)

let refreshTimer = null
let tickTimer = null

const cluster = computed(() => data.value?.cluster || {})
const nodes = computed(() => (Array.isArray(data.value?.nodes) ? data.value.nodes : []))
const alerts = computed(() => (Array.isArray(data.value?.alerts) ? data.value.alerts : []))

const healthyPercent = computed(() => {
  const c = cluster.value
  if (!c.nodeTotal) return 0
  return Math.round((Number(c.nodeHealthy || 0) / Number(c.nodeTotal || 1)) * 100)
})

const containerPercent = computed(() => {
  const c = cluster.value
  if (!c.containerTotal) return 0
  return Math.round((Number(c.containerRunning || 0) / Number(c.containerTotal || 1)) * 100)
})

const memPercent = computed(() => {
  const c = cluster.value
  if (!c.memTotalMb) return 0
  return Math.min(100, (Number(c.memUsedMb || 0) / Number(c.memTotalMb || 1)) * 100)
})

const nodeLabel = computed(() => {
  const c = cluster.value
  return (c.nodeHealthy || 0) + ' / ' + (c.nodeTotal || 0)
})

const gpuLabel = computed(() => {
  const c = cluster.value
  return (c.gpuAllocated || 0) + ' / ' + (c.gpuTotal || 0) + ' 卡'
})

const orderLabel = computed(() => {
  const c = cluster.value
  return '运行 ' + (c.orderRunning || 0) + ' · 停止 ' + (c.orderStopped || 0) + ' · 创建中 ' + (c.orderProvisioning || 0)
})

const lastUpdated = computed(() => data.value?.generatedAt || '—')

function round(value) {
  return Math.max(0, Math.min(100, Math.round(Number(value || 0))))
}

function fixed(value, digits = 1) {
  return Number(value || 0).toFixed(digits)
}

function progressColor(value) {
  const v = Number(value || 0)
  if (v >= 90) return '#dc2626'
  if (v >= 75) return '#d97706'
  return '#2563eb'
}

function alertType(level) {
  if (level === 'critical') return 'danger'
  if (level === 'warning') return 'warning'
  return 'info'
}

function alertLabel(level) {
  if (level === 'critical') return '严重'
  if (level === 'warning') return '警告'
  return '提示'
}

function alertIcon(level) {
  if (level === 'critical') return 'shield'
  if (level === 'warning') return 'bolt'
  return 'clock'
}

async function load(silent = false) {
  if (busy.value) return
  busy.value = true
  if (silent) refreshing.value = true
  else loading.value = true
  loadError.value = ''
  try {
    data.value = await adminApi.monitor()
    countdown.value = 15
  } catch (error) {
    loadError.value = error?.bizMessage || '监控数据加载失败'
  } finally {
    busy.value = false
    loading.value = false
    refreshing.value = false
  }
}

function resetCountdown() {
  countdown.value = 15
}

function startTimers() {
  stopTimers()
  refreshTimer = window.setInterval(() => {
    if (autoRefresh.value) load(true)
    countdown.value = 15
  }, 15000)
  tickTimer = window.setInterval(() => {
    if (!autoRefresh.value) {
      countdown.value = 15
      return
    }
    countdown.value = countdown.value <= 1 ? 15 : countdown.value - 1
  }, 1000)
}

function stopTimers() {
  if (refreshTimer) window.clearInterval(refreshTimer)
  if (tickTimer) window.clearInterval(tickTimer)
  refreshTimer = null
  tickTimer = null
}

watch(autoRefresh, (enabled) => {
  resetCountdown()
  if (enabled) load(true)
})

onMounted(() => {
  load()
  startTimers()
})

onBeforeUnmount(stopTimers)
</script>

<template>
  <div class="page">
    <PageHeader title="监控中心" subtitle="节点 Docker 实时资源、GPU 配额与实例状态，每 15 秒自动刷新。">
      <div class="refresh-control">
        <el-switch v-model="autoRefresh" size="small" />
        <span class="refresh-hint">{{ autoRefresh ? countdown + 's 后刷新' : '自动刷新已暂停' }}</span>
      </div>
      <el-button :loading="loading || refreshing" @click="load(false)">
        <AppIcon name="refresh" :size="15" />
        <span>立即刷新</span>
      </el-button>
      <el-button type="primary" @click="router.push('/admin/nodes')">节点管理</el-button>
    </PageHeader>

    <div v-if="loadError && !data" class="surface empty-wrap">
      <el-empty :description="loadError">
        <el-button type="primary" @click="load(false)">重新加载</el-button>
      </el-empty>
    </div>

    <template v-else>
      <div class="monitor-meta">
        <span><i class="live-dot" /> 实时数据 · 更新于 {{ lastUpdated }}</span>
        <span class="meta-note">数据来自 Docker Engine API 采样；GPU 分配数来自未释放实例</span>
      </div>

      <section v-loading="loading" class="cluster-grid">
        <article class="metric-card gpu-card">
          <div class="metric-head">
            <div class="metric-icon tone-blue"><AppIcon name="chip" :size="21" /></div>
            <div>
              <span class="metric-label">GPU 分配率</span>
              <b class="metric-value">{{ round(cluster.gpuUtilizationPercent) }}%</b>
            </div>
            <el-tag size="small" effect="light" type="info" class="metric-tag">{{ gpuLabel }}</el-tag>
          </div>
          <el-progress
            :percentage="round(cluster.gpuUtilizationPercent)"
            :stroke-width="8"
            :show-text="false"
            :color="progressColor(cluster.gpuUtilizationPercent)"
          />
          <div class="metric-foot">
            <span>已分配 {{ cluster.gpuAllocated || 0 }} 卡</span>
            <span>共 {{ cluster.gpuTotal || 0 }} 卡</span>
          </div>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <div class="metric-icon tone-green"><AppIcon name="server" :size="21" /></div>
            <div>
              <span class="metric-label">节点健康</span>
              <b class="metric-value">{{ nodeLabel }}</b>
            </div>
          </div>
          <el-progress
            :percentage="healthyPercent"
            :stroke-width="8"
            :show-text="false"
            :color="healthyPercent >= 100 ? '#16a34a' : '#d97706'"
          />
          <div class="metric-foot">
            <span>{{ cluster.nodeHealthy || 0 }} 台健康</span>
            <span>{{ (cluster.nodeTotal || 0) - (cluster.nodeHealthy || 0) }} 台异常/未知</span>
          </div>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <div class="metric-icon tone-violet"><AppIcon name="containers" :size="21" /></div>
            <div>
              <span class="metric-label">运行容器</span>
              <b class="metric-value">{{ cluster.containerRunning || 0 }} / {{ cluster.containerTotal || 0 }}</b>
            </div>
          </div>
          <el-progress
            :percentage="containerPercent"
            :stroke-width="8"
            :show-text="false"
            color="#7c3aed"
          />
          <div class="metric-foot">
            <span>镜像 {{ cluster.imageTotal || 0 }} 个</span>
            <span>{{ containerPercent }}% 运行中</span>
          </div>
        </article>

        <article class="metric-card">
          <div class="metric-head">
            <div class="metric-icon tone-amber"><AppIcon name="chart" :size="21" /></div>
            <div>
              <span class="metric-label">宿主机 CPU</span>
              <b class="metric-value">{{ fixed(cluster.cpuPercent) }}%</b>
            </div>
          </div>
          <el-progress
            :percentage="round(cluster.cpuPercent)"
            :stroke-width="8"
            :show-text="false"
            :color="progressColor(cluster.cpuPercent)"
          />
          <div class="metric-foot">
            <span>{{ cluster.cpuCores || 0 }} 核</span>
            <span>内存 {{ memoryText(cluster.memUsedMb) }} / {{ memoryText(cluster.memTotalMb) }}</span>
          </div>
        </article>
      </section>

      <div class="monitor-layout">
        <section class="surface panel nodes-panel">
          <div class="panel-header">
            <div>
              <div class="panel-title">节点实时资源</div>
              <div class="panel-desc">CPU、内存、GPU 分配与容器运行状态</div>
            </div>
            <span class="muted small">{{ nodes.length }} 台节点</span>
          </div>

          <div v-if="!nodes.length" class="empty-wrap">
            <el-empty description="还没有接入了 GPU 的节点" :image-size="92">
              <el-button type="primary" @click="router.push('/admin/nodes')">添加节点</el-button>
            </el-empty>
          </div>

          <div v-else class="node-grid">
            <article v-for="node in nodes" :key="node.id" class="node-card" :class="{ 'has-error': node.error }">
              <div class="node-head">
                <div class="node-title">
                  <span class="node-id">#{{ node.id }}</span>
                  <b>{{ node.name }}</b>
                  <StatusTag kind="node" :value="node.status" />
                </div>
                <span class="node-version">{{ node.dockerVersion || 'Docker —' }}</span>
              </div>

              <div class="gpu-line">
                <div class="gpu-line-head">
                  <span><AppIcon name="chip" :size="14" /> {{ node.gpuModel || '未配置 GPU' }} × {{ node.gpuCount || 0 }}</span>
                  <b>{{ node.gpuAllocated || 0 }} 卡已分配</b>
                </div>
                <el-progress
                  :percentage="round(node.gpuUtilizationPercent)"
                  :stroke-width="7"
                  :show-text="false"
                  :color="progressColor(node.gpuUtilizationPercent)"
                />
              </div>

              <div class="resource-row">
                <div class="resource-label"><span>CPU</span><b>{{ fixed(node.cpuPercent) }}%</b></div>
                <el-progress
                  :percentage="round(node.cpuPercent)"
                  :stroke-width="5"
                  :show-text="false"
                  :color="progressColor(node.cpuPercent)"
                />
              </div>

              <div class="resource-row">
                <div class="resource-label">
                  <span>内存</span>
                  <b>{{ memoryText(node.memUsedMb) }} / {{ memoryText(node.memTotalMb) }}</b>
                </div>
                <el-progress
                  :percentage="round(node.memTotalMb ? (node.memUsedMb / node.memTotalMb) * 100 : 0)"
                  :stroke-width="5"
                  :show-text="false"
                  :color="progressColor(node.memTotalMb ? (node.memUsedMb / node.memTotalMb) * 100 : 0)"
                />
              </div>

              <div class="node-stats">
                <div><span>容器</span><b>{{ node.containersRunning || 0 }} / {{ node.containersTotal || 0 }}</b></div>
                <div><span>镜像</span><b>{{ node.images || 0 }}</b></div>
                <div><span>进程</span><b>{{ node.pids || 0 }}</b></div>
                <div><span>网络</span><b>{{ fixed(node.netRxMb) }} / {{ fixed(node.netTxMb) }} MB</b></div>
              </div>

              <div v-if="node.error" class="node-error">
                <AppIcon name="shield" :size="13" />
                <span>{{ node.error }}</span>
              </div>
            </article>
          </div>
        </section>

        <aside class="side-column">
          <section class="surface panel alerts-panel">
            <div class="panel-header">
              <div>
                <div class="panel-title">告警与事件</div>
                <div class="panel-desc">节点、GPU 配额与实例状态</div>
              </div>
              <el-tag size="small" :type="alerts.some((a) => a.level === 'critical') ? 'danger' : 'info'" effect="light">
                {{ alerts.length }} 条
              </el-tag>
            </div>

            <div class="alert-list">
              <div v-for="(alert, index) in alerts" :key="index" class="alert-item" :class="'level-' + alert.level">
                <div class="alert-icon"><AppIcon :name="alertIcon(alert.level)" :size="16" /></div>
                <div class="alert-main">
                  <div class="alert-title">
                    <b>{{ alert.title }}</b>
                    <el-tag size="small" :type="alertType(alert.level)" effect="light">{{ alertLabel(alert.level) }}</el-tag>
                  </div>
                  <p>{{ alert.message }}</p>
                  <span v-if="alert.target" class="alert-target">{{ alert.target }}</span>
                </div>
              </div>
            </div>
          </section>

          <section class="surface panel orders-panel">
            <div class="panel-title">实例状态</div>
            <div class="order-grid">
              <div><span>运行中</span><b class="text-success">{{ cluster.orderRunning || 0 }}</b></div>
              <div><span>已停止</span><b>{{ cluster.orderStopped || 0 }}</b></div>
              <div><span>创建中</span><b class="text-warning">{{ cluster.orderProvisioning || 0 }}</b></div>
              <div><span>在售套餐</span><b>{{ cluster.planTotal || 0 }}</b></div>
            </div>
            <el-button class="orders-btn" @click="router.push('/admin/orders')">查看全部订单</el-button>
          </section>
        </aside>
      </div>

      <p class="footer-note">
        监控数据为实时快照，不保留历史曲线。生产环境可将采样结果写入 Prometheus / ClickHouse 后扩展趋势图与告警通知。
      </p>
    </template>
  </div>
</template>

<style scoped>
.refresh-control {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: 0 4px;
}

.refresh-hint {
  color: var(--ink-400);
  font-size: 11.5px;
  white-space: nowrap;
  min-width: 68px;
}

.monitor-meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  margin: -4px 2px 14px;
  color: var(--ink-500);
  font-size: 11.5px;
}

.monitor-meta > span:first-child {
  display: flex;
  align-items: center;
  gap: 7px;
}

.live-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 4px rgba(34, 197, 94, 0.12);
}

.meta-note {
  color: var(--ink-400);
}

.cluster-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 16px;
}

.metric-card {
  padding: 18px 20px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: 14px;
  box-shadow: var(--shadow-sm);
}

.metric-head {
  display: flex;
  align-items: flex-start;
  gap: 11px;
  margin-bottom: 15px;
}

.metric-icon {
  width: 40px;
  height: 40px;
  border-radius: 11px;
  display: grid;
  place-items: center;
  flex: none;
}

.tone-blue {
  color: #1d4ed8;
  background: #eff6ff;
}

.tone-green {
  color: #15803d;
  background: #ecfdf5;
}

.tone-violet {
  color: #6d28d9;
  background: #f5f3ff;
}

.tone-amber {
  color: #b45309;
  background: #fffbeb;
}

.metric-label {
  display: block;
  color: var(--ink-500);
  font-size: 11.5px;
}

.metric-value {
  display: block;
  margin-top: 3px;
  color: var(--ink-900);
  font-size: 24px;
  line-height: 1.2;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  letter-spacing: -0.02em;
}

.metric-tag {
  margin-left: auto;
  flex: none;
}

.metric-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-top: 9px;
  color: var(--ink-400);
  font-size: 10.8px;
}

.monitor-layout {
  display: grid;
  grid-template-columns: minmax(0, 1.7fr) minmax(300px, 0.72fr);
  gap: 18px;
  margin-top: 18px;
}

.nodes-panel {
  min-width: 0;
}

.node-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(310px, 1fr));
  gap: 14px;
}

.node-card {
  padding: 16px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: linear-gradient(180deg, #fff, #fbfdff);
}

.node-card.has-error {
  border-color: #fecaca;
}

.node-head {
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px;
}

.node-title {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
  min-width: 0;
}

.node-title b {
  color: var(--ink-900);
  font-size: 13.5px;
  font-weight: 650;
}

.node-id {
  color: var(--ink-400);
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 10.5px;
}

.node-version {
  color: var(--ink-400);
  font-size: 10px;
  white-space: nowrap;
  padding-top: 3px;
}

.gpu-line {
  margin-top: 14px;
  padding: 11px 12px;
  border-radius: 9px;
  background: #f8fafc;
  border: 1px solid #f1f5f9;
}

.gpu-line-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 8px;
  color: var(--ink-600);
  font-size: 11.5px;
}

.gpu-line-head span {
  display: flex;
  align-items: center;
  gap: 5px;
}

.gpu-line-head b {
  color: var(--ink-800);
  font-size: 11.5px;
  font-weight: 600;
}

.resource-row {
  margin-top: 12px;
}

.resource-label {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
  color: var(--ink-500);
  font-size: 11px;
}

.resource-label b {
  color: var(--ink-700);
  font-size: 11px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.node-stats {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
  margin-top: 14px;
  padding-top: 12px;
  border-top: 1px solid var(--line-soft);
}

.node-stats div {
  min-width: 0;
}

.node-stats span {
  display: block;
  color: var(--ink-400);
  font-size: 9.8px;
}

.node-stats b {
  display: block;
  margin-top: 2px;
  color: var(--ink-700);
  font-size: 11px;
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.node-error {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  margin-top: 11px;
  padding-top: 10px;
  border-top: 1px dashed #fecaca;
  color: var(--danger);
  font-size: 10.8px;
  line-height: 1.5;
}

.side-column {
  display: flex;
  flex-direction: column;
  gap: 18px;
  min-width: 0;
}

.alerts-panel {
  flex: 1;
}

.alert-list {
  display: flex;
  flex-direction: column;
  gap: 10px;
  max-height: 520px;
  overflow-y: auto;
  padding-right: 2px;
}

.alert-item {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  padding: 11px 12px;
  border-radius: 10px;
  border: 1px solid var(--line-soft);
  background: #fbfdff;
}

.alert-item.level-critical {
  border-color: #fecaca;
  background: #fff5f5;
}

.alert-item.level-warning {
  border-color: #fde68a;
  background: #fffbeb;
}

.alert-item.level-info {
  border-color: #dbeafe;
  background: #f8fbff;
}

.alert-icon {
  width: 28px;
  height: 28px;
  border-radius: 8px;
  display: grid;
  place-items: center;
  flex: none;
  background: #fff;
  color: var(--ink-500);
  border: 1px solid rgba(148, 163, 184, 0.18);
}

.level-critical .alert-icon {
  color: var(--danger);
}

.level-warning .alert-icon {
  color: #b45309;
}

.level-info .alert-icon {
  color: #1d4ed8;
}

.alert-main {
  min-width: 0;
}

.alert-title {
  display: flex;
  align-items: center;
  gap: 7px;
  flex-wrap: wrap;
}

.alert-title b {
  color: var(--ink-800);
  font-size: 12px;
  font-weight: 600;
}

.alert-main p {
  margin: 3px 0 0;
  color: var(--ink-500);
  font-size: 11px;
  line-height: 1.55;
  word-break: break-word;
}

.alert-target {
  display: inline-block;
  margin-top: 5px;
  padding: 1px 6px;
  border-radius: 4px;
  background: rgba(148, 163, 184, 0.12);
  color: var(--ink-400);
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 9.5px;
}

.orders-panel {
  flex: none;
}

.order-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 12px 16px;
  margin-top: 14px;
}

.order-grid span {
  display: block;
  color: var(--ink-400);
  font-size: 10.5px;
}

.order-grid b {
  display: block;
  margin-top: 2px;
  color: var(--ink-900);
  font-size: 19px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}

.text-success {
  color: var(--success) !important;
}

.text-warning {
  color: var(--warning) !important;
}

.orders-btn {
  width: 100%;
  margin-top: 14px;
}

.footer-note {
  margin: 20px 2px 0;
  color: var(--ink-400);
  font-size: 10.8px;
  line-height: 1.6;
}

@media (max-width: 1200px) {
  .cluster-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .monitor-layout {
    grid-template-columns: 1fr;
  }
  .side-column {
    display: grid;
    grid-template-columns: 1.3fr 0.7fr;
    align-items: start;
  }
  .alert-list {
    max-height: 360px;
  }
}

@media (max-width: 760px) {
  .monitor-meta {
    flex-direction: column;
    align-items: flex-start;
    gap: 4px;
  }
  .meta-note {
    display: none;
  }
  .cluster-grid {
    grid-template-columns: 1fr;
  }
  .side-column {
    grid-template-columns: 1fr;
  }
  .node-grid {
    grid-template-columns: 1fr;
  }
  .refresh-hint {
    display: none;
  }
}
</style>
