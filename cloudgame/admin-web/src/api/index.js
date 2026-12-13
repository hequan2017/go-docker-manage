import axios from 'axios'
import { ElMessage } from 'element-plus'

// 控制面客户端：baseURL /api，开发环境由 Vite 代理到 http://127.0.0.1:8090。
// 所有响应统一为 { code, msg, data }，这里解包成 data；业务页面只处理数据本身。
const http = axios.create({ baseURL: '/api', timeout: 30000 })

http.interceptors.request.use((config) => {
  const token = localStorage.getItem('token')
  if (token) {
    config.headers = config.headers || {}
    config.headers.Authorization = 'Bearer ' + token
  }
  return config
})

let redirecting = false

// 401：清空登录态并跳登录页，保留当前地址便于登录后返回。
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
    // 非标准包体（例如纯文本）按原样返回，避免误伤。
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
    // 不写死端口：开发/联调可能用 18091、容器内为 8090，由部署方式决定。
    if (error.message === 'Network Error') message = '网络连接失败，请确认控制面服务已启动且地址可达'
    error.bizMessage = message
    error.status = status
    if (status === 401) {
      if (window.location.pathname === '/login') {
        if (!error.config?.silent) ElMessage.error(message)
      } else {
        handleUnauthorized()
      }
    } else if (status === 403) {
      if (!error.config?.silent) ElMessage.error('没有权限执行该操作')
    } else if (!error.config?.silent) {
      ElMessage.error(message)
    }
    return Promise.reject(error)
  },
)

const enc = (value) => encodeURIComponent(value)

export const authApi = {
  login: (payload) => http.post('/auth/login', payload, { silent: true }),
  me: () => http.get('/me', { silent: true }),
}

export const adminApi = {
  // 总览：在线会话、今日会话、今日收入、用户数、在线节点、平均时长
  stats: () => http.get('/admin/stats'),

  // 列表接口统一支持可选分页参数 { page, pageSize }：
  // 传 page 时返回 { items, total, page, pageSize }；不传 page 时保持旧数组形状，
  // 供总览、下拉选项等仍需要全量的调用方继续使用。
  games: (params = {}, options = {}) => http.get('/admin/games', { params, ...options }),
  createGame: (payload) => http.post('/admin/games', payload),
  updateGame: (gameId, payload) => http.put('/admin/games/' + enc(gameId), payload),
  deleteGame: (gameId) => http.delete('/admin/games/' + enc(gameId)),

  // 节点
  nodes: (params = {}, options = {}) => http.get('/admin/nodes', { params, ...options }),
  createNode: (payload) => http.post('/admin/nodes', payload),
  updateNode: (nodeId, payload) => http.put('/admin/nodes/' + enc(nodeId), payload),
  deleteNode: (nodeId) => http.delete('/admin/nodes/' + enc(nodeId)),
  // 健康检查是 TCP 探测，给它比普通请求更长的超时
  healthNode: (nodeId) =>
    http.post('/admin/nodes/' + enc(nodeId) + '/health', null, { timeout: 15000 }),
  // 节点池：控制面代理 node-agent 的 GET /api/pool，返回 ready/allocated/上限与池明细。
  // 控制面未接入（agentUrl 为空）或代理失败时统一返回 502；错误交给调用方在抽屉里展示，
  // 这里保持 silent，避免页面刷新时重复弹全局提示。
  nodePool: (nodeId) =>
    http.get('/admin/nodes/' + enc(nodeId) + '/pool', { timeout: 12000, silent: true }),

  // 镜像（PC Farm）：kind = system | game；列表支持 kind / status 过滤。
  // 自动刷新会传 { silent: true }，避免控制面短暂不可用时每 5 秒弹一次错误提示。
  images: (params = {}, options = {}) => http.get('/admin/images', { params, ...options }),
  createImage: (payload) => http.post('/admin/images', payload),
  updateImage: (imageId, payload) => http.put('/admin/images/' + enc(imageId), payload),
  deleteImage: (imageId) => http.delete('/admin/images/' + enc(imageId)),
  updateImageStatus: (imageId, status) =>
    http.post('/admin/images/' + enc(imageId) + '/status', { status }),

  // 部署任务（PC Farm）：控制面只登记任务，node-agent 轮询取走并回报进度。
  deployTasks: (params = {}, options = {}) =>
    http.get('/admin/deploy-tasks', { params, ...options }),
  createDeployTask: (payload) => http.post('/admin/deploy-tasks', payload),
  retryDeployTask: (taskId) =>
    http.post('/admin/deploy-tasks/' + enc(taskId) + '/retry'),
  deployTask: (taskId) => http.get('/admin/deploy-tasks/' + enc(taskId)),

  // 会话
  // 兼容旧的 sessions(status, options) 调用写法；推荐传 { page, pageSize, status, keyword }。
  sessions: (params = {}, options = {}) => {
    if (typeof params === 'string') params = params ? { status: params } : {}
    return http.get('/admin/sessions', {
      params,
      ...options,
    })
  },
  killSession: (sessionId) => http.post('/admin/sessions/' + enc(sessionId) + '/kill'),
  agentCommand: (sessionId) =>
    http.get('/admin/sessions/' + enc(sessionId) + '/agent-command'),

  // 用户
  users: (params = {}, options = {}) => http.get('/admin/users', { params, ...options }),
  updateUser: (userId, payload) => http.put('/admin/users/' + enc(userId), payload),
  adjustWallet: (userId, payload) =>
    http.post('/admin/users/' + enc(userId) + '/wallet', payload),

  // 计费流水（会话扣费）
  // 兼容旧的 orders(limit) 调用写法；推荐传 { page, pageSize, keyword }。
  orders: (params = {}, options = {}) => {
    if (typeof params === 'number') params = { limit: params }
    return http.get('/admin/orders', { params, ...options })
  },
}

export default http
