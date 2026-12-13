<script setup>
import { nextTick, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { memoryText, money } from '../../utils/format'

const router = useRouter()
const plans = ref([])
const nodes = ref([])
const loading = ref(false)
const loadError = ref('')

const dialogVisible = ref(false)
const dialogLoading = ref(false)
const dialogRef = ref(null)
const editing = ref(null)
const form = reactive({
  name: '',
  gpuModel: '',
  gpuCount: 1,
  cpuCores: 8,
  memoryMb: 32768,
  priceYuan: 5,
  image: 'pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime',
  stock: 1,
  nodeId: null,
  status: 'active',
  description: '',
})

const rules = {
  name: [{ required: true, message: '请输入套餐名称', trigger: 'blur' }],
  gpuModel: [{ required: true, message: '请输入 GPU 型号', trigger: 'blur' }],
  image: [{ required: true, message: '请输入运行时镜像', trigger: 'blur' }],
  priceYuan: [{ required: true, message: '请输入价格', trigger: 'blur' }],
  nodeId: [{ required: true, message: '请选择绑定节点', trigger: 'change' }],
}

function nodeLabel(node) {
  return node.name + ' · ' + (node.gpuModel || '未配置 GPU') + ' × ' + (node.gpuCount || 0)
}

function nodeNameOf(row) {
  if (row.nodeName) return row.nodeName
  const node = nodes.value.find((item) => item.id === row.nodeId)
  return node ? node.name : '—'
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const [planList, nodeList] = await Promise.all([adminApi.plans(), adminApi.nodes()])
    plans.value = Array.isArray(planList) ? planList : []
    nodes.value = Array.isArray(nodeList) ? nodeList : []
  } catch (error) {
    loadError.value = error?.bizMessage || '套餐列表加载失败'
    plans.value = []
  } finally {
    loading.value = false
  }
}

function openCreate() {
  if (!nodes.value.length) {
    ElMessage.warning('请先在节点管理中接入一个 GPU 节点')
    router.push('/admin/nodes')
    return
  }
  editing.value = null
  Object.assign(form, {
    name: '',
    gpuModel: '',
    gpuCount: 1,
    cpuCores: 8,
    memoryMb: 32768,
    priceYuan: 5,
    image: 'pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime',
    stock: 1,
    nodeId: nodes.value[0].id,
    status: 'active',
    description: '',
  })
  dialogVisible.value = true
  nextTick(() => dialogRef.value?.clearValidate())
}

function openEdit(row) {
  editing.value = row
  Object.assign(form, {
    name: row.name || '',
    gpuModel: row.gpuModel || '',
    gpuCount: Number(row.gpuCount || 1),
    cpuCores: Number(row.cpuCores || 1),
    memoryMb: Number(row.memoryMb || 1024),
    priceYuan: Number(row.pricePerHourCents || 0) / 100,
    image: row.image || '',
    stock: Number(row.stock || 0),
    nodeId: row.nodeId || (nodes.value[0] ? nodes.value[0].id : null),
    status: row.status || 'active',
    description: row.description || '',
  })
  dialogVisible.value = true
  nextTick(() => dialogRef.value?.clearValidate())
}

function buildPayload(status) {
  return {
    name: form.name.trim(),
    gpuModel: form.gpuModel.trim(),
    gpuCount: Number(form.gpuCount || 0),
    cpuCores: Number(form.cpuCores || 0),
    memoryMb: Number(form.memoryMb || 0),
    pricePerHourCents: Math.round(Number(form.priceYuan || 0) * 100),
    image: form.image.trim(),
    stock: Number(form.stock || 0),
    nodeId: form.nodeId,
    status: status || form.status,
    description: form.description.trim(),
  }
}

