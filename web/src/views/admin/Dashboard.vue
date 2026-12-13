<script setup>
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { money } from '../../utils/format'

const router = useRouter()
const data = ref(null)
const loading = ref(false)
const loadError = ref('')

const primaryCards = computed(() => {
  const value = data.value || {}
  return [
    {
      label: '累计营收',
      value: money(value.revenueCents),
      sub: '今日 ' + money(value.todayRevenueCents),
      icon: 'chart',
      tone: 'indigo',
    },
    {
      label: '运行中实例',
      value: value.runningOrders ?? 0,
      sub: '累计订单 ' + (value.orderTotal ?? 0),
      icon: 'orders',
      tone: 'green',
    },
    {
      label: '注册用户',
      value: value.userTotal ?? 0,
      sub: '含管理员账号',
      icon: 'users',
      tone: 'blue',
    },
    {
      label: 'GPU 套餐',
      value: value.planTotal ?? 0,
      sub: '节点 ' + (value.nodeTotal ?? 0) + ' 台',
      icon: 'plans',
      tone: 'violet',
    },
  ]
})

const secondaryCards = computed(() => {
  const value = data.value || {}
  return [
    {
      label: '节点健康',
      value: (value.nodeHealthy ?? 0) + ' / ' + (value.nodeTotal ?? 0),
      icon: 'server',
    },
    {
      label: '运行容器',
      value: (value.containerRunning ?? 0) + ' / ' + (value.containerTotal ?? 0),
      icon: 'containers',
    },
    {
      label: '镜像总数',
      value: value.imageTotal ?? 0,
      icon: 'images',
    },
    {
      label: '今日营收',
      value: money(value.todayRevenueCents),
      icon: 'wallet',
    },
  ]
})

const nodes = computed(() => (Array.isArray(data.value?.nodes) ? data.value.nodes : []))

