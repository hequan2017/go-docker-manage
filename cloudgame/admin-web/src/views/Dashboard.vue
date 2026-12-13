<script setup>
import { computed, onMounted, ref } from 'vue'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import TrendChart from '../components/TrendChart.vue'
import { asList, pickNumber, pickValue } from '../utils/data'
import { dateKey, durationText, formatDateTime, money, qualityLabel } from '../utils/format'

const TREND_DAYS = 7

const loading = ref(false)
const loadError = ref('')
const hasLoaded = ref(false)
// stats 接口单独失败时，列表接口仍可能成功；此时 KPI 不能用 0 冒充真实统计。
const statsOk = ref(false)
const rawStats = ref(null)
const sessions = ref([])
const orders = ref([])
const metric = ref('sessions')
const updatedAt = ref('')

// /api/admin/stats 的字段名在契约里只列了含义，这里按候选键兼容取值，避免字段微调导致空白。
const stats = computed(() => {
  const raw = rawStats.value || {}
  return {
    onlineSessions: pickNumber(raw, [
      'onlineSessions',
      'online_sessions',
      'runningSessions',
      'activeSessions',
      'online',
    ]),
    todaySessions: pickNumber(raw, [
      'todaySessions',
      'today_sessions',
      'sessionsToday',
      'todaySessionCount',
    ]),
    todayRevenueCents: pickNumber(raw, [
      'todayRevenueCents',
      'today_revenue_cents',
      'todayRevenue',
      'todayIncomeCents',
      'revenueCents',
    ]),
    userCount: pickNumber(raw, ['userCount', 'user_count', 'totalUsers', 'users']),
    onlineNodes: pickNumber(raw, ['onlineNodes', 'online_nodes', 'nodesOnline', 'healthyNodes']),
    nodeCount: pickNumber(raw, ['nodeCount', 'node_count', 'totalNodes']),
    avgDurationSeconds: pickNumber(raw, [
      'avgDurationSeconds',
      'avg_duration_seconds',
      'avgSessionSeconds',
      'avgDuration',
    ]),
  }
})

const cards = computed(() => {
  const value = stats.value
  const ready = hasLoaded.value && statsOk.value
  return [
    {
      key: 'online',
      label: '在线会话',
      icon: 'sessions',
      tone: 'blue',
      value: ready ? value.onlineSessions + ' 路' : '—',
      hint: '当前正在串流',
    },
    {
      key: 'today',
      label: '今日会话',
      icon: 'clock',
      tone: 'cyan',
      value: ready ? value.todaySessions + ' 次' : '—',
      hint: '今日新建会话数',
    },
    {
      key: 'revenue',
      label: '今日收入',
      icon: 'billing',
      tone: 'green',
      value: ready ? money(value.todayRevenueCents) : '—',
      hint: '按分钟扣费累计',
      accent: true,
    },
    {
      key: 'users',
      label: '用户数',
      icon: 'users',
      tone: 'violet',
      value: ready ? value.userCount + ' 人' : '—',
      hint: '注册用户总数',
    },
    {
      key: 'nodes',
      label: '在线节点',
      icon: 'nodes',
      tone: 'amber',
      value: ready ? value.onlineNodes + ' 个' : '—',
      hint: value.nodeCount ? '共 ' + value.nodeCount + ' 个节点' : '可用于调度的节点',
    },
    {
      key: 'duration',
      label: '平均时长',
      icon: 'sessions',
      tone: 'pink',
      value: ready ? durationText(value.avgDurationSeconds) : '—',
      hint: '今日单会话平均时长',
    },
  ]
})

function trendLabel(key) {
  const text = String(key || '')
  const full = text.match(/(\d{4})-(\d{2})-(\d{2})/)
  if (full) return Number(full[2]) + '/' + Number(full[3])
  const short = text.match(/^(\d{2})-(\d{2})$/)
  if (short) return Number(short[1]) + '/' + Number(short[2])
  return text || '—'
}

// 如果 stats 直接返回了按日趋势就用它，否则用会话/流水列表在本地聚合。
const apiTrend = computed(() => {
  const raw = rawStats.value || {}
  const list = pickValue(raw, ['daily', 'trend', 'last7Days', 'last7days', 'recentDays', 'days'], null)
  if (!Array.isArray(list) || list.length === 0) return null
  return list.slice(-TREND_DAYS).map((item) => {
    const key = pickValue(item, ['date', 'day', 'statDate'], '')
    return {
      date: String(key),
      label: trendLabel(key),
      sessions: pickNumber(item, ['sessions', 'sessionCount', 'count', 'totalSessions']),
      revenueCents: pickNumber(item, ['revenueCents', 'revenue', 'incomeCents', 'amountCents']),
    }
  })
})

