<script setup>
import { nextTick, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asList } from '../utils/data'
import { formatDateTime, usagePercent } from '../utils/format'

const loading = ref(false)
const saving = ref(false)
const checkingId = ref(null)
const nodes = ref([])

const dialogVisible = ref(false)
const dialogMode = ref('create')
const editingId = ref(null)
const formRef = ref(null)

function defaultForm() {
  return {
    name: '',
    region: '华东-1',
    host: '',
    agentPort: 9443,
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
  capacity: [{ required: true, message: '请输入并发路数', trigger: 'blur' }],
}

const statusOptions = [
  { value: 'online', label: '在线' },
  { value: 'offline', label: '离线' },
  { value: 'maintenance', label: '维护中' },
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

async function load() {
  if (loading.value) return
  loading.value = true
  try {
    nodes.value = asList(await adminApi.nodes())
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    loading.value = false
  }
}

function openCreate() {
  dialogMode.value = 'create'
  editingId.value = null
  Object.assign(form, defaultForm())
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function openEdit(row) {
  dialogMode.value = 'edit'
  editingId.value = row.id
  Object.assign(form, {
    name: row.name || '',
    region: row.region || '',
    host: row.host || '',
    agentPort: Number(row.agentPort) || 9443,
    status: row.status || 'offline',
    capacity: Number(row.capacity) || 0,
    gpuModel: row.gpuModel || '',
    gpuCount: Number(row.gpuCount) || 0,
  })
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function buildPayload() {
  return {
    name: form.name.trim(),
    region: form.region.trim(),
    host: form.host.trim(),
    agentPort: Number(form.agentPort) || 0,
    status: form.status,
    capacity: Number(form.capacity) || 0,
    gpuModel: form.gpuModel.trim(),
    gpuCount: Number(form.gpuCount) || 0,
  }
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

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader
      title="节点管理"
      subtitle="维护 Windows 串流节点与 agent 接入信息，健康检查通过 TCP 探测 host:agentPort"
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

    <section class="surface panel">
      <el-table v-loading="loading" :data="nodes" style="width: 100%">
        <el-table-column label="节点" min-width="190">
          <template #default="{ row }">
            <div class="node-name">
              <b>{{ row.name }}</b>
              <span>ID {{ row.id }} · {{ row.region || '未设置区域' }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="接入地址" min-width="150">
          <template #default="{ row }">
            <span class="mono">{{ row.host }}:{{ row.agentPort }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="95">
          <template #default="{ row }">
            <StatusTag kind="node" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="负载" min-width="150">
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
            </div>
          </template>
        </el-table-column>
        <el-table-column label="GPU" min-width="135">
          <template #default="{ row }">
            {{ row.gpuModel || '未标注' }}
            <span class="muted small"> × {{ row.gpuCount || 0 }}</span>
          </template>
        </el-table-column>
        <el-table-column label="最后心跳" min-width="145">
          <template #default="{ row }">
            {{ formatDateTime(row.lastHeartbeatAt) }}
          </template>
        </el-table-column>
        <el-table-column label="操作" width="200" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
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
    </section>

    <el-dialog
      v-model="dialogVisible"
      :title="dialogMode === 'edit' ? '编辑节点' : '新建节点'"
      width="min(620px, 94vw)"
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
          <el-form-item label="状态">
            <el-select v-model="form.status">
              <el-option v-for="item in statusOptions" :key="item.value" :label="item.label" :value="item.value" />
            </el-select>
          </el-form-item>
          <el-form-item label="并发容量（路）" prop="capacity">
            <el-input-number
              v-model="form.capacity"
              :min="0"
              :max="999"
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
}

.node-name span {
  display: block;
  margin-top: 3px;
  font-size: 11.5px;
  color: var(--ink-400);
}

.load-cell {
  display: flex;
  flex-direction: column;
  gap: 6px;
  font-size: 12.5px;
  color: var(--ink-600);
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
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

@media (max-width: 720px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
</style>
