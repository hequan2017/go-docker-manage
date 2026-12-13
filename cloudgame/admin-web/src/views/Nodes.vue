<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asPage } from '../utils/data'
import { formatDateTime, usagePercent } from '../utils/format'

// 心跳超过 30 秒视为过期：node-agent 默认 10 秒一次心跳，连续丢 3 次即视为掉线。
const HEARTBEAT_STALE_MS = 30000

const loading = ref(false)
const saving = ref(false)
const checkingId = ref(null)
const nodes = ref([])
const loadError = ref('')
const nowTs = ref(Date.now())
// 服务端分页：page 从 1 开始，默认 20/页；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let loadSeq = 0
let clockTimer = null

const dialogVisible = ref(false)
const dialogMode = ref('create')
const editingId = ref(null)
// 编辑时展示节点是否已有独立令牌；令牌明文只在新建/重置时提交，编辑不回显。
const editingHasAgentToken = ref(false)
const formRef = ref(null)

function defaultForm() {
  return {
    name: '',
    region: '华东-1',
    host: '',
    // node-agent 默认监听 8091（cloudgame/node-agent/etc/node-agent.yaml），健康检查探测 host:agentPort。
    agentPort: 8091,
    agentUrl: '',
    agentKey: '',
    agentToken: '',
    clearAgentToken: false,
    status: 'online',
    capacity: 8,
    gpuModel: '',
    gpuCount: 1,
  }
}

const form = reactive(defaultForm())

function validatePort(rule, value, callback) {
  const port = Number(value)
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    return callback(new Error('端口需为 1-65535 的整数'))
  }
  callback()
}

// agentUrl 可以留空（表示暂未接入节点池），填写时必须是 http(s) 地址。
function validateAgentUrl(rule, value, callback) {
  const text = String(value || '').trim()
  if (!text) return callback()
  try {
    const parsed = new URL(text)
    if ((parsed.protocol !== 'http:' && parsed.protocol !== 'https:') || !parsed.host) {
      throw new Error('invalid')
    }
  } catch (error) {
    return callback(new Error('需为 http:// 或 https:// 开头的地址，例如 http://10.0.0.8:9100'))
  }
  callback()
}

// AgentKey 对应 node-agent 的 NodeID，用于心跳定位；留空表示未绑定。
function validateAgentKey(rule, value, callback) {
  const text = String(value || '').trim()
  if (text.length > 64) return callback(new Error('Agent Key 不能超过 64 个字符'))
  if (text && !/^[A-Za-z0-9._-]+$/.test(text)) {
    return callback(new Error('Agent Key 只能包含字母、数字、点、下划线和连字符'))
  }
  callback()
}

const rules = {
  name: [{ required: true, message: '请输入节点名称', trigger: 'blur' }],
  region: [{ required: true, message: '请输入区域', trigger: 'blur' }],
  host: [
    { required: true, message: '请输入主机地址', trigger: 'blur' },
    { max: 190, message: '主机地址过长', trigger: 'blur' },
  ],
  agentPort: [
    { required: true, message: '请输入 agent 端口', trigger: 'blur' },
    { validator: validatePort, trigger: 'blur' },
  ],
  agentUrl: [{ validator: validateAgentUrl, trigger: 'blur' }],
  agentKey: [{ validator: validateAgentKey, trigger: 'blur' }],
  capacity: [{ required: true, message: '请输入并发路数', trigger: 'blur' }],
}

const statusOptions = [
  { value: 'online', label: '在线' },
  { value: 'degraded', label: '降级' },
  { value: 'offline', label: '离线' },
]

// 健康检查结果结构在契约里未固定，这里做宽松归一化并保留原始 JSON。
function normalizeHealth(data) {
  if (data === null || data === undefined || data === '') {
    return { ok: true, summary: '探测已执行，控制面未返回详情', raw: '' }
  }
  if (typeof data === 'string') return { ok: true, summary: data, raw: data }

  const raw = JSON.stringify(data, null, 2)
  const ok = data.ok ?? data.success ?? data.online ?? data.reachable ?? data.healthy
  const latency = data.latencyMs ?? data.latency ?? data.rttMs ?? data.costMs
  const message = data.message ?? data.msg ?? data.error ?? data.detail
  const parts = [ok === false ? '探测失败' : '探测成功']
  if (latency !== undefined && latency !== null) parts.push('耗时 ' + latency + ' ms')
  if (message) parts.push(String(message))
  return { ok: ok !== false, summary: parts.join(' · '), raw }
}

