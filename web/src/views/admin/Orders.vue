<script setup>
import { onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { money, orderStatusOptions } from '../../utils/format'

const statusOptions = orderStatusOptions()
const orders = ref([])
const total = ref(0)
const loading = ref(false)
const loadError = ref('')
const statusFilter = ref('')
const keyword = ref('')
const page = ref(1)
const pageSize = ref(10)
const releasingId = ref(0)

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const result = await adminApi.orders({
      status: statusFilter.value || undefined,
      keyword: keyword.value.trim() || undefined,
      page: page.value,
      pageSize: pageSize.value,
    })
    orders.value = Array.isArray(result?.items) ? result.items : []
    total.value = Number(result?.total || 0)
  } catch (error) {
    loadError.value = error?.bizMessage || '订单列表加载失败'
    orders.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

function search() {
  page.value = 1
  load()
}

function changePage(value) {
  page.value = value
  load()
}

function changeSize(value) {
  pageSize.value = value
  page.value = 1
  load()
}

async function forceRelease(row) {
  try {
    await ElMessageBox.confirm(
      '确定强制释放订单「' + (row.orderNo || row.id) + '」吗？该操作会忽略用户余额不足，尽力扣除费用并回收容器。',
      '强制释放实例',
      { confirmButtonText: '强制释放', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  releasingId.value = row.id
  try {
    const result = await adminApi.forceReleaseOrder(row.id)
    const refund = Number(result?.refundCents || 0)
    const extra = Number(result?.extraCents || 0)
    ElMessageBox.alert(
      '退款 ' + money(refund) + '，补扣 ' + money(extra) + '。' +
        (extra > 0 ? '该用户余额可能已被扣减至 0。' : ''),
      '实例已强制释放',
      { confirmButtonText: '知道了', type: 'success' },
    ).catch(() => {})
    await load()
  } catch (error) {
    ElMessage.error(error?.bizMessage || '强制释放失败')
  } finally {
    releasingId.value = 0
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="订单管理" subtitle="查看平台全部 GPU 实例订单，支持按状态筛选与强制释放。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
    </PageHeader>

    <section class="surface panel">
      <div class="toolbar">
        <el-select v-model="statusFilter" placeholder="全部状态" clearable class="status-select" @change="search">
          <el-option v-for="item in statusOptions" :key="item.value" :label="item.label" :value="item.value" />
        </el-select>
        <el-input
          v-model="keyword"
          placeholder="搜索订单号 / 实例名 / 容器 ID"
          clearable
          class="search-input"
          @keyup.enter="search"
          @clear="search"
        >
          <template #prefix><AppIcon name="search" :size="15" /></template>
        </el-input>
        <el-button type="primary" plain @click="search">搜索</el-button>
        <div class="spacer" />
        <span class="muted small">共 {{ total }} 个订单</span>
      </div>

      <el-table v-loading="loading" :data="orders" row-key="id">
        <el-table-column label="订单 / 实例" min-width="180">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name || row.planName }}</div>
            <div class="cell-sub mono">{{ row.orderNo }}</div>
          </template>
        </el-table-column>
        <el-table-column label="用户" width="76">
          <template #default="{ row }">
            <span class="mono">#{{ row.userId }}</span>
          </template>
        </el-table-column>
        <el-table-column label="套餐 / GPU" min-width="170">
          <template #default="{ row }">
            <div class="cell-main">{{ row.planName }}</div>
            <div class="cell-sub">{{ row.gpuModel }} × {{ row.gpuCount }}</div>
          </template>
        </el-table-column>
        <el-table-column label="节点" min-width="105">
          <template #default="{ row }">
            <div class="node-cell">
              <AppIcon name="server" :size="14" />
              <span>{{ row.nodeName || '—' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="92">
          <template #default="{ row }">
            <StatusTag kind="order" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="预扣 / 结算" width="120">
          <template #default="{ row }">
            <div class="cell-main">{{ money(row.prepaidCents) }}</div>
            <div class="cell-sub">结算 {{ money(row.finalCents) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="160" prop="createdAt" />
        <el-table-column label="操作" width="110" fixed="right">
          <template #default="{ row }">
            <el-button
              v-if="row.status !== 'closed' && row.status !== 'failed'"
              link
              type="danger"
              :loading="releasingId === row.id"
              @click="forceRelease(row)"
            >
              强制释放
            </el-button>
            <span v-else class="muted small">已结束</span>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || (statusFilter || keyword ? '没有匹配的订单' : '暂无 GPU 实例订单')"
              :image-size="92"
            >
              <el-button v-if="loadError" @click="load">重新加载</el-button>
            </el-empty>
          </div>
        </template>
      </el-table>

      <el-pagination
        v-if="total > 0"
        :current-page="page"
        :page-size="pageSize"
        :page-sizes="[10, 20, 50]"
        :total="total"
        layout="total, sizes, prev, pager, next"
        background
        @current-change="changePage"
        @size-change="changeSize"
      />
    </section>
  </div>
</template>

<style scoped>
.status-select {
  width: 150px;
}
.search-input {
  width: 300px;
}
.cell-main {
  color: var(--ink-900);
  font-size: 13px;
  font-weight: 500;
  line-height: 1.5;
}
.cell-sub {
  margin-top: 3px;
  color: var(--ink-400);
  font-size: 11.5px;
}
.node-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ink-600);
  font-size: 12.5px;
}
@media (max-width: 700px) {
  .status-select,
  .search-input {
    width: 100%;
  }
}
</style>