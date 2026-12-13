<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asPage } from '../utils/data'
import { durationText, formatDateTime, money, qualityLabel, statusMeta } from '../utils/format'

const loading = ref(false)
const sessions = ref([])
const statusFilter = ref('')
const keyword = ref('')
const killingId = ref(null)
const fetchedAt = ref(0)
const nowTs = ref(Date.now())
const loadError = ref('')
const refreshFailed = ref(false)
// 服务端分页：默认 20/页；自动刷新与手动刷新都只刷新当前页。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let keywordTimer = null

// 默认 5 秒拉一次；只要存在 creating 会话就切到 2 秒，尽快看到实例分配结果。
const REFRESH_INTERVAL_MS = 5000
const CREATING_REFRESH_INTERVAL_MS = 2000
let inFlight = false
// 请求进行中筛选/页码又变了：等本次请求结束后立即按最新条件补一次。
let pendingReload = false
let refreshTimer = null
let clockTimer = null
// 组件卸载后不再重新安排轮询：定时器回调可能在请求进行中触发，单靠 clearTimeout 兜不住。
let disposed = false

const STATUS_FILTERS = [
  { value: '', label: '全部' },
  { value: 'running', label: '运行中' },
  { value: 'creating', label: '创建中' },
  { value: 'closing', label: '结算中' },
  { value: 'arrears', label: '欠费' },
  { value: 'closed', label: '已结束' },
  { value: 'failed', label: '失败' },
]

// 状态计数按当前页统计（顶部同时展示服务端返回的 total）。
const counts = computed(() => {
  const map = {}
  for (const session of sessions.value) {
    map[session.status] = (map[session.status] || 0) + 1
  }
  return map
})

const hasCreating = computed(() => (counts.value.creating || 0) > 0)

function userLabel(row) {
  if (row.username) return row.username
  if (row.userName) return row.userName
  if (row.userId !== undefined && row.userId !== null) return '用户 #' + row.userId
  return '—'
}

function nodeLabel(row) {
  return row.nodeName || (row.nodeId !== undefined && row.nodeId !== null ? '节点 #' + row.nodeId : '—')
}

function canKill(row) {
  return row.status !== 'closed' && row.status !== 'failed'
}

// estimatedReadySeconds 是控制面返回时的剩余秒数；用本地时钟继续倒数，避免页面看起来“停住”。
function creatingRemaining(row) {
  const base = Number(row?.estimatedReadySeconds) || 0
  if (base <= 0) return 0
  const elapsed = fetchedAt.value ? Math.max(0, Math.floor((nowTs.value - fetchedAt.value) / 1000)) : 0
  return Math.max(0, base - elapsed)
}

function creatingHint(row) {
  if (!row || row.status !== 'creating') return ''
  const remain = creatingRemaining(row)
  if (remain > 0) return '预计 ' + durationText(remain) + '后就绪'
  if ((Number(row.estimatedReadySeconds) || 0) > 0) return '预计即将就绪，正在等待实例'
  return '等待实例就绪'
}

async function load({ silent = false } = {}) {
  if (inFlight) {
    if (!silent) pendingReload = true
    return
  }
  inFlight = true
  if (!silent) loading.value = true
  if (!silent) loadError.value = ''
  try {
    const params = { page: paging.page, pageSize: paging.pageSize }
    if (statusFilter.value) params.status = statusFilter.value
    const key = keyword.value.trim()
    if (key) params.keyword = key
    const data = await adminApi.sessions(params, silent ? { silent: true } : {})
    const page = asPage(data, paging.pageSize)
    sessions.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
    fetchedAt.value = Date.now()
    refreshFailed.value = false
    loadError.value = ''
  } catch (error) {
    // 手动刷新由 axios 拦截器提示；自动刷新保持静默，避免控制面抖动时反复弹窗。
    if (silent) refreshFailed.value = true
    else loadError.value = '会话列表加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    inFlight = false
    if (!silent) loading.value = false
    if (pendingReload) {
      pendingReload = false
      load()
    }
  }
}

// 筛选变化统一回到第 1 页；若正在请求则排队，避免旧页数据覆盖新筛选结果。
function reloadFromFirstPage() {
  paging.page = 1
  if (inFlight) pendingReload = true
  else load()
}

function onPageChange(page) {
  if (page === paging.page) return
  paging.page = page
  if (inFlight) pendingReload = true
  else load()
}

