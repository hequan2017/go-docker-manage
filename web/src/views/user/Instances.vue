<script setup>
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import LogDialog from '../../components/LogDialog.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatsDialog from '../../components/StatsDialog.vue'
import StatusTag from '../../components/StatusTag.vue'
import { orderApi } from '../../api'
import { durationText, memoryText, money, orderStatusOptions } from '../../utils/format'
import { useWalletStore } from '../../store/wallet'

const router = useRouter()
const wallet = useWalletStore()
const statusOptions = orderStatusOptions()

const orders = ref([])
const total = ref(0)
const loading = ref(false)
const loadError = ref('')
const statusFilter = ref('')
const page = ref(1)
const pageSize = ref(10)
const actionLoading = ref('')

const logVisible = ref(false)
const statsVisible = ref(false)
const activeOrder = ref(null)

const releaseVisible = ref(false)
const releaseOrder = ref(null)
const releasing = ref(false)
const releaseResult = ref(null)

const logTitle = computed(() =>
  activeOrder.value ? '实例日志 · ' + (activeOrder.value.name || activeOrder.value.orderNo) : '实例日志',
)
const statsTitle = computed(() =>
  activeOrder.value ? '资源监控 · ' + (activeOrder.value.name || activeOrder.value.orderNo) : '资源监控',
)