const trend = computed(() => {
  if (apiTrend.value) return apiTrend.value

  const days = []
  const now = new Date()
  for (let i = TREND_DAYS - 1; i >= 0; i -= 1) {
    const day = new Date(now.getFullYear(), now.getMonth(), now.getDate() - i)
    const key = dateKey(day)
    days.push({
      key,
      date: key,
      label: day.getMonth() + 1 + '/' + day.getDate(),
      sessions: 0,
      revenueCents: 0,
    })
  }

  const map = new Map(days.map((day) => [day.key, day]))

  for (const session of sessions.value) {
    const day = map.get(dateKey(session.startedAt || session.createdAt))
    if (day) day.sessions += 1
  }

  for (const order of orders.value) {
    const day = map.get(dateKey(order.createdAt || order.createTime || order.time))
    if (!day) continue
    const type = String(order.type || order.kind || 'consume')
    // 收入口径只统计会话扣费；充值和退款不计入营收
    if (type === 'recharge' || type === 'refund') continue
    day.revenueCents += Math.abs(Number(order.amountCents ?? order.amount ?? 0))
  }

  return days
})

const trendTotals = computed(() =>
  trend.value.reduce(
    (acc, item) => ({
      sessions: acc.sessions + (Number(item.sessions) || 0),
      revenueCents: acc.revenueCents + (Number(item.revenueCents) || 0),
    }),
    { sessions: 0, revenueCents: 0 },
  ),
)

function timeValue(value) {
  const time = new Date(value).getTime()
  return Number.isNaN(time) ? 0 : time
}

const recentSessions = computed(() =>
  [...sessions.value]
    .sort((a, b) => timeValue(b.startedAt || b.createdAt) - timeValue(a.startedAt || a.createdAt))
    .slice(0, 5),
)

