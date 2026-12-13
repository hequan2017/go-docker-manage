<script setup>
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ElMessageBox } from 'element-plus'
import AppIcon from '../components/AppIcon.vue'
import { useAuthStore } from '../store/auth'
import { roleLabel } from '../utils/format'

const route = useRoute()
const router = useRouter()
const auth = useAuthStore()

// 后台菜单固定 8 项，全部只对 admin 开放（路由守卫兜底）。
const menus = [
  { path: '/dashboard', title: '总览', icon: 'dashboard' },
  { path: '/games', title: '游戏管理', icon: 'games' },
  { path: '/nodes', title: '节点管理', icon: 'nodes' },
  { path: '/images', title: '镜像管理', icon: 'image' },
  { path: '/deploy', title: '部署任务', icon: 'deploy' },
  { path: '/sessions', title: '会话管理', icon: 'sessions' },
  { path: '/users', title: '用户管理', icon: 'users' },
  { path: '/billing', title: '计费流水', icon: 'billing' },
]

const collapsed = ref(false)
const mobileOpen = ref(false)
const isMobile = ref(false)
let mediaQuery = null

const isCollapse = computed(() => !isMobile.value && collapsed.value)
const asideWidth = computed(() => (isCollapse.value ? '78px' : '236px'))
const pageTitle = computed(() => route.meta.title || '总览')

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
  // 静默刷新一次当前用户信息，保证顶部展示和余额是最新的
  auth.fetchMe().catch(() => {})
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

async function logout() {
  try {
    await ElMessageBox.confirm('确定要退出管理后台吗？', '退出登录', {
      confirmButtonText: '退出',
      cancelButtonText: '取消',
      type: 'warning',
    })
  } catch (error) {
    return
  }
  auth.logout()
  router.replace('/login')
}
</script>

<template>
  <div class="shell">
    <aside
      class="sidebar"
      :class="{ collapsed: isCollapse, open: mobileOpen }"
      :style="{ width: isMobile ? '236px' : asideWidth }"
    >
      <div class="brand">
        <div class="brand-mark">
          <AppIcon name="cloud" :size="22" />
        </div>
        <div v-show="!isCollapse" class="brand-text">
          <b>云游戏控制台</b>
          <span>CloudGame Admin</span>
        </div>
      </div>

      <div class="menu-scroll">
        <div v-show="!isCollapse" class="group-label">运营管理</div>
        <el-menu
          :default-active="route.path"
          :collapse="isCollapse"
          :collapse-transition="false"
          router
          class="side-menu"
        >
          <el-menu-item v-for="item in menus" :key="item.path" :index="item.path">
            <AppIcon :name="item.icon" :size="19" />
            <template #title>{{ item.title }}</template>
          </el-menu-item>
        </el-menu>
      </div>

      <div v-show="!isCollapse" class="sidebar-foot">
        <span class="foot-dot" />
        <span>控制面 :8090 · 开发环境</span>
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
            <span class="crumb-section">云游戏管理后台</span>
            <span class="crumb-sep">/</span>
            <span class="crumb-title">{{ pageTitle }}</span>
          </div>
        </div>

        <div class="topbar-right">
          <el-tag size="small" effect="light" type="warning" class="role-tag">
            {{ roleLabel(auth.role) }}
          </el-tag>

          <div class="user-chip">
            <div class="avatar">{{ auth.avatarLetter }}</div>
            <div class="user-meta">
              <b>{{ auth.displayName }}</b>
              <span>{{ auth.user?.username || '—' }}</span>
            </div>
          </div>

          <el-button text class="logout-btn" @click="logout">
            <AppIcon name="logout" :size="17" />
            <span class="logout-text">退出</span>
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
  padding: 16px 10px 18px;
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
    width: 236px !important;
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
  .role-tag,
  .logout-text {
    display: none;
  }
  .topbar-right {
    gap: 8px;
  }
  .crumbs {
    font-size: 12px;
  }
}
</style>