const settlement = computed(() => {
  const order = releaseOrder.value
  if (!order) return null
  const usedSeconds = Number(order.usedSeconds || 0)
  const billHours = Math.max(1, Math.ceil(usedSeconds / 3600))
  const price = Number(order.pricePerHourCents || 0)
  const due = billHours * price
  const prepaid = Number(order.prepaidCents || price)
  const diff = prepaid - due
  return {
    usedSeconds,
    billHours,
    due,
    prepaid,
    refund: Math.max(diff, 0),
    extra: Math.max(-diff, 0),
  }
})

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const params = {
      limit: pageSize.value,
      offset: (page.value - 1) * pageSize.value,
    }
    if (statusFilter.value) params.status = statusFilter.value
    const result = await orderApi.list(params)
    orders.value = Array.isArray(result?.items) ? result.items : []
    total.value = Number(result?.total || 0)
  } catch (error) {
    loadError.value = error?.bizMessage || '实例列表加载失败'
    orders.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

function changeStatus() {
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

async function togglePower(row, action) {
  actionLoading.value = row.id + ':' + action
  try {
    await (action === 'start' ? orderApi.start(row.id) : orderApi.stop(row.id))
    ElMessage.success(action === 'start' ? '实例已启动，开始计费' : '实例已停止，暂停计费')
    await load()
  } catch (error) {
    load()
  } finally {
    actionLoading.value = ''
  }
}

function openLogs(row) {
  activeOrder.value = row
  logVisible.value = true
}

function openStats(row) {
  activeOrder.value = row
  statsVisible.value = true
}

function logFetcher(tail) {
  if (!activeOrder.value) return Promise.resolve('')
  return orderApi.logs(activeOrder.value.id, tail)
}

function statsFetcher() {
  if (!activeOrder.value) return Promise.resolve(null)
  return orderApi.stats(activeOrder.value.id)
}

function openRelease(row) {
  releaseOrder.value = row
  releaseResult.value = null
  releaseVisible.value = true
}

async function confirmRelease() {
  if (!releaseOrder.value) return
  releasing.value = true
  try {
    const result = await orderApi.release(releaseOrder.value.id)
    releaseResult.value = result || {}
    wallet.refresh().catch(() => {})
    await load()
  } catch (error) {
    const message = error?.bizMessage || '释放失败'
    ElMessage.error(message)
    if (message.includes('余额')) {
      try {
        await ElMessageBox.confirm('结算需要补扣费用，但当前余额不足，是否前往充值？', '余额不足', {
          confirmButtonText: '去充值',
          cancelButtonText: '取消',
          type: 'warning',
        })
        releaseVisible.value = false
        router.push('/wallet')
      } catch (cancel) {}
    }
  } finally {
    releasing.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="我的实例" subtitle="管理已创建的 GPU 实例，停止后暂停计费，释放时自动结算。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" @click="router.push('/market')">部署新实例</el-button>
    </PageHeader>

    <section class="surface panel">
      <div class="toolbar">
        <el-radio-group v-model="statusFilter" size="default" @change="changeStatus">
          <el-radio-button value="">全部</el-radio-button>
          <el-radio-button v-for="item in statusOptions" :key="item.value" :value="item.value">
            {{ item.label }}
          </el-radio-button>
        </el-radio-group>
        <div class="spacer" />
        <span class="muted small">共 {{ total }} 个实例</span>
      </div>

      <el-table v-loading="loading" :data="orders" row-key="id">
        <el-table-column label="实例" min-width="170">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name || '未命名实例' }}</div>
            <div class="cell-sub mono order-no" :title="row.orderNo">{{ row.orderNo }}</div>
          </template>
        </el-table-column>

        <el-table-column label="套餐 / 规格" min-width="170">
          <template #default="{ row }">
            <div class="cell-main">{{ row.planName }}</div>
            <div class="cell-sub">
              {{ row.gpuModel }} × {{ row.gpuCount }} · {{ row.cpuCores }} 核 · {{ memoryText(row.memoryMb) }}
            </div>
          </template>
        </el-table-column>

        <el-table-column label="状态" width="92">
          <template #default="{ row }">
            <StatusTag kind="order" :value="row.status" />
          </template>
        </el-table-column>

        <el-table-column label="节点" min-width="125">
          <template #default="{ row }">
            <div class="node-cell">
              <AppIcon name="server" :size="14" />
              <span>{{ row.nodeName || '—' }}</span>
            </div>
          </template>
        </el-table-column>

        <el-table-column label="计费 / 已用" width="150">
          <template #default="{ row }">
            <div class="cell-main">{{ money(row.pricePerHourCents) }} / 小时</div>
            <div class="cell-sub">
              预扣 {{ money(row.prepaidCents) }} · 已用 {{ durationText(row.usedSeconds) }}
            </div>
          </template>
        </el-table-column>

        <el-table-column label="创建时间" width="150" prop="createdAt" />

        <el-table-column label="操作" width="240" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button
                v-if="row.status === 'stopped'"
                link
                type="primary"
                :loading="actionLoading === row.id + ':start'"
                @click="togglePower(row, 'start')"
              >
                启动
              </el-button>
              <el-button
                v-else-if="row.status === 'running'"
                link
                type="warning"
                :loading="actionLoading === row.id + ':stop'"
                @click="togglePower(row, 'stop')"
              >
                停止
              </el-button>
              <el-button
                link
                type="primary"
                :disabled="row.status === 'closed' || row.status === 'failed'"
                @click="openLogs(row)"
              >
                日志
              </el-button>
              <el-button
                link
                type="primary"
                :disabled="row.status === 'closed' || row.status === 'failed'"
                @click="openStats(row)"
              >
                监控
              </el-button>
              <el-button
                v-if="row.status === 'running' || row.status === 'stopped'"
                link
                type="danger"
                @click="openRelease(row)"
              >
                释放
              </el-button>
            </div>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || '还没有 GPU 实例，去市场选择套餐开始部署' "
              :image-size="96"
            >
              <el-button v-if="loadError" @click="load">重新加载</el-button>
              <el-button v-else type="primary" @click="router.push('/market')">去 GPU 市场</el-button>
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

    <LogDialog v-model="logVisible" :title="logTitle" :fetcher="logFetcher" />
    <StatsDialog v-model="statsVisible" :title="statsTitle" :fetcher="statsFetcher" />

    <el-dialog v-model="releaseVisible" title="释放实例并结算" width="min(560px, 92vw)" destroy-on-close>
      <template v-if="!releaseResult && releaseOrder && settlement">
        <el-alert
          type="warning"
          :closable="false"
          show-icon
          title="释放后容器与 GPU 配额将被回收，实例数据不可恢复"
          class="release-alert"
        />

        <div class="settle-head">
          <div>
            <div class="settle-name">{{ releaseOrder.name || releaseOrder.planName }}</div>
            <div class="cell-sub mono">{{ releaseOrder.orderNo }} · {{ releaseOrder.nodeName }}</div>
          </div>
          <StatusTag kind="order" :value="releaseOrder.status" />
        </div>

        <el-descriptions :column="2" border size="small" class="settle-desc">
          <el-descriptions-item label="已用时长">{{ durationText(settlement.usedSeconds) }}</el-descriptions-item>
          <el-descriptions-item label="计费小时">{{ settlement.billHours }} 小时</el-descriptions-item>
          <el-descriptions-item label="应付金额">{{ money(settlement.due) }}</el-descriptions-item>
          <el-descriptions-item label="已预扣">{{ money(settlement.prepaid) }}</el-descriptions-item>
        </el-descriptions>

        <div class="settle-result">
          <span>{{ settlement.refund > 0 ? '预计退款' : '预计补扣' }}</span>
          <strong :class="settlement.refund > 0 ? 'amount-positive' : 'amount-negative'">
            {{ money(settlement.refund > 0 ? settlement.refund : settlement.extra) }}
          </strong>
        </div>
        <p class="settle-hint">按实际使用秒数向上取整到小时、最低 1 小时结算，最终金额以服务端为准。</p>
      </template>

      <template v-else-if="releaseResult">
        <el-result icon="success" title="实例已释放" :sub-title="releaseOrder?.name || ''">
          <template #extra>
            <el-alert
              v-if="releaseResult.warning"
              type="warning"
              :closable="false"
              show-icon
              :title="releaseResult.warning"
              class="release-warning"
            />
            <div class="result-lines">
              <div>
                <span>退款金额</span>
                <b class="amount-positive">{{ money(releaseResult.refundCents || 0) }}</b>
              </div>
              <div>
                <span>补扣金额</span>
                <b :class="Number(releaseResult.extraCents || 0) > 0 ? 'amount-negative' : 'muted'">
                  {{ money(releaseResult.extraCents || 0) }}
                </b>
              </div>
            </div>
          </template>
        </el-result>
      </template>

      <template #footer>
        <template v-if="!releaseResult">
          <el-button @click="releaseVisible = false">取消</el-button>
          <el-button type="danger" :loading="releasing" @click="confirmRelease">确认释放</el-button>
        </template>
        <el-button v-else type="primary" @click="releaseVisible = false">完成</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.cell-main {
  color: var(--ink-900);
  font-weight: 500;
  font-size: 13px;
  line-height: 1.5;
}

.cell-sub {
  margin-top: 3px;
  color: var(--ink-400);
  font-size: 11.5px;
  line-height: 1.4;
}

.node-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ink-600);
  font-size: 12.5px;
  min-width: 0;
}

.node-cell span {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.order-no {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-wrap: wrap;
}

.release-alert {
  margin-bottom: 16px;
}

.settle-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 14px 16px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid var(--line-soft);
}

.settle-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--ink-900);
}

.settle-desc {
  margin-top: 16px;
}

.settle-result {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 16px;
  padding: 14px 16px;
  border-radius: 10px;
  background: #f8fafc;
  color: var(--ink-600);
  font-size: 13px;
}

.settle-result strong {
  font-size: 20px;
}

.settle-hint {
  margin-top: 12px;
  color: var(--ink-400);
  font-size: 11.5px;
  line-height: 1.6;
}

.release-warning {
  margin: 0 0 14px;
  text-align: left;
}

.result-lines {
  display: flex;
  gap: 40px;
  justify-content: center;
  padding: 6px 0;
}

.result-lines span {
  display: block;
  color: var(--ink-500);
  font-size: 12px;
  margin-bottom: 4px;
}

.result-lines b {
  font-size: 20px;
}
</style>
