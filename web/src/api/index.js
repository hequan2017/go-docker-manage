import axios from 'axios'
import { ElMessage } from 'element-plus'

// 统一网关客户端：baseURL /api，自动携带 token，解包 { code, msg, data }。
const http = axios.create({ baseURL: '/api', timeout: 40000 })

http.interceptors.request.use((config) => {
  const token = localStorage.getItem('token')
  if (token) {
    config.headers = config.headers || {}
    config.headers.Authorization = 'Bearer ' + token
  }
  return config
})

let redirecting = false

function handleUnauthorized() {
  localStorage.removeItem('token')
  localStorage.removeItem('user')
  if (redirecting || window.location.pathname === '/login') return
  redirecting = true
  ElMessage.warning('登录已过期，请重新登录')
  const current = window.location.pathname + window.location.search
  window.location.replace('/login?redirect=' + encodeURIComponent(current))
}

http.interceptors.response.use(
  (response) => {
    const body = response.data
    if (!body || typeof body !== 'object' || !Object.prototype.hasOwnProperty.call(body, 'code')) {
      return body
    }
    if (body.code === 0) return body.data
    const error = new Error(body.msg || '请求失败')
    error.bizMessage = body.msg || '请求失败'
    error.code = body.code
    if (!response.config.silent) ElMessage.error(error.bizMessage)
    return Promise.reject(error)
  },
  (error) => {
    const status = error.response?.status
    const body = error.response?.data
    let message = body?.msg || error.message || '请求失败'
    if (error.code === 'ECONNABORTED') message = '请求超时，请稍后重试'
    if (error.message === 'Network Error') message = '网络连接失败，请确认后端服务已启动'
    error.bizMessage = message
    error.status = status
    if (status === 401) {
      if (window.location.pathname === '/login') {
        if (!error.config?.silent) ElMessage.error(message)
      } else {
        handleUnauthorized()
      }
    } else if (!error.config?.silent) {
      ElMessage.error(message)
    }
    return Promise.reject(error)
  },
)

const enc = (value) => encodeURIComponent(value)

function asLogText(value) {
  if (typeof value === 'string') return value
  if (value && typeof value === 'object') {
    return value.logs || value.content || JSON.stringify(value, null, 2)
  }
  return value == null ? '' : String(value)
}

export const authApi = {
  login: (payload) => http.post('/auth/login', payload, { silent: true }),
  register: (payload) => http.post('/auth/register', payload, { silent: true }),
  getInfo: () => http.get('/user/info', { silent: true }),
  changePassword: (payload) => http.put('/user/password', payload),
}

export const planApi = {
  list: () => http.get('/plans'),
  detail: (planId) => http.get('/plans/' + enc(planId)),
}

export const walletApi = {
  get: () => http.get('/wallet'),
  recharge: (amountCents) => http.post('/wallet/recharge', { amountCents }),
  transactions: (limit = 50) => http.get('/wallet/transactions', { params: { limit } }),
}

export const orderApi = {
  list: (params) => http.get('/orders', { params }),
  detail: (orderId) => http.get('/orders/' + enc(orderId)),
  create: (payload) => http.post('/orders', payload, { silent: true }),
  start: (orderId) => http.post('/orders/' + enc(orderId) + '/start'),
  stop: (orderId) => http.post('/orders/' + enc(orderId) + '/stop'),
  release: (orderId) => http.delete('/orders/' + enc(orderId), { silent: true }),
  logs: (orderId, tail = 200) =>
    http.get('/orders/' + enc(orderId) + '/logs', { params: { tail } }).then(asLogText),
  stats: (orderId) => http.get('/orders/' + enc(orderId) + '/stats'),
}

export const adminApi = {
  dashboard: () => http.get('/admin/dashboard'),
  monitor: () => http.get('/admin/monitor'),

  users: (params) => http.get('/admin/users', { params }),
  createUser: (payload) => http.post('/admin/users', payload),
  updateUser: (userId, payload) => http.put('/admin/users/' + enc(userId), payload),
  resetPassword: (userId, password) =>
    http.post('/admin/users/' + enc(userId) + '/reset-password', { password }),
  adjustWallet: (userId, payload) =>
    http.post('/admin/users/' + enc(userId) + '/wallet', payload),

  nodes: () => http.get('/admin/nodes'),
  createNode: (payload) => http.post('/admin/nodes', payload),
  updateNode: (nodeId, payload) => http.put('/admin/nodes/' + enc(nodeId), payload),
  deleteNode: (nodeId) => http.delete('/admin/nodes/' + enc(nodeId)),
  health: (nodeId) => http.post('/admin/nodes/' + enc(nodeId) + '/health'),

  plans: () => http.get('/admin/plans'),
  createPlan: (payload) => http.post('/admin/plans', payload),
  updatePlan: (planId, payload) => http.put('/admin/plans/' + enc(planId), payload),
  deletePlan: (planId) => http.delete('/admin/plans/' + enc(planId)),

  orders: (params) => http.get('/admin/orders', { params }),
  forceReleaseOrder: (orderId) =>
    http.delete('/admin/orders/' + enc(orderId), { silent: true }),

  containers: (nodeId, all = true) =>
    http.get('/admin/nodes/' + enc(nodeId) + '/containers', { params: { all: all ? 1 : 0 } }),
  containerAction: (nodeId, containerId, action) =>
    http.post('/admin/nodes/' + enc(nodeId) + '/containers/' + enc(containerId) + '/' + enc(action)),
  removeContainer: (nodeId, containerId, force = true) =>
    http.delete('/admin/nodes/' + enc(nodeId) + '/containers/' + enc(containerId), {
      params: { force: force ? 1 : 0 },
    }),
  containerLogs: (nodeId, containerId, tail = 200) =>
    http
      .get('/admin/nodes/' + enc(nodeId) + '/containers/' + enc(containerId) + '/logs', {
        params: { tail },
      })
      .then(asLogText),
  containerStats: (nodeId, containerId) =>
    http.get('/admin/nodes/' + enc(nodeId) + '/containers/' + enc(containerId) + '/stats'),

  images: (nodeId) => http.get('/admin/nodes/' + enc(nodeId) + '/images'),
  pullImage: (nodeId, ref) =>
    http.post('/admin/nodes/' + enc(nodeId) + '/images/pull', { ref }),
  removeImage: (nodeId, ref, force = true) =>
    http.delete('/admin/nodes/' + enc(nodeId) + '/images', {
      params: { ref, force: force ? 1 : 0 },
    }),
}

export default http
