<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../components/AppIcon.vue'
import { authApi } from '../api'
import { useAuthStore } from '../store/auth'
import { useWalletStore } from '../store/wallet'
import { money, roleLabel } from '../utils/format'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const wallet = useWalletStore()

const collapsed = ref(false)
const mobileOpen = ref(false)
const isMobile = ref(false)
let mediaQuery = null

const passwordVisible = ref(false)
const passwordRef = ref(null)
const passwordLoading = ref(false)
const passwordForm = reactive({ oldPassword: '', newPassword: '', confirm: '' })

function validateConfirm(rule, value, callback) {
  if (!value) return callback(new Error('请再次输入新密码'))
  if (value !== passwordForm.newPassword) return callback(new Error('两次输入的密码不一致'))
  callback()
}

const passwordRules = {
  oldPassword: [{ required: true, message: '请输入当前密码', trigger: 'blur' }],
  newPassword: [
    { required: true, message: '请输入新密码', trigger: 'blur' },
    { min: 6, max: 64, message: '密码长度为 6-64 位', trigger: 'blur' },
  ],
  confirm: [{ validator: validateConfirm, trigger: 'blur' }],
}

const userMenus = [
  { path: '/market', title: 'GPU 市场', icon: 'market' },
  { path: '/instances', title: '我的实例', icon: 'instances' },
  { path: '/wallet', title: '我的钱包', icon: 'wallet' },
]

const adminMenus = [
  { path: '/admin/dashboard', title: '总览', icon: 'dashboard' },
  { path: '/admin/monitor', title: '监控中心', icon: 'chart' },
  { path: '/admin/users', title: '用户管理', icon: 'users' },
  { path: '/admin/nodes', title: '节点管理', icon: 'nodes' },
  { path: '/admin/plans', title: 'GPU 套餐', icon: 'plans' },
  { path: '/admin/orders', title: '订单管理', icon: 'orders' },
  { path: '/admin/containers', title: '容器管理', icon: 'containers' },
  { path: '/admin/images', title: '镜像管理', icon: 'images' },
]

const menuGroups = computed(() => {
  if (auth.isAdmin) {
    return [
      { label: '用户控制台', items: userMenus },
      { label: '管理后台', items: adminMenus },
    ]
  }
  return [{ label: '控制台', items: userMenus }]
})

const isCollapse = computed(() => !isMobile.value && collapsed.value)
const asideWidth = computed(() => (isCollapse.value ? '78px' : '244px'))
const section = computed(() => route.meta.section || '用户控制台')
const pageTitle = computed(() => route.meta.title || 'GPU 容器云')

function toggleSidebar() {
  if (isMobile.value) {
    mobileOpen.value = !mobileOpen.value
  } else {
    collapsed.value = !collapsed.value
  }
}

function onMediaChange(event) {
  isMobile.value = event.matches
  if (!event.matches) mobileOpen.value = false
}

onMounted(() => {
  mediaQuery = window.matchMedia('(max-width: 900px)')
  isMobile.value = mediaQuery.matches
  mediaQuery.addEventListener('change', onMediaChange)
  if (!auth.isAdmin) wallet.refresh().catch(() => {})
})

onBeforeUnmount(() => {
  if (mediaQuery) mediaQuery.removeEventListener('change', onMediaChange)
})

watch(
  () => route.fullPath,
  () => {
    mobileOpen.value = false
  },
)

watch(
  () => auth.isAdmin,
  (isAdmin) => {
    if (!isAdmin) wallet.refresh().catch(() => {})
  },
)