function onPageSizeChange(pageSize) {
  if (pageSize === paging.pageSize) return
  paging.pageSize = pageSize
  paging.page = 1
  if (inFlight) pendingReload = true
  else load()
}

watch(statusFilter, reloadFromFirstPage)

// 关键字输入做 300ms 防抖，避免每敲一个字符都请求一次。
watch(keyword, () => {
  if (keywordTimer) clearTimeout(keywordTimer)
  keywordTimer = setTimeout(reloadFromFirstPage, 300)
})

function scheduleRefresh() {
  if (disposed) return
  if (refreshTimer) clearTimeout(refreshTimer)
  const delay = hasCreating.value ? CREATING_REFRESH_INTERVAL_MS : REFRESH_INTERVAL_MS
  refreshTimer = setTimeout(async () => {
    if (!document.hidden) await load({ silent: true })
    if (disposed) return
    scheduleRefresh()
  }, delay)
}

function handleVisibility() {
  if (disposed) return
  if (document.hidden) return
  load({ silent: true })
  scheduleRefresh()
}

async function kill(row) {
  const label = row.sessionNo || '#' + row.id
  try {
    await ElMessageBox.confirm(
      '强制结束会话 ' + label + ' 会立即按已用时长结算，玩家端会被断开。确定继续吗？',
      '强制结束会话',
      { confirmButtonText: '强制结束', cancelButtonText: '取消', type: 'error' },
    )
  } catch (error) {
    return
  }

  killingId.value = row.id
  try {
    const data = await adminApi.killSession(row.id)
    const message = typeof data === 'string' ? data : data?.message || data?.msg
    ElMessage.success(message || '会话已结束')
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    killingId.value = null
  }
}

const commandVisible = ref(false)
const commandSession = ref(null)
const commandLoading = ref(false)
const commandText = ref('')
const commandMeta = ref(null)
const commandError = ref('')

// agent 启动命令接口可能返回纯字符串，也可能返回 {command, token, wsUrl, expiresAt}。
function extractCommand(data) {
  if (data === null || data === undefined || data === '') {
    return { text: '（接口未返回命令）', meta: null }
  }
  if (typeof data === 'string') return { text: data, meta: null }

  const meta = {}
  for (const key of ['wsUrl', 'url', 'token', 'agentToken', 'expiresAt', 'nodeName', 'nodeId']) {
    if (data[key] !== undefined && data[key] !== null) meta[key] = data[key]
  }

  const command = data.command ?? data.cmd ?? data.line ?? data.argv
  let text = ''
  if (Array.isArray(command)) {
    text = command
      .map((item) => (String(item).indexOf(' ') >= 0 ? '"' + item + '"' : String(item)))
      .join(' ')
  } else if (typeof command === 'string') {
    text = command
  } else {
    text = JSON.stringify(data, null, 2)
  }
  return { text, meta: Object.keys(meta).length ? meta : null }
}

// 以列表中的最新状态为准，避免抽屉打开后会话状态变化导致仍可复制命令。
const commandStatus = computed(() => {
  const current = sessions.value.find((item) => item.id === commandSession.value?.id)
  return current?.status || commandSession.value?.status || ''
})

const commandStatusLabel = computed(() => statusMeta('session', commandStatus.value).label)

const canCopyCommand = computed(
  () =>
    commandStatus.value === 'running' &&
    Boolean(commandText.value) &&
    !commandLoading.value &&
    !commandError.value,
)

async function showCommand(row) {
  if (row.status !== 'running') {
    ElMessage.info('仅运行中的会话可取启动命令，创建中请等待实例就绪')
    return
  }
  commandSession.value = row
  commandVisible.value = true
  commandText.value = ''
  commandMeta.value = null
  commandError.value = ''
  commandLoading.value = true
  try {
    const result = extractCommand(await adminApi.agentCommand(row.id))
    commandText.value = result.text
    commandMeta.value = result.meta
  } catch (error) {
    commandError.value = '获取启动命令失败：' + (error.bizMessage || '未知错误')
  } finally {
    commandLoading.value = false
  }
}

function fallbackCopy(text) {
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.style.position = 'fixed'
  textarea.style.opacity = '0'
  document.body.appendChild(textarea)
  textarea.select()
  try {
    document.execCommand('copy')
    ElMessage.success('命令已复制')
  } catch (error) {
    ElMessage.error('复制失败，请手动选择命令复制')
  }
  document.body.removeChild(textarea)
}

