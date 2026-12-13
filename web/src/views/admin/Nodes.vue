<script setup>
import { nextTick, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox, ElNotification } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'

const nodes = ref([])
const loading = ref(false)
const loadError = ref('')
const healthLoading = ref(0)

const dialogVisible = ref(false)
const dialogLoading = ref(false)
const dialogRef = ref(null)
const editing = ref(null)
const form = reactive({
  name: '',
  host: '',
  dockerApiUrl: '',
  description: '',
  gpuModel: '',
  gpuCount: 1,
})

const rules = {
  name: [{ required: true, message: '请输入节点名称', trigger: 'blur' }],
  host: [{ required: true, message: '请输入节点主机地址', trigger: 'blur' }],
  dockerApiUrl: [
    { required: true, message: '请输入 Docker API 地址', trigger: 'blur' },
    {
      pattern: /^(tcp|http|https|unix):\/\/.+/,
      message: '地址需以 tcp://、http://、https:// 或 unix:// 开头',
      trigger: 'blur',
    },
  ],
  gpuModel: [{ required: true, message: '请输入 GPU 型号', trigger: 'blur' }],
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const list = await adminApi.nodes()
    nodes.value = Array.isArray(list) ? list : []
  } catch (error) {
    loadError.value = error?.bizMessage || '节点列表加载失败'
    nodes.value = []
  } finally {
    loading.value = false
  }
}

function openCreate() {
  editing.value = null
  Object.assign(form, {
    name: '',
    host: '',
    dockerApiUrl: 'tcp://127.0.0.1:2375',
    description: '',
    gpuModel: '',
    gpuCount: 1,
  })
  dialogVisible.value = true
  nextTick(() => dialogRef.value?.clearValidate())
}

function openEdit(row) {
  editing.value = row
  Object.assign(form, {
    name: row.name || '',
    host: row.host || '',
    dockerApiUrl: row.dockerApiUrl || '',
    description: row.description || '',
    gpuModel: row.gpuModel || '',
    gpuCount: Number(row.gpuCount || 0),
  })
  dialogVisible.value = true
  nextTick(() => dialogRef.value?.clearValidate())
}

