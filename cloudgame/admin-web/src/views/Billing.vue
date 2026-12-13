<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import { asPage } from '../utils/data'
import { formatDateTime, money, signedMoney } from '../utils/format'

const loading = ref(false)
const orders = ref([])
const loadError = ref('')
const keyword = ref('')
// 服务端分页：page 从 1 开始，默认 20/页；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let keywordTimer = null
let loadSeq = 0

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

const summary = computed(() => {
  let consumeCents = 0
  for (const item of normalized.value) consumeCents += Math.abs(item.amountCents)
  return { rows: normalized.value.length, total: paging.total, consumeCents }
})

function amountClass(amount) {
  return Number(amount) < 0 ? 'amount-negative' : 'amount-positive'
}

async function load() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const params = { page: paging.page, pageSize: paging.pageSize }
    const key = keyword.value.trim()
    if (key) params.keyword = key
    const data = await adminApi.orders(params)
    if (seq !== loadSeq) return
    const page = asPage(data, paging.pageSize)
    orders.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    if (seq === loadSeq) loadError.value = '计费流水加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

function reloadFromFirstPage() {
  paging.page = 1
  load()
}

function onPageChange(page) {
  if (page === paging.page) return
  paging.page = page
  load()
}

function onPageSizeChange(pageSize) {
  if (pageSize === paging.pageSize) return
  paging.pageSize = pageSize
  paging.page = 1
  load()
}

// 关键字输入做 300ms 防抖；筛选变化后回到第 1 页重新查 total。
watch(keyword, () => {
  if (keywordTimer) clearTimeout(keywordTimer)
  keywordTimer = setTimeout(reloadFromFirstPage, 300)
})

onMounted(load)

onBeforeUnmount(() => {
  if (keywordTimer) clearTimeout(keywordTimer)
})
</script>

<template>
  <div class="page">
    <PageHeader
      title="计费流水"
      subtitle="控制面只记录会话扣费流水（type=consume）；金额单位为分，页面统一按元展示两位小数"
    >
      <template #actions>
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
          共 {{ summary.total }} 条 · 本页 {{ summary.rows }} 条 · 扣费合计
          {{ money(summary.consumeCents) }}
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="normalized" style="width: 100%">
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
          <el-empty
            :description="keyword.trim() ? '当前关键字没有匹配流水' : '暂无计费流水'"
            :image-size="80"
          />
        </template>
      </el-table>

      <ListPager
        :paged="paging.paged"
        :total="paging.total"
        :page="paging.page"
        :page-size="paging.pageSize"
        :disabled="loading"
        @page-change="onPageChange"
        @size-change="onPageSizeChange"
      />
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

@media (max-width: 720px) {
  .search-input {
    width: 100%;
  }
}
</style>