async function copyCommand() {
  if (!canCopyCommand.value) {
    if (commandStatus.value !== 'running') {
      ElMessage.warning('仅运行中的会话可复制启动命令')
    }
    return
  }
  try {
    if (navigator.clipboard?.writeText) {
      await navigator.clipboard.writeText(commandText.value)
      ElMessage.success('命令已复制')
      return
    }
  } catch (error) {
    // 剪贴板权限被拒时退回 textarea 方案
  }
  fallbackCopy(commandText.value)
}

onMounted(() => {
  load()
  scheduleRefresh()
  clockTimer = setInterval(() => {
    nowTs.value = Date.now()
  }, 1000)
  document.addEventListener('visibilitychange', handleVisibility)
})

onBeforeUnmount(() => {
  disposed = true
  if (keywordTimer) clearTimeout(keywordTimer)
  if (refreshTimer) clearTimeout(refreshTimer)
  if (clockTimer) clearInterval(clockTimer)
  document.removeEventListener('visibilitychange', handleVisibility)
})
</script>

<template>
  <div class="page">
    <PageHeader
      title="会话管理"
      subtitle="查看全部串流会话、实例 VM 与创建进度，强制结束异常会话，或为运行中的节点取 agent 启动命令"
    >
      <template #actions>
        <el-button :loading="loading" @click="load()">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-input v-model="keyword" placeholder="搜索会话号 / 游戏 / 用户 / 节点 / VM" clearable class="search-input">
          <template #prefix>
            <AppIcon name="search" :size="15" />
          </template>
        </el-input>
        <el-select v-model="statusFilter" class="status-select" placeholder="全部状态">
          <el-option
            v-for="item in STATUS_FILTERS"
            :key="item.value"
            :label="item.value ? item.label + '（' + (counts[item.value] || 0) + '）' : item.label"
            :value="item.value"
          />
        </el-select>
        <span class="muted small">
          本页运行中 {{ counts.running || 0 }} 路 · 创建中 {{ counts.creating || 0 }} 路 · 欠费
          {{ counts.arrears || 0 }} 路 · 共 {{ paging.total }} 条
        </span>
        <div class="spacer" />
        <span class="muted small auto-refresh" :title="hasCreating ? '有创建中会话，自动刷新缩短为 2 秒' : '无创建中会话，每 5 秒自动刷新'">
          <span class="live-dot" :class="{ fast: hasCreating }"></span>
          自动刷新 {{ hasCreating ? '2s' : '5s' }}{{ hasCreating ? '（有会话创建中）' : '' }}
        </span>
        <span v-if="refreshFailed" class="refresh-warning">自动刷新失败，控制面可能不可用</span>
      </div>

      <el-table v-loading="loading" :data="sessions" style="width: 100%">
        <el-table-column label="会话号" min-width="135">
          <template #default="{ row }">
            <div class="session-no">{{ row.sessionNo || '—' }}</div>
            <span class="muted small">ID {{ row.id }}</span>
          </template>
        </el-table-column>
        <el-table-column label="用户" min-width="95">
          <template #default="{ row }">
            {{ userLabel(row) }}
          </template>
        </el-table-column>
        <el-table-column label="游戏 / 节点" min-width="150">
          <template #default="{ row }">
            <div class="cell-stack">
              <b>{{ row.gameName || ('游戏 #' + row.gameId) }}</b>
              <span>{{ nodeLabel(row) }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="实例 VM" min-width="145">
          <template #default="{ row }">
            <span v-if="row.vmName" class="mono vm-name" :title="row.vmName">{{ row.vmName }}</span>
            <span v-else-if="row.status === 'creating'" class="muted small">分配中…</span>
            <span v-else class="muted small">—</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" min-width="130">
          <template #default="{ row }">
            <div class="status-cell">
              <StatusTag kind="session" :value="row.status" />
              <span v-if="row.status === 'creating'" class="creating-hint">
                {{ creatingHint(row) }}
              </span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="画质" width="80">
          <template #default="{ row }">
            {{ qualityLabel(row.quality) }}
          </template>
        </el-table-column>
        <el-table-column label="计费" min-width="110">
          <template #default="{ row }">
            <div class="cell-stack">
              <b class="money">{{ money(row.billedCents) }}</b>
              <span>单价 {{ money(row.pricePerMinuteCents) }}/分</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="时长" width="100">
          <template #default="{ row }">
            {{ durationText(row.usedSeconds) }}
          </template>
        </el-table-column>
        <el-table-column label="开始时间" min-width="135">
          <template #default="{ row }">
            {{ formatDateTime(row.startedAt || row.createdAt) }}
          </template>
        </el-table-column>
        <el-table-column label="操作" width="200" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button v-if="row.status === 'creating'" link type="info" disabled>
                等待实例就绪
              </el-button>
              <el-tooltip
                v-else
                :disabled="row.status === 'running'"
                content="仅运行中的会话可取启动命令"
                placement="top"
              >
                <span class="action-wrap">
                  <el-button
                    link
                    type="primary"
                    :disabled="row.status !== 'running'"
                    @click="showCommand(row)"
                  >
                    启动命令
                  </el-button>
                </span>
              </el-tooltip>
              <el-button
                link
                type="danger"
                :disabled="!canKill(row)"
                :loading="killingId === row.id"
                @click="kill(row)"
              >
                强制结束
              </el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty
            :description="statusFilter || keyword.trim() ? '当前筛选条件下没有会话' : '暂无会话数据'"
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

    <el-dialog
      v-model="commandVisible"
      :title="'Agent 启动命令 · ' + (commandSession?.sessionNo || commandSession?.id || '')"
      width="min(760px, 94vw)"
    >
      <div v-loading="commandLoading" class="command-body">
        <el-alert
          type="warning"
          :closable="false"
          show-icon
          title="命令包含 agent 令牌，请勿外泄；该命令需在对应 Windows 节点上以实例用户执行。"
        />
        <el-alert
          v-if="commandStatus !== 'running'"
          type="info"
          :closable="false"
          show-icon
          :title="'会话当前为「' + commandStatusLabel + '」状态，仅运行中的会话可复制启动命令；创建中请等待实例就绪。'"
        />
        <el-alert v-if="commandError" type="error" :title="commandError" :closable="false" show-icon />
        <div v-if="commandMeta || commandSession?.vmName" class="command-meta">
          <div v-if="commandSession?.vmName" class="meta-row">
            <span class="muted small">实例 VM</span>
            <span class="mono">{{ commandSession.vmName }}</span>
          </div>
          <div v-if="commandMeta?.wsUrl || commandMeta?.url" class="meta-row">
            <span class="muted small">信令地址</span>
            <span class="mono">{{ commandMeta.wsUrl || commandMeta.url }}</span>
          </div>
          <div v-if="commandMeta?.token || commandMeta?.agentToken" class="meta-row">
            <span class="muted small">agent 令牌</span>
            <span class="mono token">{{ commandMeta.token || commandMeta.agentToken }}</span>
          </div>
          <div v-if="commandMeta?.expiresAt" class="meta-row">
            <span class="muted small">过期时间</span>
            <span>{{ formatDateTime(commandMeta.expiresAt) }}</span>
          </div>
        </div>
        <pre v-if="commandText" class="code-view">{{ commandText }}</pre>
      </div>
      <template #footer>
        <el-button @click="commandVisible = false">关闭</el-button>
        <el-button type="primary" :disabled="!canCopyCommand" @click="copyCommand">
          <AppIcon name="copy" :size="15" />
          <span class="btn-text">复制命令</span>
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.btn-text {
  margin-left: 6px;
}

.search-input {
  width: 300px;
}

.status-select {
  width: 170px;
}

.auto-refresh {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  white-space: nowrap;
}

.live-dot {
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--success);
  box-shadow: 0 0 0 3px rgba(22, 163, 74, 0.14);
}

.live-dot.fast {
  background: var(--warning);
  box-shadow: 0 0 0 3px rgba(217, 119, 6, 0.16);
  animation: pulse 1.4s ease-in-out infinite;
}

.refresh-warning {
  font-size: 12px;
  color: var(--warning);
  white-space: nowrap;
}

@keyframes pulse {
  0%,
  100% {
    opacity: 1;
  }
  50% {
    opacity: 0.45;
  }
}

.session-no {
  font-family: 'SFMono-Regular', Consolas, monospace;
  font-size: 12.5px;
  color: var(--ink-800);
}

.vm-name {
  display: inline-block;
  max-width: 170px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
  color: var(--ink-700);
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
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.status-cell {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 5px;
}

.creating-hint {
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--warning);
}

.action-wrap {
  display: inline-flex;
}

.command-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-height: 100px;
}

.command-meta {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: #f8fafc;
}

.meta-row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  font-size: 12.5px;
  min-width: 0;
}

.meta-row > .muted {
  flex: none;
  width: 74px;
}

.token {
  word-break: break-all;
}

@media (max-width: 900px) {
  .search-input {
    width: 100%;
  }
}
</style>
