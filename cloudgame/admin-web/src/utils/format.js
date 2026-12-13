// 展示层格式化工具。金额在后端一律是「分」（int64），展示时才转成元。

function pad(value) {
  return String(value).padStart(2, '0')
}

// 分 -> ¥12.34
export function money(cents) {
  const value = Number(cents)
  return '¥' + (Number.isFinite(value) ? value / 100 : 0).toFixed(2)
}

// 带正负号的金额，用于调账/流水：+¥10.00 / -¥3.50
export function signedMoney(cents) {
  const value = Number(cents)
  if (!Number.isFinite(value) || value === 0) return money(0)
  return (value > 0 ? '+' : '-') + money(Math.abs(value))
}

// 分 -> 不带货币符号的元字符串，用于输入框回填
export function yuanText(cents) {
  const value = Number(cents)
  return (Number.isFinite(value) ? value / 100 : 0).toFixed(2)
}

// 元 -> 分，四舍五入到整数分，避免浮点金额
export function toCents(value) {
  const num = Number(value)
  if (!Number.isFinite(num)) return 0
  return Math.round(num * 100)
}

function toDate(value) {
  if (value === null || value === undefined || value === '') return null
  if (value instanceof Date) return Number.isNaN(value.getTime()) ? null : value
  if (typeof value === 'number') {
    // 兼容 Unix 秒 / 毫秒时间戳
    return new Date(value > 100000000000 ? value : value * 1000)
  }
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? null : date
}

// 后端 Go time.Time 序列化为 RFC3339 字符串；解析失败时原样返回，避免丢信息。
export function formatDateTime(value, withSeconds = false) {
  const date = toDate(value)
  if (!date) return value ? String(value) : '—'
  const base =
    date.getFullYear() +
    '-' +
    pad(date.getMonth() + 1) +
    '-' +
    pad(date.getDate()) +
    ' ' +
    pad(date.getHours()) +
    ':' +
    pad(date.getMinutes())
  return withSeconds ? base + ':' + pad(date.getSeconds()) : base
}

export function formatDate(value) {
  const date = toDate(value)
  if (!date) return value ? String(value) : '—'
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate())
}

// 按本地时区生成 YYYY-MM-DD，用于近 7 日聚合
export function dateKey(value) {
  const date = toDate(value)
  if (!date) return ''
  return date.getFullYear() + '-' + pad(date.getMonth() + 1) + '-' + pad(date.getDate())
}

// 秒 -> 3 小时 12 分 / 12 分 30 秒
export function durationText(seconds) {
  const total = Math.max(0, Math.floor(Number(seconds) || 0))
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  if (hours > 0) return hours + ' 小时 ' + minutes + ' 分'
  if (minutes > 0) return minutes + ' 分 ' + secs + ' 秒'
  return secs + ' 秒'
}

export function shortId(value, length = 14) {
  if (value === null || value === undefined || value === '') return '—'
  const text = String(value)
  return text.length > length ? text.slice(0, length) + '…' : text
}

export function emptyText(value, fallback = '—') {
  if (value === null || value === undefined || value === '') return fallback
  if (Array.isArray(value)) return value.length ? value.join('、') : fallback
  return value
}

// 容量使用率，返回 0-100 的整数；容量为 0 时返回 0，避免除零。
export function usagePercent(part, total) {
  const used = Number(part) || 0
  const cap = Number(total) || 0
  if (cap <= 0) return 0
  return Math.min(100, Math.round((used / cap) * 100))
}

// 游戏库 categories 的展示名，未知分类原样返回。
const CATEGORY_LABELS = {
  moba: 'MOBA',
  fps: 'FPS',
  rpg: 'RPG',
  racing: '竞速',
  sports: '体育',
  casual: '休闲',
}

export function categoryLabel(value) {
  if (!value) return '—'
  return CATEGORY_LABELS[value] || value
}

export const CATEGORY_OPTIONS = [
  { value: 'moba', label: 'MOBA' },
  { value: 'fps', label: 'FPS' },
  { value: 'rpg', label: 'RPG' },
  { value: 'racing', label: '竞速' },
  { value: 'sports', label: '体育' },
  { value: 'casual', label: '休闲' },
]

// 画质档位与 architecture.md 的倍率档位保持一致。
const QUALITY_LABELS = {
  '720p': '720p',
  '720p60': '720p60',
  '1080p': '1080p',
  '1080p60': '1080p60',
  '2k60': '2K60',
  '2k144': '2K144',
  '4k60': '4K60',
  '4k144': '4K144',
}

export function qualityLabel(value) {
  if (!value) return '—'
  return QUALITY_LABELS[value] || value
}

export function roleLabel(role) {
  return role === 'admin' ? '管理员' : '普通用户'
}