async function load() {
  if (loading.value) return
  loading.value = true
  loadError.value = ''
  try {
    const results = await Promise.allSettled([
      adminApi.stats(),
      adminApi.sessions(),
      adminApi.orders(200),
    ])
    const [statsResult, sessionsResult, ordersResult] = results

    if (statsResult.status === 'fulfilled') {
      rawStats.value = statsResult.value || {}
      statsOk.value = true
    } else {
      statsOk.value = false
    }
    if (sessionsResult.status === 'fulfilled') sessions.value = asList(sessionsResult.value)
    if (ordersResult.status === 'fulfilled') orders.value = asList(ordersResult.value)

    const failed = results.filter((item) => item.status === 'rejected')
    if (failed.length === results.length) {
      loadError.value = failed[0].reason?.bizMessage || '总览数据加载失败'
    } else if (failed.length > 0) {
      const reasons = failed.map((item) => item.reason?.bizMessage).filter(Boolean)
      loadError.value = '部分数据加载失败' + (reasons.length ? '：' + reasons.join('；') : '')
    }

    hasLoaded.value = true
    updatedAt.value = new Date().toLocaleTimeString('zh-CN', { hour12: false })
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page" v-loading="loading">
    <PageHeader
      title="总览"
      subtitle="云游戏控制面运行概况，数据来自 control :8090"
    >
      <template #actions>
        <span v-if="updatedAt" class="muted small">更新于 {{ updatedAt }}</span>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
      </template>
    </PageHeader>

    <el-alert
      v-if="loadError"
      class="load-alert"
      type="warning"
      :title="loadError"
      show-icon
      :closable="false"
    />

    <section class="kpi-grid">
      <article v-for="card in cards" :key="card.key" class="kpi-card" :class="card.tone">
        <div class="kpi-icon">
          <AppIcon :name="card.icon" :size="20" />
        </div>
        <div class="kpi-body">
          <span class="kpi-label">{{ card.label }}</span>
          <strong class="kpi-value" :class="{ accent: card.accent }">{{ card.value }}</strong>
          <span class="kpi-hint">{{ card.hint }}</span>
        </div>
      </article>
    </section>

    <section class="surface panel chart-panel">
      <div class="panel-header">
        <div>
          <h3 class="panel-title">近 7 日会话与收入</h3>
          <p class="panel-desc">
            会话合计 {{ trendTotals.sessions }} 次 · 收入合计 {{ money(trendTotals.revenueCents) }}
          </p>
        </div>
        <el-radio-group v-model="metric" size="small">
          <el-radio-button value="sessions">会话数</el-radio-button>
          <el-radio-button value="revenue">收入</el-radio-button>
        </el-radio-group>
      </div>
      <TrendChart :items="trend" :metric="metric" />
    </section>

    <section class="surface panel recent-panel">
      <div class="panel-header">
        <div>
          <h3 class="panel-title">最近会话</h3>
          <p class="panel-desc">按开始时间倒序展示最近 5 条，更多请前往会话管理</p>
        </div>
        <router-link to="/sessions" class="link">查看全部</router-link>
      </div>

      <el-table :data="recentSessions" size="default" style="width: 100%">
        <el-table-column label="会话号" min-width="160">
          <template #default="{ row }">
            <span class="mono">{{ row.sessionNo || row.id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="游戏" min-width="130">
          <template #default="{ row }">
            {{ row.gameName || ('游戏 #' + row.gameId) }}
          </template>
        </el-table-column>
        <el-table-column label="状态" width="110">
          <template #default="{ row }">
            <StatusTag kind="session" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="画质" width="100">
          <template #default="{ row }">
            {{ qualityLabel(row.quality) }}
          </template>
        </el-table-column>
        <el-table-column label="时长" width="120">
          <template #default="{ row }">
            {{ durationText(row.usedSeconds) }}
          </template>
        </el-table-column>
        <el-table-column label="开始时间" min-width="150">
          <template #default="{ row }">
            {{ formatDateTime(row.startedAt || row.createdAt) }}
          </template>
        </el-table-column>
        <template #empty>
          <el-empty description="暂无会话数据" :image-size="70" />
        </template>
      </el-table>
    </section>
  </div>
</template>

<style scoped>
.load-alert {
  margin-bottom: 16px;
  border-radius: 10px;
}

.btn-text {
  margin-left: 6px;
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: 14px;
  margin-bottom: 18px;
}

.kpi-card {
  display: flex;
  align-items: flex-start;
  gap: 14px;
  padding: 18px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: var(--radius);
  box-shadow: var(--shadow-sm);
  transition: transform 0.15s ease, box-shadow 0.15s ease;
}

.kpi-card:hover {
  transform: translateY(-1px);
  box-shadow: var(--shadow-md);
}

.kpi-icon {
  width: 40px;
  height: 40px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  flex: none;
}

.kpi-card.blue .kpi-icon {
  color: #2563eb;
  background: #eff6ff;
}

.kpi-card.cyan .kpi-icon {
  color: #0891b2;
  background: #ecfeff;
}

.kpi-card.green .kpi-icon {
  color: #16a34a;
  background: #f0fdf4;
}

.kpi-card.violet .kpi-icon {
  color: #7c3aed;
  background: #f5f3ff;
}

.kpi-card.amber .kpi-icon {
  color: #d97706;
  background: #fffbeb;
}

.kpi-card.pink .kpi-icon {
  color: #db2777;
  background: #fdf2f8;
}

.kpi-body {
  min-width: 0;
}

.kpi-label {
  display: block;
  font-size: 12.5px;
  color: var(--ink-500);
}

.kpi-value {
  display: block;
  margin-top: 6px;
  font-size: 24px;
  line-height: 1.25;
  letter-spacing: -0.02em;
  color: var(--ink-900);
  font-variant-numeric: tabular-nums;
}

.kpi-value.accent {
  color: #16a34a;
}

.kpi-hint {
  display: block;
  margin-top: 5px;
  font-size: 11.5px;
  color: var(--ink-400);
}

.chart-panel {
  margin-bottom: 18px;
}

.recent-panel {
  margin-bottom: 8px;
}

.link {
  color: var(--brand-600);
  font-size: 13px;
}

.link:hover {
  text-decoration: underline;
}

@media (max-width: 720px) {
  .kpi-grid {
    grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
    gap: 10px;
  }
  .kpi-card {
    flex-direction: column;
    gap: 10px;
    padding: 14px;
  }
  .kpi-value {
    font-size: 19px;
  }
}
</style>
