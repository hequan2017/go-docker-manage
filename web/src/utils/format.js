// 金额一律使用分，展示时统一转成元。
export function money(cents) {
  return '¥' + (Number(cents || 0) / 100).toFixed(2)
}

export function signedMoney(cents) {
  const value = Number(cents || 0)
  if (value === 0) return money(0)
  return (value > 0 ? '+' : '-') + money(Math.abs(value))
}

export function memoryText(mb) {
  const value = Number(mb || 0)
  if (!value) return '—'
  const gb = value / 1024
  return (Number.isInteger(gb) ? gb : gb.toFixed(1)) + ' GB'
}

export function displayText(value, fallback = '—') {
  if (value === null || value === undefined || value === '') return fallback
  return value
}

export function durationText(seconds) {
  const total = Math.max(0, Math.floor(Number(seconds || 0)))
  const hours = Math.floor(total / 3600)
  const minutes = Math.floor((total % 3600) / 60)
  const secs = total % 60
  if (hours > 0) return hours + ' 小时 ' + minutes + ' 分'
  if (minutes > 0) return minutes + ' 分 ' + secs + ' 秒'
  return secs + ' 秒'
}

function pad(value) {
  return String(value).padStart(2, '0')
}

// 后端时间字符串直接展示；Docker 返回的 Unix 时间戳（秒）在该工具内格式化。
export function formatTimestamp(value) {
  if (value === null || value === undefined || value === '') return '—'
  if (typeof value === 'number') {
    const date = new Date(value > 100000000000 ? value : value * 1000)
    if (Number.isNaN(date.getTime())) return '—'
    return (
      date.getFullYear() +
      '-' +
      pad(date.getMonth() + 1) +
      '-' +
      pad(date.getDate()) +
      ' ' +
      pad(date.getHours()) +
      ':' +
      pad(date.getMinutes())
    )
  }
  return String(value)
}

export function shortId(value, length = 12) {
  if (!value) return '—'
  const text = String(value)
  return text.length > length ? text.slice(0, length) + '…' : text
}

const STATUS_MAP = {
  order: {
    provisioning: { label: '创建中', type: 'warning', tone: 'warning' },
    running: { label: '运行中', type: 'success', tone: 'success' },
    stopped: { label: '已停止', type: 'info', tone: 'info' },
    closed: { label: '已释放', type: 'info', tone: 'gray' },
    failed: { label: '创建失败', type: 'danger', tone: 'danger' },
  },
  node: {
    healthy: { label: '健康', type: 'success', tone: 'success' },
    unhealthy: { label: '异常', type: 'danger', tone: 'danger' },
    online: { label: '在线', type: 'success', tone: 'success' },
    offline: { label: '离线', type: 'info', tone: 'gray' },
    unknown: { label: '未知', type: 'info', tone: 'gray' },
  },
  container: {
    running: { label: '运行中', type: 'success', tone: 'success' },
    exited: { label: '已退出', type: 'info', tone: 'gray' },
    created: { label: '已创建', type: 'warning', tone: 'warning' },
    paused: { label: '已暂停', type: 'warning', tone: 'warning' },
    restarting: { label: '重启中', type: 'warning', tone: 'warning' },
    removing: { label: '删除中', type: 'info', tone: 'gray' },
    dead: { label: '异常', type: 'danger', tone: 'danger' },
  },
  user: {
    active: { label: '正常', type: 'success', tone: 'success' },
    disabled: { label: '已禁用', type: 'danger', tone: 'danger' },
  },
  plan: {
    active: { label: '在售', type: 'success', tone: 'success' },
    offline: { label: '已下架', type: 'info', tone: 'gray' },
  },
  tx: {
    recharge: { label: '充值', type: 'success', tone: 'success' },
    consume: { label: '消费', type: 'warning', tone: 'warning' },
    refund: { label: '退款', type: 'success', tone: 'success' },
    adjust: { label: '调整', type: 'info', tone: 'info' },
  },
}

export function statusMeta(kind, value) {
  const group = STATUS_MAP[kind] || {}
  return group[value] || { label: value || '未知', type: 'info', tone: 'gray' }
}

export function roleLabel(role) {
  return role === 'admin' ? '管理员' : '普通用户'
}

export function orderStatusOptions() {
  return [
    { value: 'provisioning', label: '创建中' },
    { value: 'running', label: '运行中' },
    { value: 'stopped', label: '已停止' },
    { value: 'closed', label: '已释放' },
    { value: 'failed', label: '创建失败' },
  ]
}