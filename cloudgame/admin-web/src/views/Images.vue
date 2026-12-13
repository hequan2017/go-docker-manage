<script setup>
import { computed, nextTick, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asPage } from '../utils/data'
import {
  IMAGE_KIND_OPTIONS,
  IMAGE_STATUS_OPTIONS,
  formatDateTime,
  imageKindMeta,
  statusMeta,
} from '../utils/format'

const loading = ref(false)
const saving = ref(false)
const statusUpdatingId = ref(null)
const images = ref([])
const loadError = ref('')
// 父镜像下拉框与 parentLabel 需要完整镜像目录；列表本身走服务端分页。
const catalogImages = ref([])
// 服务端分页：page 从 1 开始，默认 20/页；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let loadSeq = 0

// kind/status 由服务端过滤，筛选变化时回到第 1 页。
const kindFilter = ref('')
const statusFilter = ref('')

const dialogVisible = ref(false)
const dialogMode = ref('create')
const editingId = ref(null)
const formRef = ref(null)

function defaultForm() {
  return {
    name: '',
    kind: 'system',
    version: '',
    parentId: null,
    path: '',
    sizeGb: 40,
    notes: '',
  }
}

const form = reactive(defaultForm())

const rules = {
  name: [
    { required: true, message: '请输入镜像名称', trigger: 'blur' },
    { max: 60, message: '名称不超过 60 个字符', trigger: 'blur' },
  ],
  kind: [{ required: true, message: '请选择镜像类型', trigger: 'change' }],
  version: [
    { required: true, message: '请输入镜像版本', trigger: 'blur' },
    { max: 40, message: '版本号不超过 40 个字符', trigger: 'blur' },
  ],
  path: [
    { required: true, message: '请输入镜像文件路径', trigger: 'blur' },
    { max: 260, message: '路径不超过 260 个字符', trigger: 'blur' },
  ],
  parentId: [
    {
      validator: (rule, value, callback) => {
        if (form.kind === 'game' && !Number(value)) {
          return callback(new Error('游戏镜像必须选择父系统镜像'))
        }
        callback()
      },
      trigger: 'change',
    },
  ],
}

const counts = computed(() => {
  const result = { system: 0, game: 0, building: 0, ready: 0, deprecated: 0 }
  for (const image of images.value) {
    if (result[image.kind] !== undefined) result[image.kind] += 1
    if (result[image.status] !== undefined) result[image.status] += 1
  }
  return result
})

// game 镜像只能挂在 system 镜像下；编辑时排除自己，避免形成自引用。
const systemImageOptions = computed(() =>
  catalogImages.value.filter((image) => image.kind === 'system' && image.id !== editingId.value),
)

function parentLabel(row) {
  const parentId = Number(row.parentId)
  if (!parentId) return '未设置'
  const parent =
    catalogImages.value.find((image) => image.id === parentId) ||
    images.value.find((image) => image.id === parentId)
  if (!parent) return '#' + parentId
  return parent.name + '（' + statusMeta('image', parent.status).label + '）'
}

// 镜像状态只能在 building / ready / deprecated 之间切换；按钮文案按当前状态推导。
function statusAction(row) {
  if (row.status === 'building') {
    return {
      next: 'ready',
      label: '设为就绪',
      success: '镜像已设为就绪',
      tip: '设为就绪后即可用于创建部署任务。',
      buttonType: 'success',
    }
  }
  if (row.status === 'ready') {
    return {
      next: 'deprecated',
      label: '标记弃用',
      success: '镜像已标记弃用',
      tip: '弃用后不再建议用于新任务，已有镜像链与部署任务不受影响。',
      buttonType: 'warning',
    }
  }
  if (row.status === 'deprecated') {
    return {
      next: 'ready',
      label: '恢复就绪',
      success: '镜像已恢复就绪',
      tip: '恢复就绪后可以重新下发部署任务。',
      buttonType: 'success',
    }
  }
  return null
}

async function load() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const params = { page: paging.page, pageSize: paging.pageSize }
    if (kindFilter.value) params.kind = kindFilter.value
    if (statusFilter.value) params.status = statusFilter.value
    const data = await adminApi.images(params)
    if (seq !== loadSeq) return
    const page = asPage(data, paging.pageSize)
    images.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    if (seq === loadSeq) loadError.value = '镜像列表加载失败：' + (error.bizMessage || '未知错误')
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

// 不带 page 拉全量镜像目录（老接口同样返回数组），供父镜像选择与名称回显使用。
async function loadCatalog() {
  try {
    const data = await adminApi.images({}, { silent: true })
    catalogImages.value = asPage(data, 1000).items
  } catch (error) {
    // 目录只是辅助数据，失败时保留上一次结果，不覆盖列表错误提示。
  }
}

