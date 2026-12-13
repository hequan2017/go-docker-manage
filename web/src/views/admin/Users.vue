<script setup>
import { nextTick, onMounted, reactive, ref } from 'vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { adminApi } from '../../api'
import { money, roleLabel } from '../../utils/format'
import { useAuthStore } from '../../store/auth'

const auth = useAuthStore()

const users = ref([])
const total = ref(0)
const loading = ref(false)
const loadError = ref('')
const page = ref(1)
const pageSize = ref(10)
const keyword = ref('')

const createVisible = ref(false)
const createLoading = ref(false)
const createRef = ref(null)
const createForm = reactive({ username: '', password: '', nickname: '', role: 'user' })
const createRules = {
  username: [
    { required: true, message: '请输入用户名', trigger: 'blur' },
    { pattern: /^[a-zA-Z0-9_]{3,32}$/, message: '3-32 位字母、数字或下划线', trigger: 'blur' },
  ],
  password: [
    { required: true, message: '请输入初始密码', trigger: 'blur' },
    { min: 6, max: 64, message: '密码长度为 6-64 位', trigger: 'blur' },
  ],
  nickname: [{ max: 32, message: '昵称不超过 32 个字符', trigger: 'blur' }],
  role: [{ required: true, message: '请选择角色', trigger: 'change' }],
}

const editVisible = ref(false)
const editLoading = ref(false)
const editRef = ref(null)
const editingUser = ref(null)
const editForm = reactive({ nickname: '', role: 'user', status: 'active' })
const editRules = {
  nickname: [{ max: 32, message: '昵称不超过 32 个字符', trigger: 'blur' }],
  role: [{ required: true, message: '请选择角色', trigger: 'change' }],
  status: [{ required: true, message: '请选择状态', trigger: 'change' }],
}

const resetVisible = ref(false)
const resetLoading = ref(false)
const resetRef = ref(null)
const resetUser = ref(null)
const resetForm = reactive({ password: '', confirm: '' })
function validateConfirm(rule, value, callback) {
  if (!value) return callback(new Error('请再次输入新密码'))
  if (value !== resetForm.password) return callback(new Error('两次输入的密码不一致'))
  callback()
}
const resetRules = {
  password: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    { min: 6, max: 64, message: '密码长度为 6-64 位', trigger: 'blur' },
  ],
  confirm: [{ validator: validateConfirm, trigger: 'blur' }],
}

const walletVisible = ref(false)
const walletLoading = ref(false)
const walletUser = ref(null)
const walletForm = reactive({ amountYuan: 100, remark: '' })

function isSelf(row) {
  return row.userId === auth.user?.userId
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const result = await adminApi.users({
      page: page.value,
      pageSize: pageSize.value,
      keyword: keyword.value.trim() || undefined,
    })
    users.value = Array.isArray(result?.items) ? result.items : []
    total.value = Number(result?.total || 0)
  } catch (error) {
    loadError.value = error?.bizMessage || '用户列表加载失败'
    users.value = []
    total.value = 0
  } finally {
    loading.value = false
  }
}

function search() {
  page.value = 1
  load()
}

function changePage(value) {
  page.value = value
  load()
}

function changeSize(value) {
  pageSize.value = value
  page.value = 1
  load()
}

function openCreate() {
  Object.assign(createForm, { username: '', password: '', nickname: '', role: 'user' })
  createVisible.value = true
  nextTick(() => createRef.value?.clearValidate())
}

async function submitCreate() {
  const valid = await createRef.value?.validate().catch(() => false)
  if (!valid) return
  createLoading.value = true
  try {
    const username = createForm.username.trim()
    await adminApi.createUser({
      username,
      password: createForm.password,
      nickname: createForm.nickname.trim() || username,
      role: createForm.role,
    })
    ElMessage.success('用户创建成功')
    createVisible.value = false
    page.value = 1
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    createLoading.value = false
  }
}

function openEdit(row) {
  editingUser.value = row
  Object.assign(editForm, {
    nickname: row.nickname || '',
    role: row.role || 'user',
    status: row.status || 'active',
  })
  editVisible.value = true
  nextTick(() => editRef.value?.clearValidate())
}

async function submitEdit() {
  if (!editingUser.value) return
  const valid = await editRef.value?.validate().catch(() => false)
  if (!valid) return
  editLoading.value = true
  try {
    await adminApi.updateUser(editingUser.value.userId, {
      nickname: editForm.nickname.trim(),
      role: editForm.role,
      status: editForm.status,
    })
    ElMessage.success('用户信息已更新')
    editVisible.value = false
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    editLoading.value = false
  }
}

function openReset(row) {
  resetUser.value = row
  Object.assign(resetForm, { password: '', confirm: '' })
  resetVisible.value = true
  nextTick(() => resetRef.value?.clearValidate())
}

