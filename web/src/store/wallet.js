import { defineStore } from 'pinia'
import { walletApi } from '../api'

export const useWalletStore = defineStore('wallet', {
  state: () => ({
    userId: 0,
    balanceCents: 0,
    totalRechargeCents: 0,
    totalConsumeCents: 0,
    loaded: false,
    loading: false,
  }),
  actions: {
    apply(wallet) {
      if (!wallet) return
      this.userId = wallet.userId || this.userId
      this.balanceCents = Number(wallet.balanceCents || 0)
      this.totalRechargeCents = Number(wallet.totalRechargeCents || 0)
      this.totalConsumeCents = Number(wallet.totalConsumeCents || 0)
      this.loaded = true
    },
    async refresh() {
      this.loading = true
      try {
        const wallet = await walletApi.get()
        this.apply(wallet)
        return wallet
      } finally {
        this.loading = false
      }
    },
  },
})