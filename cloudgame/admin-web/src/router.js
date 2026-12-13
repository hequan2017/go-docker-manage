import { createRouter, createWebHistory } from 'vue-router'
import { ElMessage } from 'element-plus'
import { useAuthStore } from './store/auth'

const APP_NAME = '云游戏管理后台'

const routes = [
  {
    path: '/login',
    name: 'login',
    component: () => import('./views/Login.vue'),
    meta: { public: true, title: '登录' },
  },
  {
    path: '/',
    component: () => import('./layout/AdminLayout.vue'),
    children: [
      { path: '', redirect: '/dashboard' },
      {
        path: 'dashboard',
        name: 'dashboard',
        component: () => import('./views/Dashboard.vue'),
        meta: { title: '总览' },
      },
      {
        path: 'games',
        name: 'games',
        component: () => import('./views/Games.vue'),
        meta: { title: '游戏管理' },
      },
      {
        path: 'nodes',
        name: 'nodes',
        component: () => import('./views/Nodes.vue'),
        meta: { title: '节点管理' },
      },
      {
        path: 'images',
        name: 'images',
        component: () => import('./views/Images.vue'),
        meta: { title: '镜像管理' },
      },
      {
        path: 'deploy',
        name: 'deploy',
        component: () => import('./views/Deploy.vue'),
        meta: { title: '部署任务' },
      },
      {
        path: 'sessions',
        name: 'sessions',
        component: () => import('./views/Sessions.vue'),
        meta: { title: '会话管理' },
      },
      {
        path: 'users',
        name: 'users',
        component: () => import('./views/Users.vue'),
        meta: { title: '用户管理' },
      },
      {
        path: 'billing',
        name: 'billing',
        component: () => import('./views/Billing.vue'),
        meta: { title: '计费流水' },
      },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

const router = createRouter({ history: createWebHistory(), routes })

// 路由守卫：未登录去登录页；非管理员一律踢回登录页（本后台只允许 admin）。
router.beforeEach(async (to) => {
  const auth = useAuthStore()

  if (to.meta.public) {
    if (to.name === 'login' && auth.loggedIn && auth.isAdmin) return { path: '/dashboard' }
    return true
  }

  if (!auth.loggedIn) {
    return {
      path: '/login',
      query: to.fullPath && to.fullPath !== '/' ? { redirect: to.fullPath } : {},
    }
  }

  // 本地只缓存了 token 而没有用户信息时，先向控制面确认身份。
  if (!auth.user) {
    try {
      await auth.fetchMe()
    } catch (error) {
      auth.logout()
      return { path: '/login', query: { redirect: to.fullPath } }
    }
  }

  if (!auth.isAdmin) {
    auth.logout()
    ElMessage.warning('该后台仅限管理员访问')
    return { path: '/login' }
  }

  return true
})

router.afterEach((to) => {
  document.title = to.meta.title ? to.meta.title + ' · ' + APP_NAME : APP_NAME
})

export default router
