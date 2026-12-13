import { defineStore } from 'pinia'
import { authApi } from '../api'

function readUser() {
  try {
    return JSON.parse(localStorage.getItem('user') || 'null')
  } catch (error) {
    return null
  }
}

export const useAuthStore = defineStore('auth', {
  state: () => ({
    token: localStorage.getItem('token') || '',
    user: readUser(),
    refreshing: false,
  }),
  getters: {
    loggedIn: (state) => Boolean(state.token),
    role: (state) => state.user?.role || 'user',
    isAdmin: (state) => state.user?.role === 'admin',
    nickname: (state) => state.user?.nickname || state.user?.username || '用户',
    avatarLetter() {
      const name = this.nickname
      return name ? name.slice(0, 1).toUpperCase() : 'G'
    },
  },
  actions: {
    setSession(payload) {
      this.token = payload.token || ''
      this.user = payload.user || null
      if (this.token) localStorage.setItem('token', this.token)
      if (this.user) localStorage.setItem('user', JSON.stringify(this.user))
    },
    setUser(user) {
      this.user = { ...(this.user || {}), ...(user || {}) }
      localStorage.setItem('user', JSON.stringify(this.user))
    },
    async login(payload) {
      const data = await authApi.login(payload)
      this.setSession(data)
      return data
    },
    async register(payload) {
      return authApi.register(payload)
    },
    async fetchUserInfo() {
      if (!this.token) return null
      this.refreshing = true
      try {
        const info = await authApi.getInfo()
        if (info) this.setUser(info)
        return info
      } finally {
        this.refreshing = false
      }
    },
    logout() {
      this.token = ''
      this.user = null
      localStorage.removeItem('token')
      localStorage.removeItem('user')
    },
  },
})