function ageText(ms) {
  const seconds = Math.max(0, Math.floor(Number(ms) / 1000))
  if (seconds < 5) return '刚刚'
  if (seconds < 60) return seconds + ' 秒前'
  const minutes = Math.floor(seconds / 60)
  if (minutes < 60) return minutes + ' 分钟前'
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return hours + ' 小时前'
  return Math.floor(hours / 24) + ' 天前'
}

// lastHeartbeatAt 为空、非法或超过 30 秒都标灰，并给出明确文案，避免误判节点在线。
function heartbeatMeta(row) {
  const raw = row?.lastHeartbeatAt
  if (raw === null || raw === undefined || raw === '') {
    return { text: '未上报', age: '从未收到心跳', stale: true, hasValue: false }
  }
  const date = new Date(raw)
  if (Number.isNaN(date.getTime())) {
    return { text: String(raw), age: '时间格式无法解析', stale: true, hasValue: true }
  }
  const elapsed = Math.max(0, nowTs.value - date.getTime())
  return {
    text: formatDateTime(raw, true),
    age: ageText(elapsed),
    stale: elapsed > HEARTBEAT_STALE_MS,
    hasValue: true,
  }
}

// 控制面的 activeSessions 是调度权威值；心跳上报值只落在 reportedActiveSessions 用于对账。
// 两者不一致时在负载列显式提示，避免节点实际已分配 VM 而后台看起来是 0 路。
function reportedHint(row) {
  const reported = Number(row?.reportedActiveSessions)
  const active = Number(row?.activeSessions) || 0
  if (!Number.isFinite(reported) || reported === active) return ''
  return '节点自报 ' + reported + ' 路，控制面记录 ' + active + ' 路'
}

async function load() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const data = await adminApi.nodes({ page: paging.page, pageSize: paging.pageSize })
    if (seq !== loadSeq) return
    const page = asPage(data, paging.pageSize)
    nodes.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    if (seq === loadSeq) loadError.value = '节点列表加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    if (seq === loadSeq) loading.value = false
  }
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

