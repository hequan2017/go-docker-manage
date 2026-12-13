<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asList, asPage } from '../utils/data'
import {
  DEPLOY_ACTION_OPTIONS,
  DEPLOY_STATUS_OPTIONS,
  deployActionMeta,
  formatDateTime,
  imageKindLabel,
  statusMeta,
} from '../utils/format'

// 与文档一致：自动刷新间隔 5 秒；列表走服务端分页，默认 20 条/页。
const REFRESH_INTERVAL = 5000

const tasks = ref([])
const nodes = ref([])
const images = ref([])
const loading = ref(false)
const refreshing = ref(false)
const metaLoading = ref(false)
const refreshFailed = ref(false)
const loadError = ref('')
const statusFilter = ref('')
const nodeFilter = ref('')
const autoRefresh = ref(true)
const lastRefreshedAt = ref(null)
const retryingId = ref(null)
// 服务端分页：page 从 1 开始；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })

let timer = null
// 标记组件是否已卸载：避免首屏加载较慢时，卸载后仍启动自动刷新定时器。
let disposed = false
// 自动刷新请求未结束时用户切换了筛选条件，等本次请求结束后立即补一次。
let pendingReload = false

const statusCounts = computed(() => {
  const map = {}
  for (const task of tasks.value) {
    map[task.status] = (map[task.status] || 0) + 1
  }
  return map
})

const lastRefreshedText = computed(() => {
  if (!lastRefreshedAt.value) return '尚未刷新'
  const text = formatDateTime(lastRefreshedAt.value, true)
  return '最近刷新 ' + (text.split(' ')[1] || text)
})

function taskParams() {
  const params = { page: paging.page, pageSize: paging.pageSize }
  if (statusFilter.value) params.status = statusFilter.value
  if (nodeFilter.value) params.nodeId = nodeFilter.value
  return params
}

// silent 用于 5 秒自动刷新：不弹错误提示，也不覆盖首次加载的骨架状态。
async function fetchTasks({ silent = false } = {}) {
  if (loading.value || refreshing.value) return
  if (silent) refreshing.value = true
  else loading.value = true
  try {
    const data = await adminApi.deployTasks(
      taskParams(),
      silent ? { silent: true } : {},
    )
    const page = asPage(data, paging.pageSize)
    tasks.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
    lastRefreshedAt.value = new Date()
    refreshFailed.value = false
    loadError.value = ''
    syncDetail()
  } catch (error) {
    if (silent) refreshFailed.value = true
    else loadError.value = '部署任务加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    if (silent) refreshing.value = false
    else loading.value = false
    if (!disposed && pendingReload) {
      pendingReload = false
      fetchTasks()
    }
  }
}

// 节点与镜像列表用于筛选和新建任务对话框；失败时保留上一次数据。
async function loadMeta() {
  if (metaLoading.value) return
  metaLoading.value = true
  try {
    const [nodeData, imageData] = await Promise.all([adminApi.nodes(), adminApi.images()])
    nodes.value = asList(nodeData)
    images.value = asList(imageData)
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    metaLoading.value = false
  }
}

async function refreshAll() {
  await Promise.all([fetchTasks(), loadMeta()])
}

function startTimer() {
  stopTimer()
  timer = window.setInterval(() => {
    if (!autoRefresh.value || document.hidden) return
    fetchTasks({ silent: true })
  }, REFRESH_INTERVAL)
}

function stopTimer() {
  if (timer !== null) {
    window.clearInterval(timer)
    timer = null
  }
}

watch(autoRefresh, (value) => {
  if (value) startTimer()
  else stopTimer()
})

watch([statusFilter, nodeFilter], () => {
  // 筛选变化回到第 1 页，total 也按新条件重新统计。
  paging.page = 1
  if (loading.value || refreshing.value) pendingReload = true
  else fetchTasks()
})

function onPageChange(page) {
  if (page === paging.page) return
  paging.page = page
  if (loading.value || refreshing.value) pendingReload = true
  else fetchTasks()
}

