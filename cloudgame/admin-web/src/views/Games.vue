<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asPage, tagList } from '../utils/data'
import {
  CATEGORY_OPTIONS,
  categoryLabel,
  isOnlineStatus,
  money,
  toCents,
} from '../utils/format'

const loading = ref(false)
const saving = ref(false)
const updatingId = ref(null)
const games = ref([])
const loadError = ref('')
const keyword = ref('')
const categoryFilter = ref('')
// 服务端分页：page 从 1 开始，默认 20/页；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let keywordTimer = null
// 请求序号：筛选条件连续变化时只采用最后一次请求的结果，避免慢请求覆盖新数据。
let loadSeq = 0

const dialogVisible = ref(false)
const dialogMode = ref('create')
const editingId = ref(null)
const formRef = ref(null)
// 记录编辑前的 tags 原始类型：后端可能是字符串或数组，回写时保持同一类型。
const originalTags = ref('')

function defaultForm() {
  return {
    name: '',
    category: 'moba',
    platform: 'Windows',
    publisher: '',
    cover: '',
    priceYuan: 0.06,
    description: '',
    tagsText: '',
    sort: 0,
    status: 'online',
  }
}

const form = reactive(defaultForm())

// 控制面 priceLimitCents = 10000，即单价上限 ¥100/分钟，最低 1 分；
// 这里按同样的边界校验，避免填了能通过前端却必然被后端 400 拒绝的价格。
const PRICE_MAX_YUAN = 100

function validatePrice(rule, value, callback) {
  const num = Number(value)
  if (!Number.isFinite(num) || num <= 0) {
    return callback(new Error('单价必须大于 0（最低 0.01 元/分钟）'))
  }
  if (toCents(num) < 1) return callback(new Error('单价至少 1 分/分钟'))
  if (num > PRICE_MAX_YUAN) {
    return callback(new Error('单价不能超过 100 元/分钟（控制面上限 10000 分）'))
  }
  callback()
}

const rules = {
  name: [
    { required: true, message: '请输入游戏名称', trigger: 'blur' },
    { max: 60, message: '名称不超过 60 个字符', trigger: 'blur' },
  ],
  category: [{ required: true, message: '请选择分类', trigger: 'change' }],
  platform: [{ required: true, message: '请输入平台', trigger: 'blur' }],
  priceYuan: [
    { required: true, message: '请输入单价', trigger: 'blur' },
    { validator: validatePrice, trigger: 'blur' },
  ],
}

const categoryOptions = computed(() => {
  const map = new Map(CATEGORY_OPTIONS.map((item) => [item.value, item.label]))
  for (const game of games.value) {
    if (game.category && !map.has(game.category)) map.set(game.category, game.category)
  }
  return [...map.entries()].map(([value, label]) => ({ value, label }))
})

const summary = computed(() => {
  const online = games.value.filter((game) => isOnlineStatus(game.status)).length
  return { total: paging.total, online, offline: games.value.length - online }
})

const COVER_GRADIENTS = [
  'linear-gradient(135deg, #3b82f6, #7c3aed)',
  'linear-gradient(135deg, #06b6d4, #2563eb)',
  'linear-gradient(135deg, #f59e0b, #ef4444)',
  'linear-gradient(135deg, #10b981, #0ea5e9)',
  'linear-gradient(135deg, #ec4899, #8b5cf6)',
]

function coverGradient(row) {
  const seed = String(row.name || row.id || '')
  let hash = 0
  for (let i = 0; i < seed.length; i += 1) {
    hash = (hash * 31 + seed.charCodeAt(i)) % 997
  }
  return COVER_GRADIENTS[hash % COVER_GRADIENTS.length]
}

function coverStyle(row) {
  if (row.cover) return { backgroundImage: 'url("' + row.cover + '")' }
  return { background: coverGradient(row) }
}

function firstChar(name) {
  return String(name || '游').slice(0, 1)
}

