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

// 管理端列表接口有两种响应形状：
//   - 旧版：数组（或包在 items/list 里的数组），不分页；
//   - 新版：带 page 参数时返回 { items, total, page, pageSize }。
// 这里统一成 { items, total, page, pageSize, paged }，页面只处理 items 与分页元信息。
export function asPage(data, fallbackPageSize = 20) {
  const items = asList(data)
  if (Array.isArray(data)) {
    return { items, total: items.length, page: 1, pageSize: fallbackPageSize, paged: false }
  }
  const source = data && typeof data === 'object' ? data : {}
  const total = Number(source.total)
  const page = Number(source.page)
  const pageSize = Number(source.pageSize)
  // 只有同时出现 items 与 total 才认为是新版分页响应；其余保持“未分页”展示。
  const paged = Array.isArray(source.items) && Number.isFinite(total) && total >= 0
  return {
    items,
    total: paged ? total : items.length,
    page: Number.isFinite(page) && page >= 1 ? page : 1,
    pageSize: Number.isFinite(pageSize) && pageSize >= 1 ? pageSize : fallbackPageSize,
    paged,
  }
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