function usagePercent(row) {
  const total = Number(row.containers || 0)
  if (!total) return 0
  return Math.min(100, Math.round((Number(row.running || 0) / total) * 100))
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    data.value = await adminApi.dashboard()
  } catch (error) {
    loadError.value = error?.bizMessage || '总览数据加载失败'
    data.value = null
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="管理总览" subtitle="平台用户、GPU 资源与营收的实时概览。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新数据</span>
      </el-button>
      <el-button type="primary" @click="router.push('/admin/plans')">管理套餐</el-button>
    </PageHeader>

    <div v-if="loadError && !data" class="surface empty-wrap">
      <el-empty :description="loadError">
        <el-button type="primary" @click="load">重新加载</el-button>
      </el-empty>
    </div>

    <template v-else>
      <section v-loading="loading" class="metric-primary">
        <article v-for="card in primaryCards" :key="card.label" class="metric-card">
          <div class="metric-icon" :class="'tone-' + card.tone">
            <AppIcon :name="card.icon" :size="20" />
          </div>
          <div class="metric-info">
            <span class="metric-label">{{ card.label }}</span>
            <b class="metric-value">{{ card.value }}</b>
            <span class="metric-sub">{{ card.sub }}</span>
          </div>
        </article>
      </section>

      <section class="metric-secondary">
        <article v-for="card in secondaryCards" :key="card.label" class="mini-card">
          <div class="mini-label">
            <AppIcon :name="card.icon" :size="15" />
            <span>{{ card.label }}</span>
          </div>
          <b>{{ card.value }}</b>
        </article>
      </section>

      <div class="content-grid">
        <section class="surface panel node-panel">
          <div class="panel-header">
            <div>
              <div class="panel-title">节点资源</div>
              <div class="panel-desc">GPU 配置、容器与镜像分布，以及节点健康状态</div>
            </div>
            <el-button link type="primary" @click="router.push('/admin/nodes')">节点管理</el-button>
          </div>

          <el-table v-loading="loading" :data="nodes" row-key="id">
            <el-table-column label="节点" min-width="130">
              <template #default="{ row }">
                <div class="node-name">{{ row.name }}</div>
                <div class="node-id mono">#{{ row.id }}</div>
              </template>
            </el-table-column>
            <el-table-column label="GPU 配置" min-width="130">
              <template #default="{ row }">
                <div class="gpu-cell">
                  <AppIcon name="chip" :size="14" />
                  <span>{{ row.gpuModel || '未配置' }} × {{ row.gpuCount || 0 }}</span>
                </div>
              </template>
            </el-table-column>
            <el-table-column label="容器" min-width="130">
              <template #default="{ row }">
                <div class="container-cell">
                  <span>{{ row.running || 0 }} / {{ row.containers || 0 }} 运行</span>
                  <el-progress
                    :percentage="usagePercent(row)"
                    :stroke-width="5"
                    :show-text="false"
                    color="#2563eb"
                  />
                </div>
              </template>
            </el-table-column>
            <el-table-column label="镜像" width="66">
              <template #default="{ row }">{{ row.images || 0 }}</template>
            </el-table-column>
            <el-table-column label="健康状态" width="90">
              <template #default="{ row }">
                <StatusTag kind="node" :value="row.status" />
              </template>
            </el-table-column>
            <el-table-column label="异常信息" min-width="160">
              <template #default="{ row }">
                <el-tooltip v-if="row.error" :content="row.error" placement="top">
                  <span class="error-text">{{ row.error }}</span>
                </el-tooltip>
                <span v-else class="muted">—</span>
              </template>
            </el-table-column>

            <template #empty>
              <div class="empty-wrap">
                <el-empty description="还没有 GPU 节点，先添加节点后再创建套餐" :image-size="92">
                  <el-button type="primary" @click="router.push('/admin/nodes')">添加节点</el-button>
                </el-empty>
              </div>
            </template>
          </el-table>
        </section>

        <section class="side-column">
          <div class="surface panel quick-panel">
            <div class="panel-title">快捷操作</div>
            <div class="quick-links">
              <button type="button" @click="router.push('/admin/monitor')">
                <span class="quick-icon"><AppIcon name="chart" :size="17" /></span>
                <span><b>实时监控中心</b><em>CPU / 内存 / GPU 配额</em></span>
              </button>
              <button type="button" @click="router.push('/admin/nodes')">
                <span class="quick-icon"><AppIcon name="nodes" :size="17" /></span>
                <span><b>新增 GPU 节点</b><em>接入 Docker API</em></span>
              </button>
              <button type="button" @click="router.push('/admin/plans')">
                <span class="quick-icon"><AppIcon name="plans" :size="17" /></span>
                <span><b>上架 GPU 套餐</b><em>绑定节点与库存</em></span>
              </button>
              <button type="button" @click="router.push('/admin/users')">
                <span class="quick-icon"><AppIcon name="users" :size="17" /></span>
                <span><b>管理平台用户</b><em>角色、状态与余额</em></span>
              </button>
              <button type="button" @click="router.push('/admin/orders')">
                <span class="quick-icon"><AppIcon name="orders" :size="17" /></span>
                <span><b>查看全部订单</b><em>筛选与强制释放</em></span>
              </button>
            </div>
          </div>

          <div class="surface panel health-panel">
            <div class="panel-title">平台状态</div>
            <div class="health-line">
              <span>节点健康率</span>
              <b>
                {{
                  data && data.nodeTotal
                    ? Math.round((data.nodeHealthy / data.nodeTotal) * 100) + '%'
                    : '—'
                }}
              </b>
            </div>
            <el-progress
              :percentage="data && data.nodeTotal ? Math.round((data.nodeHealthy / data.nodeTotal) * 100) : 0"
              :stroke-width="8"
              :show-text="false"
              color="#16a34a"
            />
            <p class="health-note">健康状态由节点 Docker API 心跳检查得出，可在节点管理中手动执行检查。</p>
          </div>
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
.metric-primary {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 16px;
}

.metric-card {
  display: flex;
  align-items: flex-start;
  gap: 14px;
  padding: 20px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: 14px;
  box-shadow: var(--shadow-sm);
}

.metric-icon {
  width: 42px;
  height: 42px;
  border-radius: 11px;
  display: grid;
  place-items: center;
  flex: none;
}

.tone-indigo {
  color: #4338ca;
  background: #eef2ff;
}

.tone-green {
  color: #15803d;
  background: #ecfdf5;
}

.tone-blue {
  color: #1d4ed8;
  background: #eff6ff;
}

.tone-violet {
  color: #6d28d9;
  background: #f5f3ff;
}

.metric-info {
  min-width: 0;
}

.metric-label {
  display: block;
  color: var(--ink-500);
  font-size: 12px;
}

.metric-value {
  display: block;
  margin-top: 6px;
  color: var(--ink-900);
  font-size: 25px;
  font-weight: 700;
  letter-spacing: -0.02em;
  line-height: 1.15;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.metric-sub {
  display: block;
  margin-top: 4px;
  color: var(--ink-400);
  font-size: 11px;
}

.metric-secondary {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 16px;
  margin-top: 16px;
}

.mini-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding: 14px 18px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: 12px;
}

.mini-label {
  display: flex;
  align-items: center;
  gap: 7px;
  color: var(--ink-500);
  font-size: 12px;
}

.mini-card b {
  color: var(--ink-900);
  font-size: 17px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.content-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.65fr) minmax(280px, 0.75fr);
  gap: 18px;
  margin-top: 18px;
}