async function refreshAll() {
  await Promise.all([load(), loadCatalog()])
}

function reloadFromFirstPage() {
  paging.page = 1
  load()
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

watch([kindFilter, statusFilter], reloadFromFirstPage)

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
    kind: row.kind || 'system',
    version: row.version || '',
    parentId: Number(row.parentId) || null,
    path: row.path || '',
    sizeGb: Number(row.sizeGb) || 0,
    notes: row.notes || '',
  })
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function onKindChange(value) {
  if (value !== 'game') form.parentId = null
  nextTick(() => formRef.value?.clearValidate('parentId'))
}

function buildPayload() {
  return {
    name: form.name.trim(),
    kind: form.kind,
    version: form.version.trim(),
    parentId: form.kind === 'game' ? Number(form.parentId) || 0 : 0,
    path: form.path.trim(),
    sizeGb: Number(form.sizeGb) || 0,
    notes: form.notes.trim(),
  }
}

async function submit() {
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  saving.value = true
  try {
    if (dialogMode.value === 'edit') {
      await adminApi.updateImage(editingId.value, buildPayload())
      ElMessage.success('镜像已更新')
    } else {
      await adminApi.createImage(buildPayload())
      ElMessage.success('镜像已创建，默认状态为「构建中」，制作完成后请点击「设为就绪」')
    }
    dialogVisible.value = false
    await refreshAll()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    saving.value = false
  }
}

async function changeStatus(row) {
  const action = statusAction(row)
  if (!action) return
  try {
    await ElMessageBox.confirm(
      '确定要把镜像「' + row.name + '」' + action.label + '吗？' + action.tip,
      action.label,
      { confirmButtonText: action.label, cancelButtonText: '取消', type: 'warning' },
    )
  } catch (error) {
    return
  }

  statusUpdatingId.value = row.id
  try {
    await adminApi.updateImageStatus(row.id, action.next)
    ElMessage.success(action.success)
    await refreshAll()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    statusUpdatingId.value = null
  }
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(
      '删除镜像「' +
        row.name +
        '」后不可恢复；若仍有子镜像或未完成部署任务引用，控制面会拒绝删除（409）。确定继续吗？',
      '删除镜像',
      { confirmButtonText: '删除', cancelButtonText: '取消', type: 'error' },
    )
  } catch (error) {
    return
  }
  try {
    await adminApi.deleteImage(row.id)
    ElMessage.success('镜像已删除')
    await refreshAll()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  }
}

onMounted(() => {
  load()
  loadCatalog()
})
</script>

