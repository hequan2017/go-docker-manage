<script setup>
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import LogDialog from '../../components/LogDialog.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatsDialog from '../../components/StatsDialog.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { formatTimestamp, shortId } from '../../utils/format'

const router = useRouter()
const nodes = ref([])
const nodeId = ref(null)
const containers = ref([])
const all = ref(true)
const loading = ref(false)
const nodesLoading = ref(false)
const loadError = ref('')
const actionLoading = ref('')

const logVisible = ref(false)
const statsVisible = ref(false)
const activeContainer = ref(null)
const activeNodeId = ref(null)

const currentNode = computed(() => nodes.value.find((node) => node.id === nodeId.value) || null)
const hasNodes = computed(() => nodes.value.length > 0)
const logTitle = computed(() =>
  activeContainer.value ? '容器日志 · ' + containerName(activeContainer.value) : '容器日志',
)
const statsTitle = computed(() =>
  activeContainer.value ? '资源监控 · ' + containerName(activeContainer.value) : '资源监控',
)

function containerName(row) {
  return (row?.name || '').replace(/^\//, '') || shortId(row?.id)
}

function portText(row) {
  if (!Array.isArray(row?.ports) || !row.ports.length) return '—'
  return row.ports
    .map((port) => {
      const host = String(port.host || '')
      const hostPort = host.includes(':') ? host.slice(host.lastIndexOf(':') + 1) : host
      const mapping = hostPort && hostPort !== port.container ? hostPort + '→' : ''
      return mapping + port.container + '/' + port.protocol
    })
    .join(', ')
}

async function loadNodes() {
  nodesLoading.value = true
  try {
    const list = await adminApi.nodes()
    nodes.value = Array.isArray(list) ? list : []
    if (!nodeId.value && nodes.value.length) {
      nodeId.value = nodes.value[0].id
      await loadContainers()
    }
  } catch (error) {
    // 拦截器统一提示
  } finally {
    nodesLoading.value = false
  }
}

async function loadContainers() {
  if (!nodeId.value) {
    containers.value = []
    return
  }
  loading.value = true
  loadError.value = ''
  try {
    const list = await adminApi.containers(nodeId.value, all.value)
    containers.value = Array.isArray(list) ? list : []
  } catch (error) {
    loadError.value = error?.bizMessage || '容器列表加载失败'
    containers.value = []
  } finally {
    loading.value = false
  }
}

async function act(row, action) {
  const labels = { start: '启动', stop: '停止', restart: '重启' }
  actionLoading.value = row.id + ':' + action
  try {
    await adminApi.containerAction(nodeId.value, row.id, action)
    ElMessage.success('容器已' + (labels[action] || '操作'))
    await loadContainers()
  } catch (error) {
    await loadContainers()
  } finally {
    actionLoading.value = ''
  }
}

function openLogs(row) {
  activeContainer.value = row
  activeNodeId.value = nodeId.value
  logVisible.value = true
}

function openStats(row) {
  activeContainer.value = row
  activeNodeId.value = nodeId.value
  statsVisible.value = true
}

function logFetcher(tail) {
  if (!activeNodeId.value || !activeContainer.value) return Promise.resolve('')
  return adminApi.containerLogs(activeNodeId.value, activeContainer.value.id, tail)
}

function statsFetcher() {
  if (!activeNodeId.value || !activeContainer.value) return Promise.resolve(null)
  return adminApi.containerStats(activeNodeId.value, activeContainer.value.id)
}

async function removeContainer(row) {
  try {
    await ElMessageBox.confirm(
      '确定删除容器「' + containerName(row) + '」吗？该操作会强制停止并移除容器，不可恢复。',
      '删除容器',
      { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  actionLoading.value = row.id + ':delete'
  try {
    await adminApi.removeContainer(nodeId.value, row.id, true)
    ElMessage.success('容器已删除')
    await loadContainers()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    actionLoading.value = ''
  }
}

onMounted(loadNodes)
</script>

<template>
  <div class="page">
    <PageHeader title="容器管理" subtitle="按节点查看 Docker 容器，支持启停、重启、删除、日志与监控。">
      <el-button :loading="loading" :disabled="!nodeId" @click="loadContainers">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
    </PageHeader>

    <section class="surface panel">
      <div class="node-bar">
        <span class="node-bar-label">选择节点</span>
        <el-select
          v-model="nodeId"
          placeholder="请选择节点"
          class="node-select"
          :loading="nodesLoading"
          @change="loadContainers"
        >
          <el-option
            v-for="node in nodes"
            :key="node.id"
            :label="node.name + ' · ' + (node.gpuModel || '未配置 GPU')"
            :value="node.id"
          />
        </el-select>
        <el-switch v-model="all" active-text="含已停止" inline-prompt @change="loadContainers" />
        <span v-if="currentNode" class="node-meta">
          {{ currentNode.dockerApiUrl }} · {{ containers.length }} 个容器
        </span>
        <div class="spacer" />
        <el-button link type="primary" @click="router.push('/admin/nodes')">节点管理</el-button>
      </div>

      <div v-if="!hasNodes && !nodesLoading" class="empty-wrap">
        <el-empty description="还没有 GPU 节点，添加节点后即可查看容器" :image-size="96">
          <el-button type="primary" @click="router.push('/admin/nodes')">添加节点</el-button>
        </el-empty>
      </div>

      <el-table v-else v-loading="loading" :data="containers" row-key="id">
        <el-table-column label="容器" min-width="160">
          <template #default="{ row }">
            <div class="cell-main">{{ containerName(row) }}</div>
            <div class="cell-sub mono">{{ shortId(row.id) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="镜像" min-width="170">
          <template #default="{ row }">
            <el-tooltip :content="row.image || '—'" placement="top">
              <span class="mono image-cell">{{ row.image || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="90">
          <template #default="{ row }">
            <StatusTag kind="container" :value="row.state" />
          </template>
        </el-table-column>
        <el-table-column label="状态信息" min-width="110">
          <template #default="{ row }">
            <span class="muted small">{{ row.status || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="端口" min-width="120">
          <template #default="{ row }">
            <span class="mono port-text" :title="portText(row)">{{ portText(row) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="135">
          <template #default="{ row }">{{ formatTimestamp(row.createdAt) }}</template>
        </el-table-column>
        <el-table-column label="操作" width="275" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button
                link
                type="primary"
                :disabled="row.state === 'running'"
                :loading="actionLoading === row.id + ':start'"
                @click="act(row, 'start')"
              >
                启动
              </el-button>
              <el-button
                link
                type="warning"
                :disabled="row.state !== 'running'"
                :loading="actionLoading === row.id + ':stop'"
                @click="act(row, 'stop')"
              >
                停止
              </el-button>
              <el-button
                link
                type="primary"
                :loading="actionLoading === row.id + ':restart'"
                @click="act(row, 'restart')"
              >
                重启
              </el-button>
              <el-button link type="primary" @click="openLogs(row)">日志</el-button>
              <el-button link type="primary" :disabled="row.state !== 'running'" @click="openStats(row)">
                监控
              </el-button>
              <el-button
                link
                type="danger"
                :loading="actionLoading === row.id + ':delete'"
                @click="removeContainer(row)"
              >
                删除
              </el-button>
            </div>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || '该节点暂无可显示的容器' "
              :image-size="92"
            >
              <el-button v-if="loadError" @click="loadContainers">重新加载</el-button>
              <el-button v-else @click="loadContainers">刷新</el-button>
            </el-empty>
          </div>
        </template>
      </el-table>
    </section>

    <LogDialog v-model="logVisible" :title="logTitle" :fetcher="logFetcher" />
    <StatsDialog v-model="statsVisible" :title="statsTitle" :fetcher="statsFetcher" />
  </div>
</template>

<style scoped>
.node-bar {
  display: flex;
  align-items: center;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
  padding-bottom: 16px;
  border-bottom: 1px solid var(--line-soft);
}
.node-bar-label {
  color: var(--ink-500);
  font-size: 12.5px;
}
.node-select {
  width: 290px;
}
.node-meta {
  color: var(--ink-400);
  font-size: 11.5px;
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
  font-size: 11px;
}
.image-cell {
  display: inline-block;
  max-width: 100%;
  color: var(--ink-600);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: middle;
}
.port-text {
  color: var(--ink-500);
  font-size: 11.5px;
  white-space: nowrap;
}
.row-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-wrap: wrap;
}
@media (max-width: 700px) {
  .node-select {
    width: 100%;
  }
}
</style>