async function submit() {
  const valid = await dialogRef.value?.validate().catch(() => false)
  if (!valid) return
  dialogLoading.value = true
  const payload = {
    name: form.name.trim(),
    host: form.host.trim(),
    dockerApiUrl: form.dockerApiUrl.trim(),
    description: form.description.trim(),
    gpuModel: form.gpuModel.trim(),
    gpuCount: Number(form.gpuCount || 0),
  }
  try {
    if (editing.value) {
      await adminApi.updateNode(editing.value.id, payload)
      ElMessage.success('节点已更新')
    } else {
      await adminApi.createNode(payload)
      ElMessage.success('节点创建成功')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    dialogLoading.value = false
  }
}

async function checkHealth(row) {
  healthLoading.value = row.id
  try {
    const result = await adminApi.health(row.id)
    const message = [result?.message, result?.dockerVersion ? 'Docker ' + result.dockerVersion : '']
      .filter(Boolean)
      .join(' · ') || '节点未返回详细信息'
    ElNotification({
      title: result?.ok ? '节点健康检查通过' : '节点健康检查失败',
      message,
      type: result?.ok ? 'success' : 'warning',
      duration: 5000,
    })
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    healthLoading.value = 0
  }
}

async function removeNode(row) {
  try {
    await ElMessageBox.confirm(
      '确定删除节点「' + row.name + '」吗？删除后该节点上的容器将不再受平台管理。',
      '删除节点',
      { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  try {
    await adminApi.deleteNode(row.id)
    ElMessage.success('节点已删除')
    await load()
  } catch (error) {
    // 拦截器统一提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="节点管理" subtitle="接入 GPU 节点的 Docker API，管理 GPU 型号、卡数与健康状态。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" @click="openCreate">新增节点</el-button>
    </PageHeader>

    <section class="surface panel">
      <el-table v-loading="loading" :data="nodes" row-key="id">
        <el-table-column label="节点" min-width="150">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name }}</div>
            <div class="cell-sub">#{{ row.id }} · {{ row.host || '未填写主机' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="Docker API" min-width="160">
          <template #default="{ row }">
            <el-tooltip :content="row.dockerApiUrl || '—'" placement="top">
              <span class="api-url mono">{{ row.dockerApiUrl || '—' }}</span>
            </el-tooltip>
          </template>
        </el-table-column>
        <el-table-column label="GPU 配置" min-width="135">
          <template #default="{ row }">
            <div class="gpu-cell">
              <AppIcon name="chip" :size="14" />
              <span>{{ row.gpuModel || '未配置' }} × {{ row.gpuCount || 0 }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="96">
          <template #default="{ row }">
            <StatusTag kind="node" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="描述" min-width="150">
          <template #default="{ row }">
            <span class="muted">{{ row.description || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="150" prop="createdAt" />
        <el-table-column label="操作" width="190" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button
                link
                type="primary"
                :loading="healthLoading === row.id"
                @click="checkHealth(row)"
              >
                健康检查
              </el-button>
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button link type="danger" @click="removeNode(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || '还没有接入 GPU 节点，添加节点后即可上架套餐' "
              :image-size="96"
            >
              <el-button v-if="loadError" @click="load">重新加载</el-button>
              <el-button v-else type="primary" @click="openCreate">新增节点</el-button>
            </el-empty>
          </div>
        </template>
      </el-table>
    </section>

    <el-dialog
      v-model="dialogVisible"
      :title="editing ? '编辑节点' : '新增节点'"
      width="min(620px, 92vw)"
      destroy-on-close
    >
      <el-form ref="dialogRef" :model="form" :rules="rules" label-position="top">
        <div class="form-grid">
          <el-form-item label="节点名称" prop="name">
            <el-input v-model="form.name" placeholder="例如 gpu-node-1" />
          </el-form-item>
          <el-form-item label="主机地址" prop="host">
            <el-input v-model="form.host" placeholder="例如 10.0.0.12" />
          </el-form-item>
        </div>

        <el-form-item label="Docker API 地址" prop="dockerApiUrl">
          <el-input v-model="form.dockerApiUrl" placeholder="tcp://127.0.0.1:2375 或 unix:///var/run/docker.sock" />
          <div class="field-hint">平台通过该地址访问节点 Docker Engine，支持 tcp:// 与 unix://。</div>
        </el-form-item>

        <div class="form-grid">
          <el-form-item label="GPU 型号" prop="gpuModel">
            <el-input v-model="form.gpuModel" placeholder="例如 RTX 4090 / A100" />
          </el-form-item>
          <el-form-item label="GPU 数量" prop="gpuCount">
            <el-input-number v-model="form.gpuCount" :min="0" :max="64" :step="1" class="full-width" />
          </el-form-item>
        </div>

        <el-form-item label="节点描述" prop="description">
          <el-input
            v-model="form.description"
            type="textarea"
            :rows="3"
            maxlength="200"
            show-word-limit
            placeholder="例如：机房 A · 8 卡 RTX 4090 · 万兆网络"
          />
        </el-form-item>
      </el-form>

      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="dialogLoading" @click="submit">
          {{ editing ? '保存修改' : '创建节点' }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.cell-main {
  color: var(--ink-900);
  font-size: 13px;
  font-weight: 600;
  line-height: 1.5;
}

.cell-sub {
  margin-top: 3px;
  color: var(--ink-400);
  font-size: 11.5px;
}

.api-url {
  display: inline-block;
  max-width: 100%;
  padding: 3px 7px;
  border-radius: 5px;
  background: #f1f5f9;
  color: var(--ink-600);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  vertical-align: middle;
}

.gpu-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ink-700);
  font-size: 12.5px;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 2px;
  flex-wrap: wrap;
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 14px;
}

.full-width {
  width: 100%;
}

.field-hint {
  margin-top: 6px;
  color: var(--ink-400);
  font-size: 11.5px;
  line-height: 1.5;
}

@media (max-width: 560px) {
  .form-grid {
    grid-template-columns: 1fr;
  }
}
</style>