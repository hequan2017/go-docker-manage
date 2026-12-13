<script setup>
import { computed, onMounted, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asList } from '../utils/data'
import { durationText, formatDateTime, money, qualityLabel } from '../utils/format'

const loading = ref(false)
const sessions = ref([])
const statusFilter = ref('')
const keyword = ref('')
const killingId = ref(null)

const STATUS_FILTERS = [
  { value: '', label: '全部' },
  { value: 'running', label: '运行中' },
  { value: 'creating', label: '创建中' },
  { value: 'closing', label: '结算中' },
  { value: 'arrears', label: '欠费' },
  { value: 'closed', label: '已结束' },
  { value: 'failed', label: '失败' },
]

// 一次拉全量后在本地筛选，便于同时展示各状态计数；数据量大时可改成服务端 status 过滤。
const counts = computed(() => {
  const map = {}
  for (const session of sessions.value) {
    map[session.status] = (map[session.status] || 0) + 1
  }
  return map
})

const filteredSessions = computed(() => {
  const key = keyword.value.trim().toLowerCase()
  return sessions.value.filter((session) => {
    if (statusFilter.value && session.status !== statusFilter.value) return false
    if (!key) return true
    const haystack = [
      session.sessionNo,
      session.gameName,
      session.nodeName,
      session.username,
      session.userName,
      session.id,
      session.userId,
    ]
      .filter(Boolean)
      .join(' ')
      .toLowerCase()
    return haystack.includes(key)
  })
})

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

async function load() {
  if (loading.value) return
  loading.value = true
  try {
    sessions.value = asList(await adminApi.sessions())
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    loading.value = false
  }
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

async function showCommand(row) {
  commandSession.value = row
  commandVisible.value = true
  commandText.value = ''
  commandMeta.value = null
  commandLoading.value = true
  try {
    const result = extractCommand(await adminApi.agentCommand(row.id))
    commandText.value = result.text
    commandMeta.value = result.meta
  } catch (error) {
    commandText.value = '# 获取启动命令失败：' + (error.bizMessage || '未知错误')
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
  if (!commandText.value) return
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

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader
      title="会话管理"
      subtitle="查看全部串流会话、强制结束异常会话，或为节点取 agent 启动命令"
    >
      <template #actions>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
      </template>
    </PageHeader>

    <section class="surface panel">
      <div class="toolbar">
        <el-input v-model="keyword" placeholder="搜索会话号 / 游戏 / 用户 / 节点" clearable class="search-input">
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
          运行中 {{ counts.running || 0 }} 路 · 欠费 {{ counts.arrears || 0 }} 路 · 共 {{ sessions.length }} 条
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="filteredSessions" style="width: 100%">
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
        <el-table-column label="游戏 / 节点" min-width="155">
          <template #default="{ row }">
            <div class="cell-stack">
              <b>{{ row.gameName || ('游戏 #' + row.gameId) }}</b>
              <span>{{ nodeLabel(row) }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <StatusTag kind="session" :value="row.status" />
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
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="showCommand(row)">启动命令</el-button>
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
          <el-empty description="暂无会话数据" :image-size="80" />
        </template>
      </el-table>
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
        <div v-if="commandMeta" class="command-meta">
          <div v-if="commandMeta.wsUrl || commandMeta.url" class="meta-row">
            <span class="muted small">信令地址</span>
            <span class="mono">{{ commandMeta.wsUrl || commandMeta.url }}</span>
          </div>
          <div v-if="commandMeta.token || commandMeta.agentToken" class="meta-row">
            <span class="muted small">agent 令牌</span>
            <span class="mono token">{{ commandMeta.token || commandMeta.agentToken }}</span>
          </div>
          <div v-if="commandMeta.expiresAt" class="meta-row">
            <span class="muted small">过期时间</span>
            <span>{{ formatDateTime(commandMeta.expiresAt) }}</span>
          </div>
        </div>
        <pre class="code-view">{{ commandText }}</pre>
      </div>
      <template #footer>
        <el-button @click="commandVisible = false">关闭</el-button>
        <el-button type="primary" :disabled="!commandText || commandLoading" @click="copyCommand">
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
  width: 280px;
}

.status-select {
  width: 170px;
}

.session-no {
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
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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

@media (max-width: 720px) {
  .search-input {
    width: 100%;
  }
}
</style>