async function submit() {
  const valid = await dialogRef.value?.validate().catch(() => false)
  if (!valid) return
  if (Number(form.priceYuan) <= 0) {
    ElMessage.warning('价格必须大于 0')
    return
  }
  dialogLoading.value = true
  try {
    if (editing.value) {
      await adminApi.updatePlan(editing.value.id, buildPayload())
      ElMessage.success('套餐已更新')
    } else {
      await adminApi.createPlan(buildPayload())
      ElMessage.success('套餐创建成功')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    dialogLoading.value = false
  }
}

async function toggleStatus(row, value) {
  const previous = row.status
  row.status = value
  try {
    await adminApi.updatePlan(row.id, {
      name: row.name,
      gpuModel: row.gpuModel,
      gpuCount: Number(row.gpuCount || 0),
      cpuCores: Number(row.cpuCores || 0),
      memoryMb: Number(row.memoryMb || 0),
      pricePerHourCents: Number(row.pricePerHourCents || 0),
      image: row.image,
      stock: Number(row.stock || 0),
      nodeId: row.nodeId,
      status: value,
      description: row.description || '',
    })
    ElMessage.success(value === 'active' ? '套餐已上架' : '套餐已下架')
    await load()
  } catch (error) {
    row.status = previous
  }
}

async function removePlan(row) {
  try {
    await ElMessageBox.confirm(
      '确定删除套餐「' + row.name + '」吗？存在未释放订单时无法删除。',
      '删除套餐',
      { confirmButtonText: '确认删除', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  try {
    await adminApi.deletePlan(row.id)
    ElMessage.success('套餐已删除')
    await load()
  } catch (error) {
    // 拦截器统一提示
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="GPU 套餐管理" subtitle="配置 GPU 规格、价格与库存，绑定节点后即可在 GPU 市场上架。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" @click="openCreate">新建套餐</el-button>
    </PageHeader>

    <el-alert
      v-if="!nodes.length && !loadError"
      type="warning"
      :closable="false"
      show-icon
      title="还没有 GPU 节点，套餐必须绑定节点后才能创建"
      class="page-alert"
    >
      <template #default>
        <el-button link type="primary" @click="router.push('/admin/nodes')">前往节点管理</el-button>
      </template>
    </el-alert>

    <section class="surface panel">
      <el-table v-loading="loading" :data="plans" row-key="id">
        <el-table-column label="套餐" min-width="190">
          <template #default="{ row }">
            <div class="cell-main">{{ row.name }}</div>
            <div class="cell-sub">{{ row.description || '暂无描述' }}</div>
          </template>
        </el-table-column>
        <el-table-column label="GPU" min-width="145">
          <template #default="{ row }">
            <div class="gpu-cell">
              <AppIcon name="chip" :size="14" />
              <span>{{ row.gpuModel }} × {{ row.gpuCount }}</span>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="规格" min-width="165">
          <template #default="{ row }">
            <div class="cell-main">{{ row.cpuCores }} 核 · {{ memoryText(row.memoryMb) }}</div>
            <div class="cell-sub mono">{{ row.image }}</div>
          </template>
        </el-table-column>
        <el-table-column label="价格" width="115">
          <template #default="{ row }">
            <span class="price-text">{{ money(row.pricePerHourCents) }}</span>
            <span class="price-unit">/ 时</span>
          </template>
        </el-table-column>
        <el-table-column label="库存" width="70">
          <template #default="{ row }">{{ row.stock }}</template>
        </el-table-column>
        <el-table-column label="节点" min-width="125">
          <template #default="{ row }">
            <span class="node-text">{{ nodeNameOf(row) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="115">
          <template #default="{ row }">
            <div class="status-cell">
              <el-switch
                :model-value="row.status"
                active-value="active"
                inactive-value="offline"
                inline-prompt
                active-text="上架"
                inactive-text="下架"
                @change="(value) => toggleStatus(row, value)"
              />
            </div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="130" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button link type="danger" @click="removePlan(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || '还没有 GPU 套餐，创建后即可在市场上架' "
              :image-size="96"
            >
              <el-button v-if="loadError" @click="load">重新加载</el-button>
              <el-button v-else-if="nodes.length" type="primary" @click="openCreate">新建套餐</el-button>
              <el-button v-else type="primary" @click="router.push('/admin/nodes')">先添加节点</el-button>
            </el-empty>
          </div>
        </template>
      </el-table>
    </section>

    <el-dialog
      v-model="dialogVisible"
      :title="editing ? '编辑套餐' : '新建套餐'"
      width="min(680px, 92vw)"
      destroy-on-close
    >
      <el-form ref="dialogRef" :model="form" :rules="rules" label-position="top">
        <el-form-item label="套餐名称" prop="name">
          <el-input v-model="form.name" maxlength="64" show-word-limit placeholder="例如 RTX 4090 · 24G 单卡" />
        </el-form-item>

        <div class="form-grid">
          <el-form-item label="GPU 型号" prop="gpuModel">
            <el-input v-model="form.gpuModel" placeholder="例如 RTX 4090 / A100" />
          </el-form-item>
          <el-form-item label="GPU 数量" prop="gpuCount">
            <el-input-number v-model="form.gpuCount" :min="1" :max="16" :step="1" class="full-width" />
          </el-form-item>
        </div>

        <div class="form-grid-3">
          <el-form-item label="CPU 核数" prop="cpuCores">
            <el-input-number v-model="form.cpuCores" :min="1" :max="256" :step="1" class="full-width" />
          </el-form-item>
          <el-form-item label="内存（MB）" prop="memoryMb">
            <el-input-number v-model="form.memoryMb" :min="512" :max="1048576" :step="1024" class="full-width" />
          </el-form-item>
          <el-form-item label="价格（元 / 小时）" prop="priceYuan">
            <el-input-number v-model="form.priceYuan" :min="0.01" :max="100000" :precision="2" :step="1" class="full-width" />
          </el-form-item>
        </div>
        <p class="form-note">内存 {{ memoryText(form.memoryMb) }}，按小时计费，创建订单时预扣 1 小时。</p>

        <el-form-item label="运行时镜像" prop="image">
          <el-input v-model="form.image" placeholder="例如 pytorch/pytorch:2.4.0-cuda12.1-cudnn9-runtime" />
        </el-form-item>

        <div class="form-grid">
          <el-form-item label="库存" prop="stock">
            <el-input-number v-model="form.stock" :min="0" :max="10000" :step="1" class="full-width" />
          </el-form-item>
          <el-form-item label="绑定节点" prop="nodeId">
            <el-select v-model="form.nodeId" placeholder="选择 GPU 节点" class="full-width">
              <el-option v-for="node in nodes" :key="node.id" :label="nodeLabel(node)" :value="node.id" />
            </el-select>
          </el-form-item>
        </div>

        <el-form-item label="上架状态" prop="status">
          <el-radio-group v-model="form.status">
            <el-radio-button value="active">上架在售</el-radio-button>
            <el-radio-button value="offline">暂不销售</el-radio-button>
          </el-radio-group>
        </el-form-item>

        <el-form-item label="套餐描述" prop="description">
          <el-input
            v-model="form.description"
            type="textarea"
            :rows="3"
            maxlength="200"
            show-word-limit
            placeholder="例如：适合推理与微调，预装 CUDA 12.1"
          />
        </el-form-item>
      </el-form>

      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="dialogLoading" @click="submit">
          {{ editing ? '保存修改' : '创建套餐' }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.page-alert {
  margin-bottom: 16px;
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
  line-height: 1.45;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.gpu-cell {
  display: flex;
  align-items: center;
  gap: 6px;
  color: var(--ink-700);
  font-size: 12.5px;
}

.price-text {
  color: var(--ink-900);
  font-size: 14px;
  font-weight: 650;
  font-variant-numeric: tabular-nums;
}

.price-unit {
  color: var(--ink-400);
  font-size: 11px;
}

.node-text {
  color: var(--ink-600);
  font-size: 12.5px;
}

.status-cell {
  display: flex;
  align-items: center;
}

.row-actions {
  display: flex;
  align-items: center;
  gap: 2px;
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 14px;
}

.form-grid-3 {
  display: grid;
  grid-template-columns: 1fr 1fr 1fr;
  gap: 0 14px;
}

.full-width {
  width: 100%;
}

.form-note {
  margin: -8px 0 16px;
  color: var(--ink-400);
  font-size: 11.5px;
}

@media (max-width: 600px) {
  .form-grid,
  .form-grid-3 {
    grid-template-columns: 1fr;
  }
}
</style>