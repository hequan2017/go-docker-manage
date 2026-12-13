<script setup>
import { computed, onMounted, ref } from 'vue'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import { asList } from '../utils/data'
import { formatDateTime, money, signedMoney } from '../utils/format'

const loading = ref(false)
const orders = ref([])
const loadError = ref('')
const limit = ref(100)
const keyword = ref('')

// 控制面 /api/admin/orders 只返回会话扣费（type=consume）流水，字段固定为：
// id / userId / username / sessionId / sessionNo / amountCents / balanceAfterCents / remark / createdAt。
function normalizeOrder(order) {
  const userId = order.userId
  const sessionId = order.sessionId
  return {
    id: order.id,
    no: order.orderNo || order.tradeNo || (order.id !== undefined && order.id !== null ? '#' + order.id : '—'),
    user:
      order.username ||
      order.userName ||
      (userId !== undefined && userId !== null ? '用户 #' + userId : '—'),
    session:
      order.sessionNo ||
      (sessionId !== undefined && sessionId !== null ? '会话 #' + sessionId : '—'),
    amountCents: Number(order.amountCents ?? order.amount ?? 0),
    balanceAfterCents:
      order.balanceAfterCents !== undefined && order.balanceAfterCents !== null
        ? Number(order.balanceAfterCents)
        : null,
    remark: order.remark || order.note || order.description || '—',
    time: order.createdAt || order.createTime || order.time || order.payTime,
  }
}

const normalized = computed(() => orders.value.map(normalizeOrder))

const filtered = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  if (!key) return normalized.value
  return normalized.value.filter((item) => {
    const haystack = [item.no, item.user, item.session, item.remark]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return haystack.includes(key)
  })
})

const summary = computed(() => {
  let consumeCents = 0
  for (const item of filtered.value) consumeCents += Math.abs(item.amountCents)
  return { rows: filtered.value.length, consumeCents }
})

function amountClass(amount) {
  return Number(amount) < 0 ? 'amount-negative' : 'amount-positive'
}

async function load() {
  if (loading.value) return
  loading.value = true
  loadError.value = ''
  try {
    orders.value = asList(await adminApi.orders(limit.value))
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    loadError.value = '计费流水加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    loading.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader
      title="计费流水"
      subtitle="控制面只记录会话扣费流水（type=consume）；金额单位为分，页面统一按元展示两位小数"
    >
      <template #actions>
        <el-select v-model="limit" class="limit-select" @change="load">
          <el-option :value="50" label="最近 50 条" />
          <el-option :value="100" label="最近 100 条" />
          <el-option :value="200" label="最近 200 条" />
        </el-select>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-input v-model="keyword" placeholder="搜索流水号 / 用户 / 会话 / 备注" clearable class="search-input">
          <template #prefix>
            <AppIcon name="search" :size="15" />
          </template>
        </el-input>
        <span class="muted small">
          当前 {{ summary.rows }} 条 · 扣费合计 {{ money(summary.consumeCents) }}
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="filtered" style="width: 100%">
        <el-table-column label="时间" min-width="160">
          <template #default="{ row }">
            {{ formatDateTime(row.time, true) }}
          </template>
        </el-table-column>
        <el-table-column label="流水号" min-width="150">
          <template #default="{ row }">
            <span class="mono">{{ row.no }}</span>
          </template>
        </el-table-column>
        <el-table-column label="用户" min-width="130">
          <template #default="{ row }">
            {{ row.user }}
          </template>
        </el-table-column>
        <el-table-column label="会话" min-width="160">
          <template #default="{ row }">
            <span class="mono">{{ row.session }}</span>
          </template>
        </el-table-column>
        <el-table-column label="扣费金额" width="120" align="right">
          <template #default="{ row }">
            <span :class="amountClass(row.amountCents)">{{ signedMoney(row.amountCents) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="扣费后余额" width="130" align="right">
          <template #default="{ row }">
            <span v-if="row.balanceAfterCents !== null" class="money muted">{{ money(row.balanceAfterCents) }}</span>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="备注" min-width="200">
          <template #default="{ row }">
            <span :class="{ muted: row.remark === '—' }">{{ row.remark }}</span>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty description="暂无计费流水" :image-size="80" />
        </template>
      </el-table>
    </section>
  </div>
</template>

<style scoped>
.btn-text {
  margin-left: 6px;
}

.search-input {
  width: 300px;
}

.limit-select {
  width: 132px;
}

@media (max-width: 720px) {
  .search-input {
    width: 100%;
  }
}
</style>