async function logout() {
  try {
    await ElMessageBox.confirm('确定要退出当前账号吗？', '退出登录', {
      confirmButtonText: '退出',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch (error) {
    return
  }
  auth.logout()
  wallet.$reset()
  router.replace('/login')
}

function openPassword() {
  passwordForm.oldPassword = ''
  passwordForm.newPassword = ''
  passwordForm.confirm = ''
  passwordVisible.value = true
  passwordRef.value?.clearValidate()
}

async function submitPassword() {
  const valid = await passwordRef.value?.validate().catch(() => false)
  if (!valid) return
  passwordLoading.value = true
  try {
    await authApi.changePassword({
      oldPassword: passwordForm.oldPassword,
      newPassword: passwordForm.newPassword,
    })
    ElMessage.success('密码已修改，请牢记新密码')
    passwordVisible.value = false
  } catch (error) {
    // 拦截器统一提示
  } finally {
    passwordLoading.value = false
  }
}
</script>

<template>
  <div class="shell">
    <aside
      class="sidebar"
      :class="{ collapsed: isCollapse, open: mobileOpen }"
      :style="{ width: isMobile ? '244px' : asideWidth }"
    >
      <div class="brand">
        <div class="brand-mark">
          <AppIcon name="chip" :size="22" />
        </div>
        <div v-show="!isCollapse" class="brand-text">
          <b>GPU 容器云</b>
          <span>Container Cloud</span>
        </div>
      </div>

      <div class="menu-scroll">
        <div v-for="group in menuGroups" :key="group.label" class="menu-group">
          <div v-show="!isCollapse" class="group-label">{{ group.label }}</div>
          <el-menu
            :default-active="route.path"
            :collapse="isCollapse"
            :collapse-transition="false"
            router
            class="side-menu"
          >
            <el-menu-item v-for="item in group.items" :key="item.path" :index="item.path">
              <AppIcon :name="item.icon" :size="19" />
              <template #title>{{ item.title }}</template>
            </el-menu-item>
          </el-menu>
        </div>
      </div>

      <div v-show="!isCollapse" class="sidebar-foot">
        <span class="foot-dot" />
        <span>按小时租用 GPU · 预置 PyTorch</span>
      </div>
    </aside>

    <div v-if="isMobile && mobileOpen" class="sidebar-mask" @click="mobileOpen = false" />

    <div class="main">
      <header class="topbar">
        <div class="topbar-left">
          <button class="icon-btn" type="button" aria-label="切换菜单" @click="toggleSidebar">
            <AppIcon name="menu" :size="20" />
          </button>
          <div class="crumbs">
            <span class="crumb-section">{{ section }}</span>
            <span class="crumb-sep">/</span>
            <span class="crumb-title">{{ pageTitle }}</span>
          </div>
        </div>

        <div class="topbar-right">
          <button
            v-if="!auth.isAdmin"
            class="balance-pill"
            type="button"
            title="前往钱包充值"
            @click="router.push('/wallet')"
          >
            <AppIcon name="wallet" :size="16" />
            <span class="balance-label">余额</span>
            <b>{{ wallet.loaded ? money(wallet.balanceCents) : '—' }}</b>
          </button>

          <el-tag
            size="small"
            effect="light"
            :type="auth.isAdmin ? 'warning' : 'info'"
            class="role-tag"
          >
            {{ roleLabel(auth.role) }}
          </el-tag>

          <div class="user-chip">
            <div class="avatar">{{ auth.avatarLetter }}</div>
            <div class="user-meta">
              <b>{{ auth.nickname }}</b>
              <span>{{ auth.user?.username }}</span>
            </div>
          </div>

          <el-button text class="logout-btn" @click="logout">
            <AppIcon name="logout" :size="17" />
            <span class="logout-text">退出</span>
          </el-button>
          <el-button text class="password-btn" @click="openPassword">
            <AppIcon name="shield" :size="17" />
            <span class="password-text">密码</span>
          </el-button>
        </div>
      </header>

      <main class="content">
        <router-view v-slot="{ Component }">
          <transition name="fade" mode="out-in">
            <component :is="Component" />
          </transition>
        </router-view>
      </main>
    </div>

    <el-dialog v-model="passwordVisible" title="修改登录密码" width="min(440px, 92vw)" destroy-on-close>
      <el-form ref="passwordRef" :model="passwordForm" :rules="passwordRules" label-position="top">
        <el-form-item label="当前密码" prop="oldPassword">
          <el-input v-model="passwordForm.oldPassword" type="password" show-password placeholder="请输入当前密码" />
        </el-form-item>
        <el-form-item label="新密码" prop="newPassword">
          <el-input v-model="passwordForm.newPassword" type="password" show-password placeholder="至少 6 位" />
        </el-form-item>
        <el-form-item label="确认新密码" prop="confirm">
          <el-input v-model="passwordForm.confirm" type="password" show-password placeholder="请再次输入新密码" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="passwordVisible = false">取消</el-button>
        <el-button type="primary" :loading="passwordLoading" @click="submitPassword">确认修改</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.shell {
  display: flex;
  height: 100vh;
  overflow: hidden;
  background: var(--bg);
}

.sidebar {
  position: relative;
  z-index: 30;
  display: flex;
  flex-direction: column;
  flex: none;
  background: radial-gradient(800px 400px at -20% -10%, rgba(37, 99, 235, 0.28), transparent 60%), #0b1220;
  border-right: 1px solid rgba(148, 163, 184, 0.12);
  transition: width 0.2s ease, transform 0.22s ease;
  overflow: hidden;
}

.brand {
  height: 68px;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 0 20px;
  border-bottom: 1px solid rgba(148, 163, 184, 0.12);
  flex: none;
}

.sidebar.collapsed .brand {
  padding: 0;
  justify-content: center;
}

.brand-mark {
  width: 38px;
  height: 38px;
  border-radius: 11px;
  display: grid;
  place-items: center;
  color: #fff;
  background: linear-gradient(135deg, #3b82f6, #7c3aed);
  box-shadow: 0 6px 18px rgba(59, 130, 246, 0.35);
  flex: none;
}

.brand-text b {
  display: block;
  color: #f8fafc;
  font-size: 15px;
  letter-spacing: 0.02em;
  white-space: nowrap;
}

.brand-text span {
  display: block;
  margin-top: 1px;
  color: #64748b;
  font-size: 10px;
  letter-spacing: 0.12em;
  text-transform: uppercase;
  white-space: nowrap;
}

.menu-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
  padding: 14px 10px 18px;
}

.menu-scroll::-webkit-scrollbar {
  width: 4px;
}

.menu-scroll::-webkit-scrollbar-thumb {
  background: rgba(148, 163, 184, 0.25);
  border-radius: 4px;
}

.menu-group + .menu-group {
  margin-top: 16px;
}

.group-label {
  padding: 0 12px 8px;
  color: #475569;
  font-size: 11px;
  font-weight: 600;
  letter-spacing: 0.12em;
  white-space: nowrap;
}

.side-menu {
  border-right: none;
  background: transparent;
}

:deep(.side-menu .el-menu-item) {
  height: 44px;
  line-height: 44px;
  margin-bottom: 4px;
  padding-left: 14px !important;
  border-radius: 9px;
  color: #94a3b8;
  transition: background 0.15s ease, color 0.15s ease;
}

:deep(.side-menu .el-menu-item:hover) {
  background: rgba(148, 163, 184, 0.12);
  color: #e2e8f0;
}

:deep(.side-menu .el-menu-item.is-active) {
  color: #fff;
  background: linear-gradient(90deg, rgba(37, 99, 235, 0.38), rgba(59, 130, 246, 0.1));
  box-shadow: inset 0 0 0 1px rgba(96, 165, 250, 0.16);
}

:deep(.side-menu .el-menu-item.is-active .app-icon) {
  color: #60a5fa;
}

:deep(.side-menu .el-menu-item .app-icon) {
  margin-right: 11px;
}

:deep(.side-menu.el-menu--collapse .el-menu-item) {
  padding-left: 0 !important;
  justify-content: center;
}

:deep(.side-menu.el-menu--collapse .el-menu-item .app-icon) {
  margin-right: 0;
}

.sidebar-foot {
  flex: none;
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 14px 20px 18px;
  color: #475569;
  font-size: 11px;
  white-space: nowrap;
}

.foot-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 3px rgba(34, 197, 94, 0.12);
  flex: none;
}

.main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.topbar {
  height: 68px;
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 0 24px;
  background: rgba(255, 255, 255, 0.92);
  border-bottom: 1px solid var(--line);
  backdrop-filter: blur(10px);
}

.topbar-left {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
}

.icon-btn {
  display: grid;
  place-items: center;
  width: 38px;
  height: 38px;
  border: 1px solid var(--line);
  border-radius: 10px;
  background: #fff;
  color: var(--ink-600);
  cursor: pointer;
  transition: all 0.15s ease;
}

.icon-btn:hover {
  border-color: #c7d2fe;
  color: var(--brand-600);
  background: var(--brand-50);
}

.crumbs {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  font-size: 13px;
}

.crumb-section {
  color: var(--ink-400);
  white-space: nowrap;
}

.crumb-sep {
  color: #cbd5e1;
}

.crumb-title {
  color: var(--ink-700);
  font-weight: 600;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.topbar-right {
  display: flex;
  align-items: center;
  gap: 12px;
  flex: none;
}

.balance-pill {
  display: flex;
  align-items: center;
  gap: 7px;
  height: 34px;
  padding: 0 12px;
  border: 1px solid #dbeafe;
  border-radius: 999px;
  background: linear-gradient(180deg, #f8fbff, #eff6ff);
  color: var(--brand-700);
  cursor: pointer;
  transition: all 0.15s ease;
}

.balance-pill:hover {
  border-color: #93c5fd;
  box-shadow: 0 0 0 3px rgba(59, 130, 246, 0.08);
}

.balance-label {
  color: var(--ink-500);
  font-size: 12px;
}

.balance-pill b {
  font-size: 13px;
  font-variant-numeric: tabular-nums;
}

.role-tag {
  border-radius: 6px;
}

.user-chip {
  display: flex;
  align-items: center;
  gap: 9px;
}

.avatar {
  width: 34px;
  height: 34px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: #fff;
  font-size: 14px;
  font-weight: 600;
  background: linear-gradient(135deg, #2563eb, #7c3aed);
  box-shadow: 0 4px 10px rgba(37, 99, 235, 0.22);
}

.user-meta b {
  display: block;
  font-size: 13px;
  color: var(--ink-900);
  line-height: 1.3;
  max-width: 130px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.user-meta span {
  display: block;
  font-size: 11px;
  color: var(--ink-400);
  line-height: 1.3;
}

.logout-btn {
  color: var(--ink-500);
  padding: 6px 8px;
}

.logout-btn:hover {
  color: var(--danger);
}

.password-btn {
  color: var(--ink-500);
  padding: 6px 8px;
}

.password-btn:hover {
  color: var(--brand-600);
}

.content {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 26px 28px 40px;
}

.sidebar-mask {
  position: fixed;
  inset: 0;
  z-index: 25;
  background: rgba(15, 23, 42, 0.45);
  backdrop-filter: blur(2px);
}

@media (max-width: 1100px) {
  .crumb-section,
  .crumb-sep {
    display: none;
  }
  .content {
    padding: 22px 20px 34px;
  }
}

@media (max-width: 900px) {
  .sidebar {
    position: fixed;
    top: 0;
    bottom: 0;
    left: 0;
    width: 244px !important;
    transform: translateX(-100%);
    box-shadow: 20px 0 60px rgba(15, 23, 42, 0.3);
  }
  .sidebar.open {
    transform: translateX(0);
  }
  .topbar {
    padding: 0 14px;
  }
  .user-meta {
    display: none;
  }
  .content {
    padding: 18px 14px 30px;
  }
}

@media (max-width: 620px) {
  .balance-label,
  .role-tag,
  .logout-text,
  .password-text {
    display: none;
  }
  .topbar-right {
    gap: 8px;
  }
  .user-chip {
    gap: 0;
  }
  .crumbs {
    font-size: 12px;
  }
}
</style>