function onPageSizeChange(pageSize) {
  if (pageSize === paging.pageSize) return
  paging.pageSize = pageSize
  paging.page = 1
  if (loading.value || refreshing.value) pendingReload = true
  else fetchTasks()
}

onMounted(async () => {
  await refreshAll()
  if (!disposed) startTimer()
})

// 页面离开时停止轮询，避免后台持续请求。
onBeforeUnmount(() => {
  disposed = true
  stopTimer()
})

function nodeNameOf(row) {
  if (row?.nodeName) return row.nodeName
  return row?.nodeId ? '节点 #' + row.nodeId : '—'
}

function imageNameOf(row) {
  if (row?.imageName) return row.imageName
  return row?.imageId ? '镜像 #' + row.imageId : '—'
}

function progressOf(row) {
  const value = Number(row?.progress)
  if (!Number.isFinite(value)) return 0
  return Math.max(0, Math.min(100, Math.round(value)))
}

function progressStatus(row) {
  if (row?.status === 'success') return 'success'
  if (row?.status === 'failed') return 'exception'
  return ''
}

function nodeOptionLabel(node) {
  const region = node.region || '未设区域'
  return node.name + '（' + region + ' · ' + statusMeta('node', node.status).label + '）'
}

function imageOptionLabel(image) {
  const version = image.version ? 'v' + image.version : '未填版本'
  return (
    image.name +
    ' · ' +
    version +
    ' · ' +
    imageKindLabel(image.kind) +
    ' · ' +
    statusMeta('image', image.status).label
  )
}

/* ---------- 新建任务 ---------- */
const dialogVisible = ref(false)
const creating = ref(false)
const createFormRef = ref(null)

function defaultForm() {
  return { nodeId: null, imageId: null, action: 'reinstall' }
}

const form = reactive(defaultForm())

const createRules = {
  nodeId: [{ required: true, message: '请选择目标节点', trigger: 'change' }],
  imageId: [{ required: true, message: '请选择镜像', trigger: 'change' }],
  action: [{ required: true, message: '请选择部署动作', trigger: 'change' }],
}

const selectedNode = computed(
  () => nodes.value.find((node) => node.id === Number(form.nodeId)) || null,
)
const selectedImage = computed(
  () => images.value.find((image) => image.id === Number(form.imageId)) || null,
)

const ACTION_HINTS = {
  reinstall:
    '重装：关机 → 换母盘/重建差分盘 → 开机，由 node-agent 在节点侧执行，通常 1-3 分钟。',
  update: '更新：切换到所选镜像版本，节点回收会话后重新挂载父盘，不改动会话层数据。',
  reset: '重置：会话层软重置（结束进程、清理临时目录、还原注册表），不重装系统。',
}

function openCreate() {
  Object.assign(form, defaultForm())
  dialogVisible.value = true
  nextTick(() => createFormRef.value?.clearValidate())
  // 重新拉一次节点/镜像，确保下线节点与弃用镜像的状态是最新的。
  loadMeta()
}

async function submitCreate() {
  const valid = await createFormRef.value?.validate().catch(() => false)
  if (!valid) return
  if (!nodes.value.length || !images.value.length) {
    ElMessage.warning('暂无可选节点或镜像，请先在对应管理页创建')
    return
  }
  creating.value = true
  try {
    await adminApi.createDeployTask({
      nodeId: Number(form.nodeId),
      imageId: Number(form.imageId),
      action: form.action,
    })
    ElMessage.success('部署任务已创建，等待节点代理执行')
    dialogVisible.value = false
    await fetchTasks()
  } catch (error) {
    // 同一节点已有未完成任务时控制面返回 409，提示由拦截器统一展示
  } finally {
    creating.value = false
  }
}

/* ---------- 详情抽屉 ---------- */
const detailVisible = ref(false)
const detailLoading = ref(false)
const detail = ref(null)

function syncDetail() {
  if (!detailVisible.value || !detail.value) return
  const latest = tasks.value.find((task) => task.id === detail.value.id)
  if (latest) detail.value = { ...detail.value, ...latest }
}