async function submitReset() {
  if (!resetUser.value) return
  const valid = await resetRef.value?.validate().catch(() => false)
  if (!valid) return
  try {
    await ElMessageBox.confirm(
      '确定将用户「' + resetUser.value.username + '」的密码重置为新密码吗？',
      '重置密码',
      { confirmButtonText: '确认重置', cancelButtonText: '取消', type: 'warning' },
    )
  } catch (cancel) {
    return
  }
  resetLoading.value = true
  try {
    await adminApi.resetPassword(resetUser.value.userId, resetForm.password)
    ElMessage.success('密码已重置，请告知用户使用新密码登录')
    resetVisible.value = false
  } catch (error) {
    // 拦截器统一提示
  } finally {
    resetLoading.value = false
  }
}

function openWallet(row) {
  walletUser.value = row
  walletForm.amountYuan = 100
  walletForm.remark = ''
  walletVisible.value = true
}

async function submitWallet() {
  if (!walletUser.value) return
  const amount = Number(walletForm.amountYuan)
  if (!Number.isFinite(amount) || amount === 0) {
    ElMessage.warning('调整金额不能为 0')
    return
  }
  if (Math.abs(amount) > 500000) {
    ElMessage.warning('单次调整金额不能超过 ¥500,000.00')
    return
  }
  const cents = Math.round(amount * 100)
  walletLoading.value = true
  try {
    const result = await adminApi.adjustWallet(walletUser.value.userId, {
      amountCents: cents,
      remark: walletForm.remark.trim() || (cents > 0 ? '管理员充值' : '管理员扣减'),
    })
    const balance = result?.balanceCents
    ElMessage.success(
      balance === undefined ? '余额调整成功' : '余额调整成功，当前余额 ' + money(balance),
    )
    walletVisible.value = false
    await load()
  } catch (error) {
    // 拦截器统一提示
  } finally {
    walletLoading.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="用户管理" subtitle="管理平台账号、角色与状态，支持余额调整和密码重置。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" @click="openCreate">新建用户</el-button>
    </PageHeader>

    <section class="surface panel">
      <div class="toolbar">
        <el-input
          v-model="keyword"
          placeholder="搜索用户名或昵称"
          clearable
          class="search-input"
          @keyup.enter="search"
          @clear="search"
        >
          <template #prefix>
            <AppIcon name="search" :size="15" />
          </template>
        </el-input>
        <el-button type="primary" plain @click="search">搜索</el-button>
        <div class="spacer" />
        <span class="muted small">共 {{ total }} 个账号</span>
      </div>

      <el-table v-loading="loading" :data="users" row-key="userId">
        <el-table-column label="ID" width="72" prop="userId" />
        <el-table-column label="用户名" min-width="150">
          <template #default="{ row }">
            <div class="user-name">
              <span class="user-avatar">{{ (row.nickname || row.username || 'U').slice(0, 1).toUpperCase() }}</span>
              <div>
                <div class="cell-main">{{ row.username }}</div>
                <div v-if="isSelf(row)" class="cell-sub">当前登录账号</div>
              </div>
            </div>
          </template>
        </el-table-column>
        <el-table-column label="昵称" min-width="140" prop="nickname" />
        <el-table-column label="角色" width="110">
          <template #default="{ row }">
            <el-tag
              size="small"
              effect="light"
              :type="row.role === 'admin' ? 'warning' : 'info'"
              class="status-tag"
            >
              {{ roleLabel(row.role) }}
            </el-tag>
          </template>
        </el-table-column>
        <el-table-column label="状态" width="104">
          <template #default="{ row }">
            <StatusTag kind="user" :value="row.status" />
          </template>
        </el-table-column>
        <el-table-column label="注册时间" width="172" prop="createdAt" />
        <el-table-column label="操作" width="255" fixed="right">
          <template #default="{ row }">
            <div v-if="isSelf(row)" class="muted small">当前账号不可操作</div>
            <div v-else class="row-actions">
              <el-button link type="primary" @click="openEdit(row)">编辑</el-button>
              <el-button link type="primary" @click="openWallet(row)">调整余额</el-button>
              <el-button link type="warning" @click="openReset(row)">重置密码</el-button>
            </div>
          </template>
        </el-table-column>

        <template #empty>
          <div class="empty-wrap">
            <el-empty
              :description="loadError || (keyword ? '没有匹配的用户，试试其他关键词' : '暂无用户账号')"
              :image-size="92"
            >
              <el-button v-if="loadError" @click="load">重新加载</el-button>
              <el-button v-else-if="!keyword" type="primary" @click="openCreate">新建用户</el-button>
            </el-empty>
          </div>
        </template>
      </el-table>

      <el-pagination
        v-if="total > 0"
        :current-page="page"
        :page-size="pageSize"
        :page-sizes="[10, 20, 50]"
        :total="total"
        layout="total, sizes, prev, pager, next"
        background
        @current-change="changePage"
        @size-change="changeSize"
      />
    </section>

    <el-dialog v-model="createVisible" title="新建用户" width="min(480px, 92vw)" destroy-on-close>
      <el-form ref="createRef" :model="createForm" :rules="createRules" label-position="top">
        <el-form-item label="用户名" prop="username">
          <el-input v-model="createForm.username" placeholder="3-32 位字母、数字或下划线" />
        </el-form-item>
        <el-form-item label="昵称" prop="nickname">
          <el-input v-model="createForm.nickname" placeholder="选填，默认与用户名相同" />
        </el-form-item>
        <el-form-item label="初始密码" prop="password">
          <el-input v-model="createForm.password" type="password" show-password placeholder="至少 6 位" />
        </el-form-item>
        <el-form-item label="角色" prop="role">
          <el-radio-group v-model="createForm.role">
            <el-radio-button value="user">普通用户</el-radio-button>
            <el-radio-button value="admin">管理员</el-radio-button>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="createVisible = false">取消</el-button>
        <el-button type="primary" :loading="createLoading" @click="submitCreate">创建用户</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="editVisible" title="编辑用户" width="min(480px, 92vw)" destroy-on-close>
      <div v-if="editingUser" class="dialog-identity">
        <span class="user-avatar">{{ (editingUser.nickname || editingUser.username || 'U').slice(0, 1).toUpperCase() }}</span>
        <div>
          <div class="cell-main">{{ editingUser.username }}</div>
          <div class="cell-sub">注册于 {{ editingUser.createdAt || '—' }}</div>
        </div>
      </div>
      <el-form ref="editRef" :model="editForm" :rules="editRules" label-position="top">
        <el-form-item label="昵称" prop="nickname">
          <el-input v-model="editForm.nickname" placeholder="用户昵称" />
        </el-form-item>
        <el-form-item label="角色" prop="role">
          <el-radio-group v-model="editForm.role">
            <el-radio-button value="user">普通用户</el-radio-button>
            <el-radio-button value="admin">管理员</el-radio-button>
          </el-radio-group>
        </el-form-item>
        <el-form-item label="状态" prop="status">
          <el-radio-group v-model="editForm.status">
            <el-radio-button value="active">正常</el-radio-button>
            <el-radio-button value="disabled">禁用</el-radio-button>
          </el-radio-group>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="editVisible = false">取消</el-button>
        <el-button type="primary" :loading="editLoading" @click="submitEdit">保存修改</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="resetVisible" title="重置密码" width="min(440px, 92vw)" destroy-on-close>
      <el-alert
        v-if="resetUser"
        type="warning"
        :closable="false"
        show-icon
        :title="'即将重置用户「' + resetUser.username + '」的登录密码'"
        class="dialog-alert"
      />
      <el-form ref="resetRef" :model="resetForm" :rules="resetRules" label-position="top">
        <el-form-item label="新密码" prop="password">
          <el-input v-model="resetForm.password" type="password" show-password placeholder="至少 6 位" />
        </el-form-item>
        <el-form-item label="确认新密码" prop="confirm">
          <el-input v-model="resetForm.confirm" type="password" show-password placeholder="请再次输入新密码" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="resetVisible = false">取消</el-button>
        <el-button type="warning" :loading="resetLoading" @click="submitReset">重置密码</el-button>
      </template>
    </el-dialog>

    <el-dialog v-model="walletVisible" title="调整余额" width="min(460px, 92vw)" destroy-on-close>
      <div v-if="walletUser" class="dialog-identity">
        <span class="user-avatar">{{ (walletUser.nickname || walletUser.username || 'U').slice(0, 1).toUpperCase() }}</span>
        <div>
          <div class="cell-main">{{ walletUser.username }}</div>
          <div class="cell-sub">{{ walletUser.nickname || '未设置昵称' }}</div>
        </div>
      </div>
      <el-form label-position="top">
        <el-form-item label="调整金额（元）">
          <el-input-number
            v-model="walletForm.amountYuan"
            :min="-500000"
            :max="500000"
            :precision="2"
            :step="10"
            :controls="false"
            size="large"
            class="amount-input"
          />
          <div class="field-hint">正数增加余额，负数扣减余额，扣减后余额不能为负。</div>
        </el-form-item>
        <el-form-item label="备注">
          <el-input v-model="walletForm.remark" maxlength="80" show-word-limit placeholder="例如活动赠送 / 违规扣减" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="walletVisible = false">取消</el-button>
        <el-button type="primary" :loading="walletLoading" @click="submitWallet">确认调整</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.search-input {
  width: 280px;
}

.user-name {
  display: flex;
  align-items: center;
  gap: 10px;
}

.user-avatar {
  width: 32px;
  height: 32px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  flex: none;
  background: #eef2ff;
  color: #4f46e5;
  font-size: 13px;
  font-weight: 600;
}

.cell-main {
  color: var(--ink-900);
  font-size: 13px;
  font-weight: 500;
  line-height: 1.5;
}

.cell-sub {
  margin-top: 2px;
  color: var(--ink-400);
  font-size: 11.5px;
  line-height: 1.4;
}

.row-actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 2px;
}

.dialog-identity {
  display: flex;
  align-items: center;
  gap: 11px;
  margin-bottom: 18px;
  padding: 12px 14px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid var(--line-soft);
}

.dialog-alert {
  margin-bottom: 16px;
}

.amount-input {
  width: 100%;
}

.field-hint {
  margin-top: 6px;
  color: var(--ink-400);
  font-size: 11.5px;
  line-height: 1.5;
}

@media (max-width: 700px) {
  .search-input {
    width: 100%;
  }
}
</style>