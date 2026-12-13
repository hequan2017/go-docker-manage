// 列表类响应在不同接口里可能是数组、也可能包在 items/list/records 中，这里统一取数组，
// 让页面只关心行数据，兼容后端字段命名的小幅差异。
const LIST_KEYS = [
  'items',
  'list',
  'records',
  'rows',
  'sessions',
  'games',
  'nodes',
  'users',
  'orders',
  'transactions',
]

export function asList(data) {
  if (Array.isArray(data)) return data
  if (!data || typeof data !== 'object') return []
  for (const key of LIST_KEYS) {
    if (Array.isArray(data[key])) return data[key]
  }
  if (Array.isArray(data.data)) return data.data
  return []
}

// 统计接口字段名未在契约中逐字固定，按候选键依次取值。
export function pickNumber(source, keys, fallback = 0) {
  if (!source || typeof source !== 'object') return fallback
  for (const key of keys) {
    const value = source[key]
    if (value !== null && value !== undefined && value !== '' && Number.isFinite(Number(value))) {
      return Number(value)
    }
  }
  return fallback
}

export function pickValue(source, keys, fallback = null) {
  if (!source || typeof source !== 'object') return fallback
  for (const key of keys) {
    const value = source[key]
    if (value !== null && value !== undefined) return value
  }
  return fallback
}

// 兼容 tags 是字符串（逗号分隔）或数组两种后端表示。
export function tagList(tags) {
  if (Array.isArray(tags)) return tags.filter(Boolean).map((item) => String(item))
  if (typeof tags === 'string') {
    return tags
      .split(/[,，、|]/)
      .map((item) => item.trim())
      .filter(Boolean)
  }
  return []
}