async function load({ silent = false } = {}) {
  const seq = ++loadSeq
  loading.value = true
  if (!silent) loadError.value = ''
  try {
    const params = { page: paging.page, pageSize: paging.pageSize }
    const key = keyword.value.trim()
    if (key) params.keyword = key
    if (categoryFilter.value) params.category = categoryFilter.value
    const data = await adminApi.games(params, silent ? { silent: true } : {})
    if (seq !== loadSeq) return
    const page = asPage(data, paging.pageSize)
    games.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    if (seq === loadSeq && !silent) {
      loadError.value = '游戏列表加载失败：' + (error.bizMessage || '未知错误')
    }
  } finally {
    if (seq === loadSeq) loading.value = false
  }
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

watch(categoryFilter, reloadFromFirstPage)

// 关键字输入做 300ms 防抖：筛选变化后回到第 1 页重新查 total。
watch(keyword, () => {
  if (keywordTimer) clearTimeout(keywordTimer)
  keywordTimer = setTimeout(reloadFromFirstPage, 300)
})

function openCreate() {
  dialogMode.value = 'create'
  editingId.value = null
  originalTags.value = ''
  Object.assign(form, defaultForm())
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function openEdit(row) {
  dialogMode.value = 'edit'
  editingId.value = row.id
  originalTags.value = row.tags
  Object.assign(form, {
    name: row.name || '',
    category: row.category || 'moba',
    platform: row.platform || 'Windows',
    publisher: row.publisher || '',
    cover: row.cover || '',
    priceYuan: Number((Number(row.pricePerMinuteCents || 0) / 100).toFixed(2)),
    description: row.description || '',
    tagsText: tagList(row.tags).join(', '),
    sort: Number(row.sort) || 0,
    status: isOnlineStatus(row.status) ? 'online' : 'offline',
  })
  dialogVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

function tagsForPayload() {
  const list = form.tagsText
    .split(/[,，、|]/)
    .map((item) => item.trim())
    .filter(Boolean)
  if (Array.isArray(originalTags.value)) return list
  return list.join(',')
}

function buildPayload() {
  return {
    name: form.name.trim(),
    category: form.category,
    platform: form.platform.trim(),
    publisher: form.publisher.trim(),
    cover: form.cover.trim(),
    description: form.description.trim(),
    pricePerMinuteCents: toCents(form.priceYuan),
    sort: Number(form.sort) || 0,
    status: form.status,
    tags: tagsForPayload(),
  }
}

async function submit() {
  const valid = await formRef.value?.validate().catch(() => false)
  if (!valid) return
  saving.value = true
  try {
    if (dialogMode.value === 'edit') {
      await adminApi.updateGame(editingId.value, buildPayload())
      ElMessage.success('游戏信息已更新')
    } else {
      await adminApi.createGame(buildPayload())
      ElMessage.success('游戏已创建')
    }
    dialogVisible.value = false
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    saving.value = false
  }
}

// 上下架用 PUT 全量回写业务字段，避免后端按整体覆盖时丢字段。
function rowPayload(row, status) {
  return {
    name: row.name,
    category: row.category,
    platform: row.platform,
    publisher: row.publisher,
    cover: row.cover,
    description: row.description,
    pricePerMinuteCents: row.pricePerMinuteCents,
    sort: row.sort,
    tags: row.tags,
    status,
  }
}

async function toggleStatus(row) {
  const online = isOnlineStatus(row.status)
  const actionText = online ? '下架' : '上架'
  const tip = online ? '下架后玩家端将不再展示该游戏。' : '上架后玩家端即可看到并购买该游戏。'
  try {
    await ElMessageBox.confirm('确定要' + actionText + '《' + row.name + '》吗？' + tip, actionText + '游戏', {
      confirmButtonText: actionText,
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch (error) {
    return
  }

  updatingId.value = row.id
  try {
    await adminApi.updateGame(row.id, rowPayload(row, online ? 'offline' : 'online'))
    ElMessage.success('已' + actionText)
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    updatingId.value = null
  }
}

async function remove(row) {
  try {
    await ElMessageBox.confirm(
      '删除《' + row.name + '》后不可恢复，历史会话与订单不受影响。确定继续吗？',
      '删除游戏',
      { confirmButtonText: '删除', cancelButtonText: '取消', type: 'error' },
    )
  } catch (error) {
    return
  }
  try {
    await adminApi.deleteGame(row.id)
    ElMessage.success('已删除')
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  }
}

onMounted(load)

onBeforeUnmount(() => {
  if (keywordTimer) clearTimeout(keywordTimer)
})
</script>

<template>
  <div class="page">
    <PageHeader
      title="游戏管理"
      subtitle="维护游戏库的展示信息、分类与每分钟定价；下架后玩家端不可见"
    >
      <template #actions>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
        <el-button type="primary" @click="openCreate">
          <AppIcon name="plus" :size="16" />
          <span class="btn-text">新建游戏</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-input
          v-model="keyword"
          placeholder="搜索名称 / 发行商 / 标签"
          clearable
          class="search-input"
        >
          <template #prefix>
            <AppIcon name="search" :size="15" />
          </template>
        </el-input>
        <el-select v-model="categoryFilter" placeholder="全部分类" clearable class="category-select">
          <el-option v-for="item in categoryOptions" :key="item.value" :label="item.label" :value="item.value" />
        </el-select>
        <span class="summary muted small">
          共 {{ summary.total }} 款 · 本页上架 {{ summary.online }} · 下架 {{ summary.offline }}
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="games" style="width: 100%">
        <el-table-column label="游戏" min-width="240">
          <template #default="{ row }">
            <div class="game-cell">
              <div class="game-cover" :style="coverStyle(row)">
                <span v-if="!row.cover">{{ firstChar(row.name) }}</span>
              </div>
              <div class="game-meta">
                <b>{{ row.name }}</b>
                <span>ID {{ row.id }} · {{ row.publisher || '未填写发行商' }}</span>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="分类" width="100">
          <template #default="{ row }">
            {{ categoryLabel(row.category) }}
          </template>
        </el-table-column>
        <el-table-column label="平台" width="100" prop="platform" />
        <el-table-column label="定价" width="140">
          <template #default="{ row }">
            <span class="money">{{ money(row.pricePerMinuteCents) }}</span>
            <span class="muted small"> / 分钟</span>
          </template>
        </el-table-column>
        <el-table-column label="标签" min-width="150">
          <template #default="{ row }">
            <div v-if="tagList(row.tags).length" class="tag-list">
              <el-tag v-for="tag in tagList(row.tags)" :key="tag" size="small" effect="plain" type="info">
                {{ tag }}
              </el-tag>
            </div>
            <span v-else class="muted">—</span>
          </template>
        </el-table-column>
        <el-table-column label="排序" width="80" prop="sort" />
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <StatusTag kind="game" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="操作" width="200" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button
                link
                :type="isOnlineStatus(row.status) ? 'warning' : 'success'"
                :loading="updatingId === row.id"
                @click="toggleStatus(row)"
              >
                {{ isOnlineStatus(row.status) ? '下架' : '上架' }}
              </el-button>
              <el-button link type="danger" @click="remove(row)">删除</el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty
            :description="
              keyword.trim() || categoryFilter ? '当前筛选条件下没有游戏' : '暂时没有游戏，点击右上角新建'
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
      :title="dialogMode === 'edit' ? '编辑游戏' : '新建游戏'"
      width="min(640px, 94vw)"
      destroy-on-close
    >
      <el-form ref="formRef" :model="form" :rules="rules" label-position="top">
        <div class="form-grid">
          <el-form-item label="游戏名称" prop="name" class="span-2">
            <el-input v-model="form.name" maxlength="60" show-word-limit placeholder="例如：原神" />
          </el-form-item>
          <el-form-item label="分类" prop="category">
            <el-select v-model="form.category" filterable allow-create default-first-option>
              <el-option v-for="item in categoryOptions" :key="item.value" :label="item.label" :value="item.value" />
            </el-select>
          </el-form-item>
          <el-form-item label="平台" prop="platform">
            <el-input v-model="form.platform" placeholder="Windows / PC" />
          </el-form-item>
          <el-form-item label="发行商" prop="publisher">
            <el-input v-model="form.publisher" placeholder="例如：米哈游" />
          </el-form-item>
          <el-form-item label="单价（元 / 分钟）" prop="priceYuan">
            <el-input-number
              v-model="form.priceYuan"
              :min="0.01"
              :max="PRICE_MAX_YUAN"
              :precision="2"
              :step="0.01"
              controls-position="right"
              class="full-width"
            />
            <div class="form-hint">控制面按分存储，单价范围 0.01–100 元/分钟。</div>
          </el-form-item>
          <el-form-item label="排序权重">
            <el-input-number
              v-model="form.sort"
              :min="0"
              :max="9999"
              :step="1"
              controls-position="right"
              class="full-width"
            />
          </el-form-item>
          <el-form-item label="状态">
            <el-radio-group v-model="form.status">
              <el-radio-button value="online">上架</el-radio-button>
              <el-radio-button value="offline">下架</el-radio-button>
            </el-radio-group>
          </el-form-item>
          <el-form-item label="封面地址" class="span-2">
            <el-input v-model="form.cover" placeholder="https://…（留空则用渐变色 + 首字兜底）" />
          </el-form-item>
          <el-form-item label="标签" class="span-2">
            <el-input v-model="form.tagsText" placeholder="多个标签用逗号分隔，例如：开放世界, 二次元" />
          </el-form-item>
          <el-form-item label="简介" class="span-2">
            <el-input
              v-model="form.description"
              type="textarea"
              :rows="3"
              maxlength="500"
              show-word-limit
              placeholder="一句话介绍游戏玩法或卖点"
            />
          </el-form-item>
        </div>
      </el-form>
      <template #footer>
        <el-button @click="dialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="submit">
          {{ dialogMode === 'edit' ? '保存修改' : '创建游戏' }}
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
  width: 260px;
}

.category-select {
  width: 140px;
}

.game-cell {
  display: flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
}

.game-cover {
  width: 38px;
  height: 50px;
  border-radius: 8px;
  flex: none;
  display: grid;
  place-items: center;
  color: #fff;
  font-size: 16px;
  font-weight: 600;
  background-size: cover;
  background-position: center;
  box-shadow: 0 4px 10px rgba(15, 23, 42, 0.16);
}

.game-meta {
  min-width: 0;
}

.game-meta b {
  display: block;
  color: var(--ink-900);
  font-size: 13.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.game-meta span {
  display: block;
  margin-top: 3px;
  color: var(--ink-400);
  font-size: 11.5px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.tag-list {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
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

.form-hint {
  margin-top: 4px;
  font-size: 11.5px;
  line-height: 1.5;
  color: var(--ink-400);
}

@media (max-width: 720px) {
  .search-input {
    width: 100%;
  }
  .form-grid {
    grid-template-columns: 1fr;
  }
  .form-grid .span-2 {
    grid-column: span 1;
  }
}
</style>
