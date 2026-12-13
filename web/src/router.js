import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from './store/auth'

const routes = [
  {
    path: '/login',
    name: 'login',
    component: () => import('./views/Login.vue'),
    meta: { public: true, title: '登录' },
  },
  {
    path: '/',
    component: () => import('./layout/MainLayout.vue'),
    children: [
      {
        path: '',
        name: 'home',
        redirect: () => (useAuthStore().role === 'admin' ? '/admin/dashboard' : '/market'),
      },
      {
        path: 'market',
        name: 'market',
        component: () => import('./views/user/Market.vue'),
        meta: { title: 'GPU 市场', section: '用户控制台' },
      },
      {
        path: 'instances',
        name: 'instances',
        component: () => import('./views/user/Instances.vue'),
        meta: { title: '我的实例', section: '用户控制台' },
      },
      {
        path: 'wallet',
        name: 'wallet',
        component: () => import('./views/user/Wallet.vue'),
        meta: { title: '我的钱包', section: '用户控制台' },
      },
      { path: 'admin', redirect: '/admin/dashboard' },
      {
        path: 'admin/dashboard',
        name: 'admin-dashboard',
        component: () => import('./views/admin/Dashboard.vue'),
        meta: { title: '总览', section: '管理后台', admin: true },
      },
      {
        path: 'admin/monitor',
        name: 'admin-monitor',
        component: () => import('./views/admin/Monitor.vue'),
        meta: { title: '监控中心', section: '管理后台', admin: true },
      },
      {
        path: 'admin/users',
        name: 'admin-users',
        component: () => import('./views/admin/Users.vue'),
        meta: { title: '用户管理', section: '管理后台', admin: true },
      },
      {
        path: 'admin/nodes',
        name: 'admin-nodes',
        component: () => import('./views/admin/Nodes.vue'),
        meta: { title: '节点管理', section: '管理后台', admin: true },
      },
      {
        path: 'admin/plans',
        name: 'admin-plans',
        component: () => import('./views/admin/Plans.vue'),
        meta: { title: 'GPU 套餐管理', section: '管理后台', admin: true },
      },
      {
        path: 'admin/orders',
        name: 'admin-orders',
        component: () => import('./views/admin/Orders.vue'),
        meta: { title: '订单管理', section: '管理后台', admin: true },
      },
      {
        path: 'admin/containers',
        name: 'admin-containers',
        component: () => import('./views/admin/Containers.vue'),
        meta: { title: '容器管理', section: '管理后台', admin: true },
      },
      {
        path: 'admin/images',
        name: 'admin-images',
        component: () => import('./views/admin/Images.vue'),
        meta: { title: '镜像管理', section: '管理后台', admin: true },
      },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

const router = createRouter({ history: createWebHistory(), routes })

router.beforeEach((to) => {
  const auth = useAuthStore()
  if (to.meta.public) {
    if (to.name === 'login' && auth.loggedIn) {
      return auth.role === 'admin' ? '/admin/dashboard' : '/market'
    }
    return true
  }
  if (!auth.loggedIn) {
    return { path: '/login', query: to.fullPath && to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
  }
  if (to.meta.admin && auth.role !== 'admin') return '/market'
  return true
})

export default router