async function openDetail(row) {
  detail.value = { ...row }
  detailVisible.value = true
  detailLoading.value = true
  try {
    const data = await adminApi.deployTask(row.id)
    const task = data && typeof data === 'object' && data.task ? data.task : data
    if (task && typeof task === 'object') detail.value = task
  } catch (error) {
    // 保留列表行数据作为兜底
  } finally {
    detailLoading.value = false
  }
}

/* ---------- 失败重试 ---------- */
async function retry(row) {
  if (!row) return
  try {
    await ElMessageBox.confirm(
      '重试会把任务 #' + row.id + ' 重置为等待中，节点代理会在下一轮轮询时重新执行。确定继续吗？',
      '重试部署任务',
      { confirmButtonText: '重试', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (error) {
    return
  }

  retryingId.value = row.id
  try {
    await adminApi.retryDeployTask(row.id)
    ElMessage.success('任务已重置为等待中')
    await fetchTasks()
    if (detailVisible.value && detail.value?.id === row.id) {
      detail.value = {
        ...detail.value,
        status: 'pending',
        progress: 0,
        message: '等待节点执行',
        startedAt: null,
        finishedAt: null,
      }
    }
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    retryingId.value = null
  }
}
</script>

<template>
  <div class="page">
    <PageHeader
      title="部署任务"
      subtitle="向节点下发重装/更新/重置任务并跟踪进度；页面每 5 秒自动刷新，离开页面后停止轮询"
    >
      <template #actions>
        <el-button :loading="loading" @click="refreshAll">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <AppIcon name="plus" :size="16" />
          <span class="btn-text">新建任务</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-select v-model="statusFilter" placeholder="全部状态" clearable class="filter-select">
          <el-option label="全部状态" value="" />
          <el-option
            v-for="item in DEPLOY_STATUS_OPTIONS"
            :key="item.value"
            :label="item.label"
            :value="item.value"
          />
        </el-select>
        <el-select
          v-model="nodeFilter"
          placeholder="全部节点"
          clearable
          filterable
          class="node-select"
        >
          <el-option label="全部节点" value="" />
          <el-option v-for="node in nodes" :key="node.id" :label="node.name" :value="node.id" />
        </el-select>
        <span class="summary muted small">
          共 {{ paging.total }} 条 · 本页执行中 {{ statusCounts.running || 0 }} · 失败
          {{ statusCounts.failed || 0 }}
        </span>
        <div class="spacer" />
        <span v-if="refreshFailed" class="refresh-warning">自动刷新失败，控制面可能不可用</span>
        <span class="live-state" :class="{ paused: !autoRefresh }">
          <span class="live-dot" />
          {{ refreshing ? '刷新中…' : autoRefresh ? '每 5 秒自动刷新' : '已暂停自动刷新' }}
        </span>
        <el-switch v-model="autoRefresh" size="small" />
        <span class="muted small">{{ lastRefreshedText }}</span>
      </div>

      <el-table v-loading="loading" :data="tasks" style="width: 100%">
        <el-table-column label="任务" width="80">
          <template #default="{ row }">
            <b class="task-id">#{{ row.id }}</b>
          </template>
        </el-table-column>
        <el-table-column label="节点" min-width="110">
          <template #default="{ row }">
            <div class="cell-stack">
              <b>{{ nodeNameOf(row) }}</b>
              <span>节点 ID {{ row.nodeId ?? '—' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="镜像" min-width="150">
          <template #default="{ row }">
            <div class="cell-stack">
              <b>{{ imageNameOf(row) }}</b>
              <span>镜像 ID {{ row.imageId ?? '—' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="动作" width="80">
          <template #default="{ row }">
            <el-tag size="small" effect="light" :type="deployActionMeta(row.action).type">
              {{ deployActionMeta(row.action).label }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <StatusTag kind="deployTask" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="进度" min-width="170">
          <template #default="{ row }">
            <div class="progress-cell">
              <el-progress
                :percentage="progressOf(row)"
                :status="progressStatus(row)"
                :stroke-width="8"
                :striped="row.status === 'running'"
                :striped-flow="row.status === 'running'"
              />
              <span class="message" :title="row.message || ''">{{ row.message || '—' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="140">
          <template #default="{ row }">
            {{ formatDateTime(row.createdAt) }}
          </template>
        </el-table-column>
        <el-table-column label="完成时间" width="140">
          <template #default="{ row }">
            {{ formatDateTime(row.finishedAt) }}
          </template>
        </el-table-column>
        <el-table-column label="操作" width="140" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openDetail(row)">详情</el-button>
              <el-button
                v-if="row.status === 'failed'"
                link
                type="warning"
                :loading="retryingId === row.id"
                @click="retry(row)"
              >
                失败重试
              </el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty
            :description="
              statusFilter || nodeFilter ? '当前筛选条件下没有部署任务' : '暂无部署任务，点击右上角新建'
            "
            :image-size="80"
          />
        </template>
      </el-table>

      <ListPager
        :paged="paging.paged"
        :total="paging.total"
        :page="paging.page"
        :page-size="paging.pageSize"
        :disabled="loading || refreshing"
        @page-change="onPageChange"
        @size-change="onPageSizeChange"
      />
    </section>

    <el-dialog
      v-model="dialogVisible"
      title="新建部署任务"
      width="min(600px, 94vw)"
      destroy-on-close
    >
      <el-form ref="createFormRef" :model="form" :rules="createRules" label-position="top">
        <el-form-item label="目标节点" prop="nodeId">
          <el-select
            v-model="form.nodeId"
            filterable
            placeholder="选择要执行任务的节点"
            class="full-width"
            :loading="metaLoading"
          >
            <el-option
              v-for="node in nodes"
              :key="node.id"
              :label="nodeOptionLabel(node)"
              :value="node.id"
            />
          </el-select>
          <div v-if="!nodes.length" class="hint">暂无可选节点，请先在节点管理中创建。</div>
        </el-form-item>
        <el-form-item label="镜像" prop="imageId">
          <el-select
            v-model="form.imageId"
            filterable
            placeholder="选择要部署的镜像"
            class="full-width"
            :loading="metaLoading"
          >
            <el-option
              v-for="image in images"
              :key="image.id"
              :label="imageOptionLabel(image)"
              :value="image.id"
            />
          </el-select>
          <div v-if="!images.length" class="hint">暂无可选镜像，请先在镜像管理中创建。</div>
        </el-form-item>
        <el-form-item label="部署动作" prop="action">
          <el-radio-group v-model="form.action">
            <el-radio-button
              v-for="item in DEPLOY_ACTION_OPTIONS"
              :key="item.value"
              :value="item.value"
            >
              {{ item.label }}
            </el-radio-button>
          </el-radio-group>
        </el-form-item>

        <el-alert
          v-if="selectedNode && selectedNode.status !== 'online'"
          class="dialog-alert"
          type="warning"
          :closable="false"
          show-icon
          :title="
            '节点「' +
            selectedNode.name +
            '」当前为 ' +
            statusMeta('node', selectedNode.status).label +
            '，任务可能长时间停留在等待中。'
          "
        />
        <el-alert
          v-if="selectedImage && selectedImage.status !== 'ready'"
          class="dialog-alert"
          type="warning"
          :closable="false"
          show-icon
          :title="
            '镜像「' +
            selectedImage.name +
            '」当前为 ' +
            statusMeta('image', selectedImage.status).label +
            '，请确认版本可安全下发。'
          "
        />
        <div class="action-hint">{{ ACTION_HINTS[form.action] }}</div>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button
          type="primary"
          :loading="creating"
          :disabled="!nodes.length || !images.length"
          @click="submitCreate"
        >
          创建任务
        </el-button>
      </template>
    </el-dialog>

    <el-drawer v-model="detailVisible" title="部署任务详情" size="min(540px, 94vw)">
      <div v-loading="detailLoading" class="detail-body">
        <template v-if="detail">
          <div class="detail-head">
            <div class="detail-title">
              <span class="muted small">任务</span>
              <b>#{{ detail.id }}</b>
            </div>
            <StatusTag kind="deployTask" :value="detail.status" />
          </div>

          <el-progress
            :percentage="progressOf(detail)"
            :status="progressStatus(detail)"
            :stroke-width="10"
            :striped="detail.status === 'running'"
            :striped-flow="detail.status === 'running'"
          />

          <el-descriptions :column="1" border size="small">
            <el-descriptions-item label="节点">{{ nodeNameOf(detail) }}</el-descriptions-item>
            <el-descriptions-item label="镜像">{{ imageNameOf(detail) }}</el-descriptions-item>
            <el-descriptions-item label="动作">
              <el-tag size="small" effect="light" :type="deployActionMeta(detail.action).type">
                {{ deployActionMeta(detail.action).label }}
              </el-tag>
            </el-descriptions-item>
            <el-descriptions-item label="进度">{{ progressOf(detail) }}%</el-descriptions-item>
            <el-descriptions-item label="创建时间">
              {{ formatDateTime(detail.createdAt) }}
            </el-descriptions-item>
            <el-descriptions-item label="开始时间">
              {{ formatDateTime(detail.startedAt) }}
            </el-descriptions-item>
            <el-descriptions-item label="结束时间">
              {{ formatDateTime(detail.finishedAt) }}
            </el-descriptions-item>
          </el-descriptions>

          <div class="detail-block">
            <span class="muted small">执行消息</span>
            <div class="message-box">{{ detail.message || '—' }}</div>
          </div>

          <div class="detail-actions">
            <el-button @click="detailVisible = false">关闭</el-button>
            <el-button
              v-if="detail.status === 'failed'"
              type="warning"
              :loading="retryingId === detail.id"
              @click="retry(detail)"
            >
              失败重试
            </el-button>
          </div>
        </template>
        <el-empty v-else description="未获取到任务详情" :image-size="70" />
      </div>
    </el-drawer>
  </div>
</template>

<style scoped>
.btn-text {
  margin-left: 6px;
}

.filter-select {
  width: 140px;
}

.node-select {
  width: 170px;
}

.summary {
  white-space: nowrap;
}

.refresh-warning {
  font-size: 12px;
  color: var(--warning);
}

.live-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 12px;
  color: var(--ink-500);
  white-space: nowrap;
}

.live-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 3px rgba(34, 197, 94, 0.14);
}

.live-state.paused .live-dot {
  background: var(--ink-400);
  box-shadow: 0 0 0 3px rgba(148, 163, 184, 0.16);
}

.task-id {
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 12.5px;
  color: var(--ink-800);
}

.cell-stack {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.cell-stack b {
  font-weight: 500;
  font-size: 13px;
  color: var(--ink-800);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cell-stack span {
  font-size: 11.5px;
  color: var(--ink-400);
}

.progress-cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}

.progress-cell .message {
  font-size: 11.5px;
  color: var(--ink-500);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.full-width {
  width: 100%;
}

.hint {
  margin-top: 4px;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--ink-400);
}

.dialog-alert {
  margin-bottom: 10px;
}

.action-hint {
  padding: 10px 12px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid var(--line);
  font-size: 12px;
  line-height: 1.6;
  color: var(--ink-500);
}

.detail-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 120px;
}

.detail-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.detail-title {
  display: flex;
  align-items: baseline;
  gap: 8px;
}

.detail-title b {
  font-size: 18px;
  color: var(--ink-900);
}

.detail-block {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.message-box {
  padding: 12px 14px;
  border-radius: 10px;
  border: 1px solid var(--line);
  background: #f8fafc;
  font-size: 12.5px;
  line-height: 1.65;
  color: var(--ink-700);
  white-space: pre-wrap;
  word-break: break-word;
}

.detail-actions {
  display: flex;
  justify-content: flex-end;
  gap: 10px;
  padding-top: 4px;
}

@media (max-width: 720px) {
  .filter-select,
  .node-select {
    width: 100%;
  }
  .summary {
    white-space: normal;
  }
  .live-state {
    display: none;
  }
}
</style>
