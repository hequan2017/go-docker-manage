<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import { adminApi } from '../api'
import AppIcon from '../components/AppIcon.vue'
import ListPager from '../components/ListPager.vue'
import LoadErrorAlert from '../components/LoadErrorAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusTag from '../components/StatusTag.vue'
import { asPage } from '../utils/data'
import { formatDateTime, money, roleLabel, signedMoney, toCents, yuanText } from '../utils/format'
import { useAuthStore } from '../store/auth'

const auth = useAuthStore()

const loading = ref(false)
const updatingId = ref(null)
const users = ref([])
const loadError = ref('')
const keyword = ref('')
// 服务端分页：page 从 1 开始，默认 20/页；老接口返回数组时 paged=false，不显示分页器。
const paging = reactive({ page: 1, pageSize: 20, total: 0, paged: false })
let keywordTimer = null
let loadSeq = 0

const summary = computed(() => {
  const disabled = users.value.filter((user) => user.status === 'disabled').length
  const admins = users.value.filter((user) => user.role === 'admin').length
  return { total: paging.total, disabled, admins }
})

function isSelf(user) {
  return auth.user?.id !== undefined && auth.user?.id === user.id
}

function isDisabled(user) {
  return user.status === 'disabled'
}

async function load() {
  const seq = ++loadSeq
  loading.value = true
  loadError.value = ''
  try {
    const params = { page: paging.page, pageSize: paging.pageSize }
    const key = keyword.value.trim()
    if (key) params.keyword = key
    const data = await adminApi.users(params)
    if (seq !== loadSeq) return
    const page = asPage(data, paging.pageSize)
    users.value = page.items
    paging.total = page.total
    paging.paged = page.paged
    if (page.paged) paging.page = page.page
  } catch (error) {
    // 提示由 axios 拦截器统一处理
    if (seq === loadSeq) loadError.value = '用户列表加载失败：' + (error.bizMessage || '未知错误')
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

// 关键字输入做 300ms 防抖；筛选变化后回到第 1 页重新查 total。
watch(keyword, () => {
  if (keywordTimer) clearTimeout(keywordTimer)
  keywordTimer = setTimeout(reloadFromFirstPage, 300)
})

async function toggleStatus(user) {
  if (isSelf(user)) {
    ElMessage.warning('不能修改当前登录账号的状态')
    return
  }
  const enable = isDisabled(user)
  const actionText = enable ? '启用' : '禁用'
  const tip = enable ? '启用后该账号可以重新登录并创建会话。' : '禁用后该账号将无法登录，已有会话不受影响。'
  try {
    await ElMessageBox.confirm('确定要' + actionText + '用户「' + (user.nickname || user.username) + '」吗？' + tip, actionText + '用户', {
      confirmButtonText: actionText,
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch (error) {
    return
  }

  updatingId.value = user.id
  try {
    // 契约里 PUT 同时接收 status/role，这里原样带上当前角色，避免被当成空值覆盖。
    await adminApi.updateUser(user.id, { status: enable ? 'active' : 'disabled', role: user.role })
    ElMessage.success('用户已' + actionText)
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    updatingId.value = null
  }
}

const adjustVisible = ref(false)
const adjustRef = ref(null)
const adjusting = ref(false)
const adjustUser = ref(null)
const adjustForm = reactive({ amountYuan: 10, remark: '' })

function validateAmount(rule, value, callback) {
  const amount = Number(value)
  if (!Number.isFinite(amount)) return callback(new Error('请输入金额'))
  if (amount === 0) return callback(new Error('调账金额不能为 0'))
  if (Math.abs(amount) > 100000) return callback(new Error('单次调账金额过大'))
  callback()
}

const adjustRules = {
  amountYuan: [
    { required: true, message: '请输入调账金额', trigger: 'blur' },
    { validator: validateAmount, trigger: 'blur' },
  ],
}

const adjustPreview = computed(() => {
  const current = Number(adjustUser.value?.balanceCents) || 0
  const delta = toCents(adjustForm.amountYuan)
  return { current, delta, after: current + delta }
})

function openAdjust(user) {
  adjustUser.value = user
  adjustForm.amountYuan = 10
  adjustForm.remark = ''
  adjustVisible.value = true
  nextTick(() => adjustRef.value?.clearValidate())
}

async function submitAdjust() {
  const valid = await adjustRef.value?.validate().catch(() => false)
  if (!valid) return
  adjusting.value = true
  try {
    await adminApi.adjustWallet(adjustUser.value.id, {
      amountCents: toCents(adjustForm.amountYuan),
      remark: adjustForm.remark.trim(),
    })
    ElMessage.success('调账成功')
    adjustVisible.value = false
    await load()
  } catch (error) {
    // 提示由 axios 拦截器统一处理
  } finally {
    adjusting.value = false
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
      title="用户管理"
      subtitle="查看注册用户、禁用/启用账号，或对钱包余额做人工调账（金额单位为分，页面按元输入）"
    >
      <template #actions>
        <el-button :loading="loading" @click="load">
          <AppIcon name="refresh" :size="16" />
          <span class="btn-text">刷新</span>
        </el-button>
      </template>
    </PageHeader>

    <LoadErrorAlert :message="loadError" />

    <section class="surface panel">
      <div class="toolbar">
        <el-input v-model="keyword" placeholder="搜索用户名 / 昵称 / ID" clearable class="search-input">
          <template #prefix>
            <AppIcon name="search" :size="15" />
          </template>
        </el-input>
        <span class="muted small">
          共 {{ summary.total }} 人 · 本页管理员 {{ summary.admins }} · 已禁用 {{ summary.disabled }}
        </span>
        <div class="spacer" />
      </div>

      <el-table v-loading="loading" :data="users" style="width: 100%">
        <el-table-column label="用户" min-width="200">
          <template #default="{ row }">
            <div class="user-cell">
              <div class="avatar">{{ (row.nickname || row.username || 'U').slice(0, 1) }}</div>
              <div class="user-meta">
                <b>
                  {{ row.nickname || row.username }}
                  <el-tag v-if="isSelf(row)" size="small" effect="plain" type="success">当前账号</el-tag>
                </b>
                <span>{{ row.username }} · ID {{ row.id }}</span>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="角色" width="110">
          <template #default="{ row }">
            <el-tag size="small" effect="light" :type="row.role === 'admin' ? 'warning' : 'info'">
              {{ roleLabel(row.role) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="100">
          <template #default="{ row }">
            <StatusTag kind="user" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="余额" width="130">
          <template #default="{ row }">
            <span class="money">{{ money(row.balanceCents) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="冻结" width="120">
          <template #default="{ row }">
            <span class="money muted">{{ money(row.frozenCents) }}</span>
          </template>
        </el-table-column>
        <el-table-column label="注册时间" min-width="160">
          <template #default="{ row }">
            {{ formatDateTime(row.createdAt) }}
          </template>
        </el-table-column>
        <el-table-column label="操作" width="180" fixed="right">
          <template #default="{ row }">
            <div class="row-actions">
              <el-button
                link
                :type="isDisabled(row) ? 'success' : 'danger'"
                :loading="updatingId === row.id"
                :disabled="isSelf(row)"
                @click="toggleStatus(row)"
              >
                {{ isDisabled(row) ? '启用' : '禁用' }}
              </el-button>
              <el-button link type="primary" @click="openAdjust(row)">调账</el-button>
            </div>
          </template>
        </el-table-column>
        <template #empty>
          <el-empty
            :description="keyword.trim() ? '当前关键字没有匹配用户' : '暂无用户数据'"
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
      v-model="adjustVisible"
      :title="'钱包调账 · ' + (adjustUser?.nickname || adjustUser?.username || '')"
      width="min(460px, 92vw)"
      destroy-on-close
    >
      <div class="balance-line">
        <span class="muted small">当前余额</span>
        <b class="big-money">{{ money(adjustPreview.current) }}</b>
      </div>

      <el-form ref="adjustRef" :model="adjustForm" :rules="adjustRules" label-position="top">
        <el-form-item label="调账金额（元）" prop="amountYuan">
          <el-input-number
            v-model="adjustForm.amountYuan"
            :step="1"
            :precision="2"
            :min="-100000"
            :max="100000"
            controls-position="right"
            class="full-width"
          />
          <p class="field-tip">正数增加余额，负数扣减余额；提交时会换算成整数分。</p>
        </el-form-item>
        <el-form-item label="备注">
          <el-input v-model="adjustForm.remark" maxlength="100" show-word-limit placeholder="例如：活动赠送 / 扣回异常扣费" />
        </el-form-item>
      </el-form>

      <div class="preview">
        <span>调账后余额</span>
        <b :class="adjustPreview.after >= 0 ? 'amount-positive' : 'amount-negative'">
          {{ money(adjustPreview.after) }}
        </b>
        <span class="muted small">（{{ signedMoney(adjustPreview.delta) }}）</span>
      </div>

      <template #footer>
        <el-button @click="adjustVisible = false">取消</el-button>
        <el-button type="primary" :loading="adjusting" @click="submitAdjust">确认调账</el-button>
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

.user-cell {
  display: flex;
  align-items: center;
  gap: 11px;
  min-width: 0;
}

.avatar {
  width: 34px;
  height: 34px;
  border-radius: 50%;
  flex: none;
  display: grid;
  place-items: center;
  color: #fff;
  font-size: 14px;
  font-weight: 600;
  background: linear-gradient(135deg, #2563eb, #7c3aed);
}

.user-meta {
  min-width: 0;
}

.user-meta b {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13.5px;
  color: var(--ink-900);
}

.user-meta span {
  display: block;
  margin-top: 2px;
  font-size: 11.5px;
  color: var(--ink-400);
}

.balance-line {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  padding: 12px 14px;
  margin-bottom: 16px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid var(--line-soft);
}

.big-money {
  font-size: 20px;
  color: var(--ink-900);
  font-variant-numeric: tabular-nums;
}

.field-tip {
  margin-top: 5px;
  font-size: 11.5px;
  color: var(--ink-400);
  line-height: 1.5;
}

.preview {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 12px 14px;
  border-radius: 10px;
  background: #eff6ff;
  border: 1px solid #dbeafe;
  font-size: 13px;
  color: var(--ink-600);
}

.full-width {
  width: 100%;
}

@media (max-width: 720px) {
  .search-input {
    width: 100%;
  }
}
</style>