function openCreate() {
  dialogMode.value = 'create'
  editingId.value = null
  editingHasAgentToken.value = false
  Object.assign(form, defaultForm())
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function openEdit(row) {
  dialogMode.value = 'edit'
  editingId.value = row.id
  editingHasAgentToken.value = Boolean(row.hasAgentToken)
  Object.assign(form, {
    name: row.name || '',
    region: row.region || '',
    host: row.host || '',
    agentPort: Number(row.agentPort) || 8091,
    agentUrl: row.agentUrl || '',
    agentKey: row.agentKey || '',
    agentToken: '',
    clearAgentToken: false,
    status: row.status || 'offline',
    capacity: Number(row.capacity) || 0,
    gpuModel: row.gpuModel || '',
    gpuCount: Number(row.gpuCount) || 0,
  })
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function buildPayload() {
  const payload = {
    name: form.name.trim(),
    region: form.region.trim(),
    host: form.host.trim(),
    agentPort: Number(form.agentPort) || 0,
    agentUrl: form.agentUrl.trim(),
    agentKey: form.agentKey.trim(),
    status: form.status,
    capacity: Number(form.capacity) || 0,
    gpuModel: form.gpuModel.trim(),
    gpuCount: Number(form.gpuCount) || 0,
  }
  // agentToken 只写不读：留空不提交（表示不修改）；clearAgentToken 仅在编辑时显式发送。
  const agentToken = form.agentToken.trim()
  if (agentToken) payload.agentToken = agentToken
  if (dialogMode.value === 'edit' && form.clearAgentToken && !agentToken) {
    payload.clearAgentToken = true
  }
  return payload
}

async function submit() {
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  saving.value = true
  try {
    if (dialogMode.value === 'edit') {
      await adminApi.updateNode(editingId.value, buildPayload())
      ElMessage.success('节点已更新')
    } else {
      await adminApi.createNode(buildPayload())
      ElMessage.success('节点已创建')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    saving.value = false
  }
}

async function remove(row) {
  const busy = Number(row.activeSessions) > 0
  const tip = busy
    ? '该节点仍有 ' + row.activeSessions + ' 路会话在线，删除后这些会话将失去调度能力。'
    : '删除后不可恢复。'
  try {
    await ElMessageBox.confirm('确定删除节点「' + row.name + '」吗？' + tip, '删除节点', {
      confirmButtonText: '删除',
      cancelButtonText: '取消',
      type: 'error',
    })
  } catch (error) {
    return
  }
  try {
    await adminApi.deleteNode(row.id)
    ElMessage.success('节点已删除')
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  }
}

const healthVisible = ref(false)
const healthNode = ref(null)
const healthLoading = ref(false)
const health = ref(null)

async function checkHealth(row) {
  if (!row) return
  healthNode.value = row
  health.value = null
  healthVisible.value = true
  healthLoading.value = true
  checkingId.value = row.id
  try {
    health.value = normalizeHealth(await adminApi.healthNode(row.id))
    if (health.value.ok) ElMessage.success('节点探测成功')
    else ElMessage.warning('节点探测失败')
    // 健康检查会更新 status / lastHeartbeatAt，顺带刷新列表
    await load()
  } catch (error) {
    health.value = { ok: false, summary: error.bizMessage || '探测失败', raw: '' }
  } finally {
    healthLoading.value = false
    checkingId.value = null
  }
}

/* ---------------- 节点池抽屉 ---------------- */

const poolVisible = ref(false)
const poolNode = ref(null)
const poolLoading = ref(false)
const poolError = ref('')
const poolData = ref(null)
const poolFetchedAt = ref(0)

const VM_STATE_META = {
  ready: { label: '就绪', type: 'success' },
  allocated: { label: '已分配', type: 'primary' },
  creating: { label: '创建中', type: 'warning' },
  resetting: { label: '重置中', type: 'warning' },
  failed: { label: '失败', type: 'danger' },
}

function vmStateMeta(state) {
  return VM_STATE_META[state] || { label: state || '未知', type: 'info' }
}

function normalizePoolData(data) {
  if (!data || typeof data !== 'object' || Array.isArray(data)) return data
  const keys = ['ready', 'allocated', 'capacity', 'total', 'pools', 'items', 'vms', 'pool']
  const recognized = keys.some((key) => Object.prototype.hasOwnProperty.call(data, key))
  if (!recognized && data.data && typeof data.data === 'object') return data.data
  return data
}

const poolRaw = computed(() => {
  if (!poolData.value) return ''
  try {
    return JSON.stringify(poolData.value, null, 2)
  } catch (error) {
    return String(poolData.value)
  }
})

// node-agent 的 GET /api/pool 返回平铺统计；GET /api/vms 则把统计放在 pool 字段，两种都兼容。
const poolStats = computed(() => {
  const data = poolData.value
  if (!data || typeof data !== 'object' || Array.isArray(data)) return null
  const source = data.pool && typeof data.pool === 'object' ? data.pool : data
  const keys = ['ready', 'allocated', 'capacity', 'total', 'creating', 'resetting', 'failed']
  if (!keys.some((key) => Object.prototype.hasOwnProperty.call(source, key))) return null
  return {
    nodeId: source.nodeId || data.nodeId || '',
    nodeName: data.nodeName || '',
    ready: Number(source.ready) || 0,
    allocated: Number(source.allocated) || 0,
    capacity: Number(source.capacity) || 0,
    total: Number(source.total) || 0,
    creating: Number(source.creating) || 0,
    resetting: Number(source.resetting) || 0,
    failed: Number(source.failed) || 0,
    prewarmTarget: Number(source.prewarmTarget) || 0,
    drainingPools: Number(source.drainingPools) || 0,
    degraded: Boolean(source.degraded),
  }
})

const poolGroups = computed(() => {
  const data = poolData.value
  if (!data || typeof data !== 'object') return []
  const source = data.pool && typeof data.pool === 'object' ? data.pool : data
  return Array.isArray(source.pools) ? source.pools : []
})

const poolVms = computed(() => {
  const data = poolData.value
  if (!data || typeof data !== 'object') return []
  const candidates = [
    data.items,
    data.vms,
    data.virtualMachines,
    data.pool?.items,
    data.pool?.vms,
    data.data?.items,
    data.data?.vms,
  ]
  for (const candidate of candidates) {
    if (Array.isArray(candidate)) return candidate
  }
  return []
})

const poolUsagePercent = computed(() => {
  if (!poolStats.value) return 0
  return usagePercent(poolStats.value.allocated, poolStats.value.capacity)
})

const poolUpdatedText = computed(() =>
  poolFetchedAt.value ? formatDateTime(new Date(poolFetchedAt.value), true) : '—',
)

function poolErrorMessage(error) {
  const message = error?.bizMessage || error?.message || '未知错误'
  if (error?.status === 502) {
    return (
      '控制面代理节点池失败：' +
      message +
      '。请确认 node-agent 已启动、agentUrl 可访问，并且控制面与 node-agent 的共享令牌一致。'
    )
  }
  if (error?.status === 404) return '节点不存在或已被删除：' + message
  if (error?.status === 401) return '登录已过期，请重新登录后重试'
  return '查询节点池失败：' + message
}

async function loadPool() {
  const node = poolNode.value
  if (!node) return
  const agentUrl = String(node.agentUrl || '').trim()
  if (!agentUrl) {
    poolData.value = null
    poolFetchedAt.value = 0
    poolError.value =
      '该节点未配置 agentUrl，控制面尚未接入节点池。请先编辑节点填写 node-agent 地址（例如 http://10.0.0.8:9100），再回来查看池状态。'
    return
  }
  poolLoading.value = true
  poolError.value = ''
  try {
    const data = normalizePoolData(await adminApi.nodePool(node.id))
    poolData.value = data
    poolFetchedAt.value = Date.now()
    if (!data) {
      poolError.value = '节点池接口返回空数据；请确认 node-agent 版本支持 GET /api/pool。'
    }
  } catch (error) {
    poolData.value = null
    poolFetchedAt.value = 0
    poolError.value = poolErrorMessage(error)
  } finally {
    poolLoading.value = false
  }
}

function openPool(row) {
  poolNode.value = row
  poolVisible.value = true
  poolData.value = null
  poolError.value = ''
  poolFetchedAt.value = 0
  if (!String(row.agentUrl || '').trim()) {
    poolError.value =
      '该节点未配置 agentUrl，控制面尚未接入节点池。请先编辑节点填写 node-agent 地址（例如 http://10.0.0.8:9100），再回来查看池状态。'
    return
  }
  loadPool()
}

onMounted(() => {
  load()
  // 心跳过期判断依赖当前时间，定时刷新 nowTs 让“30 秒/分钟前”持续更新。
  clockTimer = setInterval(() => {
    nowTs.value = Date.now()
  }, 5000)
})

onBeforeUnmount(() => {
  if (clockTimer) clearInterval(clockTimer)
})
</script>

<template>
  <div class="page">
    <PageHeader
      title="节点管理"
      subtitle="维护 Windows 串流节点、node-agent 接入信息与虚拟机池，健康检查通过 TCP 探测 host:agentPort"
    >
      <template #actions>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <AppIcon name="plus" :size="16" />
          <span class="btn-text">新建节点</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <el-table v-loading="loading" :data="nodes" style="width: 100%">
        <el-table-column label="节点" min-width="150">
          <template #default="{ row }">
            <div class="node-name">
              <b :title="row.name">{{ row.name }}</b>
              <span>ID {{ row.id }} · {{ row.region || '未设置区域' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="接入地址" min-width="155">
          <template #default="{ row }">
            <div class="cell-stack">
              <span class="mono">{{ row.host }}:{{ row.agentPort }}</span>
              <span v-if="row.agentUrl" class="mono muted url-line" :title="row.agentUrl">
                {{ row.agentUrl }}
              </span>
              <span v-else class="muted small">控制面未接入</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="Agent Key" min-width="100">
          <template #default="{ row }">
            <span v-if="row.agentKey" class="mono">{{ row.agentKey }}</span>
            <span v-else class="muted small">未绑定</span>
          </template>
        </el-table-column>
        <el-table-column label="节点令牌" width="96">
          <template #default="{ row }">
            <el-tag v-if="row.hasAgentToken" size="small" type="success" effect="plain">
              已配置
            </el-tag>
            <el-tag v-else size="small" type="info" effect="plain">未配置</el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="78">
          <template #default="{ row }">
            <StatusTag kind="node" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="负载" min-width="115">
          <template #default="{ row }">
            <div class="load-cell">
              <span>
                {{ row.activeSessions || 0 }} / {{ row.capacity || 0 }} 路
              </span>
              <el-progress
                :percentage="usagePercent(row.activeSessions, row.capacity)"
                :stroke-width="6"
                :show-text="false"
                :color="usagePercent(row.activeSessions, row.capacity) >= 90 ? '#dc2626' : '#2563eb'"
              />
              <span v-if="reportedHint(row)" class="reported-hint" :title="reportedHint(row)">
                自报 {{ row.reportedActiveSessions }} 路
              </span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="GPU" min-width="125">
          <template #default="{ row }">
            {{ row.gpuModel || '未标注' }}
            <span class="muted small"> × {{ row.gpuCount || 0 }}</span>
          </template>
        </el-table-column>
        <el-table-column label="最后心跳" min-width="160">
          <template #default="{ row }">
            <div class="heartbeat" :class="{ stale: heartbeatMeta(row).stale }">
              <span class="hb-time">{{ heartbeatMeta(row).text }}</span>
              <span class="hb-age">
                {{ heartbeatMeta(row).age }}
                <el-tag
                  v-if="heartbeatMeta(row).stale && heartbeatMeta(row).hasValue"
                  size="small"
                  type="info"
                  effect="plain"
                >
                  已过期
                </el-tag>
              </span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="235" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button link type="warning" @click="openPool(row)">节点池</el-button>
              <el-button
                link
                type="success"
                :loading="checkingId === row.id"
                @click="checkHealth(row)"
              >
                健康检查
              </el-button>
              <el-button link type="danger" @click="remove(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty description="暂无节点，点击右上角新建" :image-size="80" />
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
      v-model="dialogVisible"
      :title="dialogMode === 'edit' ? '编辑节点' : '新建节点'"
      width="min(680px, 94vw)"
      destroy-on-close
    >
      <el-form ref="formRef" :model="form" :rules="rules" label-position="top">
        <div class="form-grid">
          <el-form-item label="节点名称" prop="name">
            <el-input v-model="form.name" placeholder="例如：华东-1" />
          </el-form-item>
          <el-form-item label="区域" prop="region">
            <el-input v-model="form.region" placeholder="例如：华东-1" />
          </el-form-item>
          <el-form-item label="主机地址" prop="host">
            <el-input v-model="form.host" placeholder="Windows 节点 IP 或域名" />
          </el-form-item>
          <el-form-item label="agent 端口" prop="agentPort">
            <el-input-number
              v-model="form.agentPort"
              :min="1"
              :max="65535"
              :step="1"
              controls-position="right"
              class="full-width"
            />
          </el-form-item>
          <el-form-item label="node-agent 地址（agentUrl）" prop="agentUrl" class="span-2">
            <el-input
              v-model="form.agentUrl"
              placeholder="http://10.0.0.8:9100（留空表示暂未接入节点池）"
              clearable
            />
            <div class="form-tip">
              控制面通过该地址申请预热 VM、查询池状态；留空时创建会话保持手动模式。
            </div>
          </el-form-item>
          <el-form-item label="Agent Key" prop="agentKey">
            <el-input v-model="form.agentKey" placeholder="node-1（node-agent 的 NodeID）" clearable />
            <div class="form-tip">用于 node-agent 心跳定位节点，留空表示未绑定。</div>
          </el-form-item>
          <el-form-item label="节点令牌（agentToken）" prop="agentToken" class="span-2">
            <el-input
              v-model="form.agentToken"
              type="password"
              show-password
              clearable
              maxlength="512"
              :placeholder="
                dialogMode === 'edit' && editingHasAgentToken
                  ? '留空表示不修改；填写即重置为新的节点令牌'
                  : '为该节点生成并填写独立令牌（例如 openssl rand -hex 32）'
              "
              @input="form.clearAgentToken = false"
            />
            <div class="form-tip">
              {{
                dialogMode === 'edit' && editingHasAgentToken
                  ? '已配置独立令牌；留空不修改。令牌只保存 SHA-256，页面不会回显明文。'
                  : '令牌只写不读，保存后仅显示“已配置”；node-agent 的 Token 必须与之一致。'
              }}
            </div>
            <el-checkbox
              v-if="dialogMode === 'edit' && editingHasAgentToken"
              v-model="form.clearAgentToken"
              :disabled="!!form.agentToken.trim()"
            >
              清除节点令牌（该节点将回退全局令牌，仅限开发环境）
            </el-checkbox>
          </el-form-item>
          <el-form-item label="状态">
            <el-select v-model="form.status">
              <el-option v-for="item in statusOptions" :key="item.value" :label="item.label" :value="item.value" />
            </el-select>
          </el-form-item>
          <el-form-item label="并发容量（路）" prop="capacity">
            <el-input-number
              v-model="form.capacity"
              :min="1"
              :max="1000"
              :step="1"
              controls-position="right"
              class="full-width"
            />
          </el-form-item>
          <el-form-item label="GPU 型号">
            <el-input v-model="form.gpuModel" placeholder="例如：RTX 4090" />
          </el-form-item>
          <el-form-item label="GPU 数量">
            <el-input-number
              v-model="form.gpuCount"
              :min="0"
              :max="64"
              :step="1"
              controls-position="right"
              class="full-width"
            />
          </el-form-item>
        </div>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="submit">
          {{ dialogMode === 'edit' ? '保存修改' : '创建节点' }}
        </el-button>
      </template>
    </el-dialog>

    <el-dialog
      v-model="healthVisible"
      :title="'节点健康检查 · ' + (healthNode?.name || '')"
      width="min(540px, 94vw)"
    >
      <div v-loading="healthLoading" class="health-body">
        <el-alert
          v-if="health"
          :type="health.ok ? 'success' : 'error'"
          :title="health.summary"
          :closable="false"
          show-icon
        />
        <div v-if="healthNode" class="health-target">
          <span class="muted small">探测目标</span>
          <span class="mono">{{ healthNode.host }}:{{ healthNode.agentPort }}</span>
        </div>
        <pre v-if="health?.raw" class="code-view">{{ health.raw }}</pre>
      </div>
      <template #footer>
        <el-button @click="healthVisible = false">关闭</el-button>
        <el-button type="primary" :loading="healthLoading" @click="checkHealth(healthNode)">
          重新探测
        </el-button>
      </template>
    </el-dialog>

    <el-drawer
      v-model="poolVisible"
      :title="'节点池 · ' + (poolNode?.name || '')"
      size="min(840px, 96vw)"
    >
      <div class="pool-body">
        <div class="pool-target">
          <div class="cell-stack">
            <span class="muted small">node-agent 地址</span>
            <span class="mono">{{ poolNode?.agentUrl || '未配置 agentUrl' }}</span>
          </div>
          <div class="spacer" />
          <span v-if="poolFetchedAt" class="muted small">更新于 {{ poolUpdatedText }}</span>
          <el-button
            size="small"
            :loading="poolLoading"
            :disabled="!poolNode?.agentUrl"
            @click="loadPool"
          >
            <AppIcon name="refresh" :size="14" />
            <span class="btn-text">刷新池状态</span>
          </el-button>
        </div>

        <el-alert
          v-if="poolError"
          type="error"
          :title="poolError"
          :closable="false"
          show-icon
        />

        <div v-loading="poolLoading" class="pool-content">
          <template v-if="poolStats">
            <div class="pool-metrics">
              <div class="metric ready">
                <span>就绪</span>
                <b>{{ poolStats.ready }}</b>
              </div>
              <div class="metric allocated">
                <span>已分配</span>
                <b>{{ poolStats.allocated }}</b>
              </div>
              <div class="metric">
                <span>上限</span>
                <b>{{ poolStats.capacity }}</b>
              </div>
              <div class="metric">
                <span>池内 VM</span>
                <b>{{ poolStats.total }}</b>
              </div>
            </div>

            <div class="pool-usage">
              <div class="pool-usage-head">
                <span class="muted small">分配率</span>
                <span class="small">
                  {{ poolStats.allocated }} / {{ poolStats.capacity }} 路
                </span>
              </div>
              <el-progress
                :percentage="poolUsagePercent"
                :stroke-width="8"
                :color="poolUsagePercent >= 90 ? '#dc2626' : '#2563eb'"
              />
              <div class="pool-sub">
                创建中 {{ poolStats.creating }} · 重置中 {{ poolStats.resetting }} · 失败
                {{ poolStats.failed }} · 预热水位 {{ poolStats.prewarmTarget }}
              </div>
            </div>

            <el-alert
              v-if="poolStats.degraded"
              type="warning"
              :closable="false"
              show-icon
              title="节点池处于降级状态，请检查 node-agent 日志与 Hyper-V/GPU-P 状态。"
            />

            <div class="pool-section">
              <div class="pool-section-head">
                <b>池分组</b>
                <span class="muted small">{{ poolGroups.length }} 组</span>
              </div>
              <el-table v-if="poolGroups.length" :data="poolGroups" size="small" style="width: 100%">
                <el-table-column label="镜像" min-width="120">
                  <template #default="{ row }">
                    <span class="mono">{{ row.imageId || '—' }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="游戏" min-width="100">
                  <template #default="{ row }">
                    <span class="mono">{{ row.gameId || '—' }}</span>
                  </template>
                </el-table-column>
                <el-table-column prop="ready" label="就绪" width="70" />
                <el-table-column prop="allocated" label="已分配" width="80" />
                <el-table-column prop="creating" label="创建中" width="80" />
                <el-table-column prop="resetting" label="重置中" width="80" />
                <el-table-column prop="failed" label="失败" width="70" />
                <el-table-column prop="prewarmCount" label="预热水位" width="90" />
                <el-table-column label="状态" width="90">
                  <template #default="{ row }">
                    <el-tag v-if="row.draining" size="small" type="info" effect="plain">下线中</el-tag>
                    <span v-else class="muted small">活跃</span>
                  </template>
                </el-table-column>
                <template #empty>
                  <el-empty description="暂无池分组" :image-size="60" />
                </template>
              </el-table>
              <div v-else class="muted small empty-line">node-agent 未返回池分组信息。</div>
            </div>

            <div class="pool-section">
              <div class="pool-section-head">
                <b>虚拟机列表</b>
                <span class="muted small">{{ poolVms.length }} 台</span>
              </div>
              <el-table v-if="poolVms.length" :data="poolVms" size="small" style="width: 100%">
                <el-table-column label="虚拟机" min-width="130">
                  <template #default="{ row }">
                    <span class="mono">{{ row.vmName || row.name || '—' }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="状态" width="90">
                  <template #default="{ row }">
                    <el-tag size="small" effect="light" :type="vmStateMeta(row.state).type">
                      {{ vmStateMeta(row.state).label }}
                    </el-tag>
                  </template>
                </el-table-column>
                <el-table-column label="镜像 / 游戏" min-width="120">
                  <template #default="{ row }">
                    <span class="mono">{{ row.imageId || '—' }}</span>
                    <span class="muted small"> / {{ row.gameId || '—' }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="会话" min-width="110">
                  <template #default="{ row }">
                    <span class="mono">{{ row.sessionId || '—' }}</span>
                  </template>
                </el-table-column>
                <el-table-column label="重置 / 失败" width="100">
                  <template #default="{ row }">
                    {{ row.resets || 0 }} / {{ row.failures || 0 }}
                  </template>
                </el-table-column>
                <el-table-column label="最近分配" min-width="140">
                  <template #default="{ row }">
                    {{ formatDateTime(row.allocatedAt) }}
                  </template>
                </el-table-column>
                <el-table-column label="最近错误" min-width="140">
                  <template #default="{ row }">
                    <span v-if="row.lastError" class="muted small error-text" :title="row.lastError">
                      {{ row.lastError }}
                    </span>
                    <span v-else class="muted small">—</span>
                  </template>
                </el-table-column>
                <template #empty>
                  <el-empty description="暂无虚拟机" :image-size="60" />
                </template>
              </el-table>
              <div v-else class="pool-empty-vms">
                <el-empty description="未获取到虚拟机明细" :image-size="60" />
                <p class="muted small">
                  node-agent 的 GET /api/pool 当前只返回池汇总，不包含单台 VM 明细；可参考上方池分组，
                  或确认 node-agent 版本是否提供虚拟机列表。
                </p>
              </div>
            </div>

            <el-collapse v-if="poolRaw" class="pool-raw">
              <el-collapse-item title="原始返回 JSON" name="raw">
                <pre class="code-view pool-code">{{ poolRaw }}</pre>
              </el-collapse-item>
            </el-collapse>
          </template>

          <template v-else-if="!poolLoading && !poolError">
            <el-empty description="未获取到节点池数据" :image-size="80" />
          </template>

          <template v-else-if="poolData && !poolLoading">
            <el-alert
              type="warning"
              :closable="false"
              show-icon
              title="节点池返回的数据结构无法识别（缺少 ready/allocated/capacity），以下为原始内容。"
            />
            <pre v-if="poolRaw" class="code-view pool-code">{{ poolRaw }}</pre>
          </template>
        </div>
      </div>
    </el-drawer>
  </div>
</template>

<style scoped>
.btn-text {
  margin-left: 6px;
}

.node-name b {
  display: block;
  font-size: 13.5px;
  color: var(--ink-900);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.node-name span {
  display: block;
  margin-top: 3px;
  font-size: 11.5px;
  color: var(--ink-400);
}

.cell-stack {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.url-line {
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.load-cell {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12.5px;
  color: var(--ink-600);
}

.reported-hint {
  font-size: 11.5px;
  line-height: 1.4;
  color: var(--warning);
}

.heartbeat {
  display: flex;
  flex-direction: column;
  gap: 3px;
  font-size: 12.5px;
  color: var(--ink-700);
}

.heartbeat.stale {
  color: var(--ink-400);
}

.hb-time {
  font-variant-numeric: tabular-nums;
}

.hb-age {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: 11.5px;
  color: var(--ink-400);
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
}

.span-2 {
  grid-column: 1 / -1;
}

.form-tip {
  margin-top: 4px;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--ink-400);
}

.full-width {
  width: 100%;
}

.health-body {
  display: flex;
  flex-direction: column;
  gap: 14px;
  min-height: 80px;
}

.health-target {
  display: flex;
  align-items: center;
  gap: 10px;
}

.pool-body {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 120px;
}

.pool-target {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: #f8fafc;
}

.pool-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-height: 160px;
}

.pool-metrics {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 12px;
}

.metric {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 14px 16px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: #fff;
}

.metric span {
  font-size: 12px;
  color: var(--ink-500);
}

.metric b {
  font-size: 24px;
  line-height: 1.1;
  font-variant-numeric: tabular-nums;
  color: var(--ink-900);
}

.metric.ready b {
  color: var(--success);
}

.metric.allocated b {
  color: var(--brand-600);
}

.pool-usage {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 14px 16px;
  border: 1px solid var(--line);
  border-radius: 12px;
  background: #fff;
}

.pool-usage-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.pool-sub {
  font-size: 12px;
  color: var(--ink-500);
}

.pool-section {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.pool-section-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
}

.pool-section-head b {
  font-size: 14px;
  color: var(--ink-800);
}

.empty-line {
  padding: 12px 0;
}

.pool-empty-vms {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 8px 12px 12px;
  border: 1px dashed var(--line);
  border-radius: 10px;
  text-align: center;
}

.pool-empty-vms p {
  max-width: 520px;
  line-height: 1.6;
}

.error-text {
  display: inline-block;
  max-width: 180px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: bottom;
}

.pool-code {
  max-height: 320px;
  min-height: 100px;
}

.pool-raw {
  border-top: 1px solid var(--line-soft);
  padding-top: 4px;
}

@media (max-width: 720px) {
  .form-grid {
    grid-template-columns: 1fr;
  }

  .span-2 {
    grid-column: auto;
  }

  .pool-metrics {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .pool-target {
    flex-wrap: wrap;
  }
}
</style>