<template>
  <div class="page">
    <PageHeader
      title="镜像管理"
      subtitle="登记系统母盘与游戏增量盘，维护版本、父盘与就绪状态；重装/更新任务按这里的镜像下发"
    >
      <template #actions>
        <el-button :loading="loading" @click="refreshAll">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <AppIcon name="plus" :size="16" />
          <span class="btn-text">新建镜像</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-select v-model="kindFilter" placeholder="全部类型" clearable class="filter-select">
          <el-option label="全部类型" value="" />
          <el-option
            v-for="item in IMAGE_KIND_OPTIONS"
            :key="item.value"
            :label="item.label"
            :value="item.value"
          />
        </el-select>
        <el-select v-model="statusFilter" placeholder="全部状态" clearable class="filter-select">
          <el-option label="全部状态" value="" />
          <el-option
            v-for="item in IMAGE_STATUS_OPTIONS"
            :key="item.value"
            :label="item.label"
            :value="item.value"
          />
        </el-select>
        <span class="summary muted small">
          共 {{ paging.total }} 个 · 本页系统 {{ counts.system }} · 游戏 {{ counts.game }} · 就绪
          {{ counts.ready }} · 构建中 {{ counts.building }} · 已弃用 {{ counts.deprecated }}
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="images" style="width: 100%">
        <el-table-column label="镜像" min-width="200">
          <template #default="{ row }">
            <div class="name-cell">
              <b :title="row.name">{{ row.name }}</b>
              <div class="name-sub">
                <el-tag size="small" effect="light" :type="imageKindMeta(row.kind).type">
                  {{ imageKindMeta(row.kind).label }}
                </el-tag>
                <span>ID {{ row.id }} · v{{ row.version || '—' }}</span>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="父镜像" min-width="140">
          <template #default="{ row }">
            <span v-if="row.kind === 'game'" class="parent-cell">{{ parentLabel(row) }}</span>
            <span v-else class="muted small">—（系统底座）</span>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="85">
          <template #default="{ row }">
            <StatusTag kind="image" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="容量" width="75">
          <template #default="{ row }">
            <span v-if="Number(row.sizeGb) > 0">{{ row.sizeGb }} GB</span>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="镜像路径" min-width="150" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="mono">{{ row.path || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="备注" min-width="110" show-overflow-tooltip>
          <template #default="{ row }">
            <span class="notes-cell">{{ row.notes || '—' }}</span>
          </template>
        </el-table-column>
        <el-table-column label="创建时间" width="140">
          <template #default="{ row }">
            {{ formatDateTime(row.createdAt) }}
          </template>
        </el-table-column>
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button
                v-if="statusAction(row)"
                link
                :type="statusAction(row).buttonType"
                :loading="statusUpdatingId === row.id"
                @click="changeStatus(row)"
              >
                {{ statusAction(row).label }}
              </el-button>
              <el-button link type="danger" @click="remove(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty
            :description="
              kindFilter || statusFilter ? '当前筛选条件下没有镜像' : '暂无镜像，点击右上角新建'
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
        :disabled="loading"
        @page-change="onPageChange"
        @size-change="onPageSizeChange"
      />
    </section>

    <el-dialog
      v-model="dialogVisible"
      :title="dialogMode === 'edit' ? '编辑镜像' : '新建镜像'"
      width="min(660px, 94vw)"
      destroy-on-close
    >
      <el-form ref="formRef" :model="form" :rules="rules" label-position="top">
        <el-alert
          v-if="dialogMode === 'create'"
          class="create-hint"
          type="info"
          :closable="false"
          show-icon
          title="新登记镜像默认状态为「构建中」，制作完成后请在列表点击「设为就绪」。"
        />
        <div class="form-grid">
          <el-form-item label="镜像名称" prop="name" class="span-2">
            <el-input v-model="form.name" maxlength="60" show-word-limit placeholder="例如：win11-23h2-base" />
          </el-form-item>
          <el-form-item label="类型" prop="kind">
            <el-select v-model="form.kind" class="full-width" @change="onKindChange">
              <el-option
                v-for="item in IMAGE_KIND_OPTIONS"
                :key="item.value"
                :label="item.label"
                :value="item.value"
              />
            </el-select>
          </el-form-item>
          <el-form-item label="版本" prop="version">
            <el-input v-model="form.version" maxlength="40" placeholder="例如：2026.12.1" />
          </el-form-item>
          <el-form-item v-if="form.kind === 'game'" label="父系统镜像" prop="parentId">
            <el-select
              v-model="form.parentId"
              class="full-width"
              filterable
              clearable
              placeholder="选择作为底座的系统镜像"
            >
              <el-option
                v-for="item in systemImageOptions"
                :key="item.id"
                :label="item.name + ' · v' + (item.version || '—') + '（' + statusMeta('image', item.status).label + '）'"
                :value="item.id"
              />
            </el-select>
            <div v-if="!systemImageOptions.length" class="hint">
              暂无系统镜像，请先创建 system 类型镜像。
            </div>
          </el-form-item>
          <el-form-item label="容量（GB）">
            <el-input-number
              v-model="form.sizeGb"
              :min="0"
              :max="10240"
              :step="1"
              :precision="0"
              controls-position="right"
              class="full-width"
            />
          </el-form-item>
          <el-form-item label="镜像文件路径" prop="path" class="span-2">
            <el-input
              v-model="form.path"
              maxlength="260"
              placeholder="C:\cg\images\win11-23h2-base\system.vhdx"
            />
            <div class="hint">节点侧统一使用 C:\cg\images\&lt;image&gt;\system.vhdx 作为母盘路径。</div>
          </el-form-item>
          <el-form-item label="备注" class="span-2">
            <el-input
              v-model="form.notes"
              type="textarea"
              :rows="3"
              maxlength="500"
              show-word-limit
              placeholder="例如：驱动 552.22 + cg-agent 0.1"
            />
          </el-form-item>
        </div>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="submit">
          {{ dialogMode === 'edit' ? '保存修改' : '创建镜像' }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.btn-text {
  margin-left: 6px;
}

.filter-select {
  width: 140px;
}

.summary {
  white-space: nowrap;
}

.name-cell {
  min-width: 0;
}

.name-cell b {
  display: block;
  font-size: 13.5px;
  color: var(--ink-900);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.name-sub {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 3px;
  min-width: 0;
}

.name-sub span {
  font-size: 11.5px;
  color: var(--ink-400);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.parent-cell {
  font-size: 12.5px;
  color: var(--ink-700);
}

.notes-cell {
  font-size: 12.5px;
  color: var(--ink-600);
}

.form-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 0 16px;
}

.form-grid .span-2 {
  grid-column: span 2;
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

.create-hint {
  margin-bottom: 14px;
}

@media (max-width: 720px) {
  .filter-select {
    width: 100%;
  }
  .summary {
    white-space: normal;
  }
  .form-grid {
    grid-template-columns: 1fr;
  }
  .form-grid .span-2 {
    grid-column: span 1;
  }
}
</style>
