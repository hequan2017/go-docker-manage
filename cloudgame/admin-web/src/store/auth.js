import { defineStore } from 'pinia'
import { authApi } from '../api'

const TOKEN_KEY = 'token'
const USER_KEY = 'user'

function readUser() {
  try {
    return JSON.parse(localStorage.getItem(USER_KEY) || 'null')
  } catch (error) {
    return null
  }
}

// 登录态：token + 当前用户。本后台只允许 role=admin 的账号。
export const useAuthStore = defineStore('auth', {
  state: () => ({
    token: localStorage.getItem(TOKEN_KEY) || '',
    user: readUser(),
    loading: false,
  }),
  getters: {
    loggedIn: (state) => Boolean(state.token),
    isAdmin: (state) => state.user?.role === 'admin',
    role: (state) => state.user?.role || 'user',
    displayName: (state) => state.user?.nickname || state.user?.username || '未登录',
    avatarLetter() {
      const name = this.displayName
      return name ? name.slice(0, 1).toUpperCase() : 'A'
    },
  },
  actions: {
    setSession(payload) {
      this.token = payload?.token || ''
      this.user = payload?.user || null
      if (this.token) localStorage.setItem(TOKEN_KEY, this.token)
      if (this.user) localStorage.setItem(USER_KEY, JSON.stringify(this.user))
    },
    setUser(user) {
      this.user = { ...(this.user || {}), ...(user || {}) }
      localStorage.setItem(USER_KEY, JSON.stringify(this.user))
    },
    async login(payload) {
      const data = await authApi.login(payload)
      const user = data?.user || null
      if (!user || user.role !== 'admin') {
        const error = new Error('该后台仅限管理员账号登录')
        error.bizMessage = error.message
        throw error
      }
      this.setSession(data)
      return data
    },
    async fetchMe() {
      if (!this.token) return null
      this.loading = true
      try {
        const info = await authApi.me()
        // /api/me 可能直接返回 user 对象，也可能返回 { user, balanceCents }
        const user = info?.user || info
        if (user && typeof user === 'object') this.setUser(user)
        return user
      } finally {
        this.loading = false
      }
    },
    logout() {
      this.token = ''
      this.user = null
      localStorage.removeItem(TOKEN_KEY)
      localStorage.removeItem(USER_KEY)
    },
  },
})