// 各业务实体的状态展示。unknown 未知状态回退成灰色 tag，不隐藏原始值。
const STATUS_MAP = {
  session: {
    creating: { label: '创建中', type: 'warning', tone: 'warning' },
    running: { label: '运行中', type: 'success', tone: 'success' },
    closing: { label: '结算中', type: 'warning', tone: 'warning' },
    closed: { label: '已结束', type: 'info', tone: 'gray' },
    failed: { label: '失败', type: 'danger', tone: 'danger' },
    arrears: { label: '欠费', type: 'danger', tone: 'danger' },
  },
  node: {
    online: { label: '在线', type: 'success', tone: 'success' },
    healthy: { label: '健康', type: 'success', tone: 'success' },
    degraded: { label: '降级', type: 'warning', tone: 'warning' },
    offline: { label: '离线', type: 'info', tone: 'gray' },
    unhealthy: { label: '异常', type: 'danger', tone: 'danger' },
    maintenance: { label: '维护中', type: 'warning', tone: 'warning' },
    unknown: { label: '未知', type: 'info', tone: 'gray' },
  },
  game: {
    online: { label: '已上架', type: 'success', tone: 'success' },
    offline: { label: '已下架', type: 'info', tone: 'gray' },
    active: { label: '已上架', type: 'success', tone: 'success' },
    inactive: { label: '已下架', type: 'info', tone: 'gray' },
    on_sale: { label: '已上架', type: 'success', tone: 'success' },
    off_sale: { label: '已下架', type: 'info', tone: 'gray' },
  },
  user: {
    active: { label: '正常', type: 'success', tone: 'success' },
    disabled: { label: '已禁用', type: 'danger', tone: 'danger' },
  },
  order: {
    consume: { label: '会话扣费', type: 'warning', tone: 'warning' },
    session: { label: '会话扣费', type: 'warning', tone: 'warning' },
    recharge: { label: '充值', type: 'success', tone: 'success' },
    refund: { label: '退款', type: 'success', tone: 'success' },
    adjust: { label: '人工调账', type: 'info', tone: 'info' },
  },
  image: {
    building: { label: '构建中', type: 'warning', tone: 'warning' },
    ready: { label: '就绪', type: 'success', tone: 'success' },
    deprecated: { label: '已弃用', type: 'info', tone: 'gray' },
  },
  deployTask: {
    pending: { label: '等待中', type: 'info', tone: 'gray' },
    running: { label: '执行中', type: 'warning', tone: 'warning' },
    success: { label: '成功', type: 'success', tone: 'success' },
    failed: { label: '失败', type: 'danger', tone: 'danger' },
  },
}

export function statusMeta(kind, value) {
  const group = STATUS_MAP[kind] || {}
  return group[value] || { label: value || '未知', type: 'info', tone: 'gray' }
}

// 镜像分层：system 是系统母盘（L0），game 是游戏增量盘（L1），会话差分盘（L2）不在管理面登记。
const IMAGE_KIND_MAP = {
  system: { label: '系统镜像', type: 'primary' },
  game: { label: '游戏镜像', type: 'warning' },
}

export function imageKindMeta(value) {
  return IMAGE_KIND_MAP[value] || { label: value || '未知', type: 'info' }
}

export function imageKindLabel(value) {
  return imageKindMeta(value).label
}

export const IMAGE_KIND_OPTIONS = [
  { value: 'system', label: '系统镜像' },
  { value: 'game', label: '游戏镜像' },
]

export const IMAGE_STATUS_OPTIONS = ['building', 'ready', 'deprecated'].map((value) => ({
  value,
  label: statusMeta('image', value).label,
}))

// 部署动作：reinstall 换母盘/重建差分盘，update 切换镜像版本，reset 会话层软重置。
const DEPLOY_ACTION_MAP = {
  reinstall: { label: '重装', type: 'danger' },
  update: { label: '更新', type: 'primary' },
  reset: { label: '重置', type: 'warning' },
}

export function deployActionMeta(value) {
  return DEPLOY_ACTION_MAP[value] || { label: value || '未知', type: 'info' }
}

export function deployActionLabel(value) {
  return deployActionMeta(value).label
}

export const DEPLOY_ACTION_OPTIONS = [
  { value: 'reinstall', label: '重装' },
  { value: 'update', label: '更新' },
  { value: 'reset', label: '重置' },
]

export const DEPLOY_STATUS_OPTIONS = ['pending', 'running', 'success', 'failed'].map((value) => ({
  value,
  label: statusMeta('deployTask', value).label,
}))

export function isOnlineStatus(value) {
  return value === 'online' || value === 'active' || value === 'on_sale' || value === 'healthy'
}