.node-panel {
  min-width: 0;
}

.node-name {
  color: var(--ink-900);
  font-weight: 600;
  font-size: 13px;
}

.node-id {
  margin-top: 2px;
  color: var(--ink-400);
}

.gpu-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ink-700);
  font-size: 12.5px;
}

.container-cell {
  display: flex;
  flex-direction: column;
  gap: 5px;
  color: var(--ink-600);
  font-size: 12px;
}

.error-text {
  display: inline-block;
  max-width: 100%;
  color: var(--danger);
  font-size: 12px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.side-column {
  display: flex;
  flex-direction: column;
  gap: 18px;
}

.quick-links {
  display: grid;
  gap: 8px;
  margin-top: 14px;
}

.quick-links button {
  display: flex;
  align-items: center;
  gap: 11px;
  padding: 11px 12px;
  border: 1px solid var(--line-soft);
  border-radius: 10px;
  background: #f8fafc;
  cursor: pointer;
  text-align: left;
  transition: all 0.15s ease;
}

.quick-links button:hover {
  border-color: #c7d2fe;
  background: #f5f8ff;
}

.quick-icon {
  width: 34px;
  height: 34px;
  border-radius: 9px;
  display: grid;
  place-items: center;
  background: #eef2ff;
  color: #4f46e5;
  flex: none;
}

.quick-links b {
  display: block;
  color: var(--ink-800);
  font-size: 12.5px;
  font-weight: 600;
}

.quick-links em {
  display: block;
  margin-top: 2px;
  color: var(--ink-400);
  font-size: 11px;
  font-style: normal;
}

.health-line {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin: 16px 0 8px;
  color: var(--ink-500);
  font-size: 12px;
}

.health-line b {
  color: var(--ink-900);
  font-size: 15px;
  font-variant-numeric: tabular-nums;
}

.health-note {
  margin-top: 12px;
  color: var(--ink-400);
  font-size: 11px;
  line-height: 1.6;
}

@media (max-width: 1200px) {
  .metric-primary,
  .metric-secondary {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .content-grid {
    grid-template-columns: 1fr;
  }
  .side-column {
    display: grid;
    grid-template-columns: 1fr 1fr;
  }
}

@media (max-width: 700px) {
  .metric-primary,
  .metric-secondary {
    grid-template-columns: 1fr;
  }
  .side-column {
    grid-template-columns: 1fr;
  }
  .metric-card {
    padding: 16px;
  }
}
</style>
