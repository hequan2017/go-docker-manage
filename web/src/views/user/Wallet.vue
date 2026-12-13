<script setup>
import { computed, onMounted, ref } from 'vue'
import { ElMessage } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import StatusTag from '../../components/StatusTag.vue'
import { walletApi } from '../../api'
import { money, signedMoney } from '../../utils/format'
import { useWalletStore } from '../../store/wallet'

const wallet = useWalletStore()
const transactions = ref([])
const loading = ref(false)
const txLoading = ref(false)
const loadError = ref('')

const rechargeVisible = ref(false)
const amountYuan = ref(100)
const recharging = ref(false)
const quickAmounts = [10, 50, 100, 500, 1000]

const amountCents = computed(() => Math.round(Number(amountYuan.value || 0) * 100))

async function load() {
  loading.value = true
  txLoading.value = true
  loadError.value = ''
  try {
    const [walletData, txData] = await Promise.all([
      walletApi.get(),
      walletApi.transactions(50),
    ])
    wallet.apply(walletData)
    transactions.value = Array.isArray(txData) ? txData : []
  } catch (error) {
    loadError.value = error?.bizMessage || '钱包数据加载失败'
  } finally {
    loading.value = false
    txLoading.value = false
  }
}

function openRecharge(amount) {
  amountYuan.value = amount || 100
  rechargeVisible.value = true
}

async function submitRecharge() {
  const cents = amountCents.value
  if (!Number.isFinite(cents) || cents < 100) {
    ElMessage.warning('单次充值金额不能低于 ¥1.00')
    return
  }
  if (cents > 50000000) {
    ElMessage.warning('单次充值金额不能超过 ¥500,000.00')
    return
  }
  recharging.value = true
  try {
    const data = await walletApi.recharge(cents)
    wallet.apply(data)
    ElMessage.success('充值成功，余额已到账')
    rechargeVisible.value = false
    await load()
  } catch (error) {
    // 错误提示由 axios 拦截器统一展示
  } finally {
    recharging.value = false
  }
}

onMounted(load)
</script>

<template>
  <div class="page">
    <PageHeader title="我的钱包" subtitle="余额用于 GPU 实例预扣与释放结算，演示环境为模拟支付。">
      <el-button :loading="loading" @click="load">
        <AppIcon name="refresh" :size="15" />
        <span>刷新</span>
      </el-button>
      <el-button type="primary" @click="openRecharge(100)">充值</el-button>
    </PageHeader>

    <div v-if="loadError && !wallet.loaded" class="surface empty-wrap">
      <el-empty :description="loadError">
        <el-button type="primary" @click="load">重新加载</el-button>
      </el-empty>
    </div>

    <template v-else>
      <div class="wallet-grid">
        <section v-loading="loading" class="balance-card">
          <div class="balance-glow" />
          <div class="balance-head">
            <span class="balance-label">账户余额</span>
            <span class="balance-state"><i />可用</span>
          </div>
          <div class="balance-amount">{{ money(wallet.balanceCents) }}</div>
          <p class="balance-hint">可用于实例预扣与结算补扣，退款将原路返回余额。</p>

          <div class="balance-stats">
            <div>
              <span>累计充值</span>
              <b>{{ money(wallet.totalRechargeCents) }}</b>
            </div>
            <div>
              <span>累计消费</span>
              <b>{{ money(wallet.totalConsumeCents) }}</b>
            </div>
          </div>

          <div class="balance-actions">
            <el-button type="primary" @click="openRecharge(100)">立即充值</el-button>
            <el-button class="ghost-btn" @click="load">刷新余额</el-button>
          </div>
        </section>

        <section class="surface panel quick-card">
          <div class="panel-header">
            <div>
              <div class="panel-title">快捷充值</div>
              <div class="panel-desc">模拟支付通道，确认后立即到账</div>
            </div>
            <AppIcon name="wallet" :size="20" />
          </div>

          <div class="quick-grid">
            <button v-for="amount in quickAmounts" :key="amount" type="button" @click="openRecharge(amount)">
              <span>¥{{ amount }}</span>
              <em>立即到账</em>
            </button>
          </div>

          <el-button class="custom-btn" @click="openRecharge(null)">自定义充值金额</el-button>
          <p class="quick-note">演示环境不会发起真实支付，充值金额仅用于功能演示。</p>
        </section>
      </div>

      <section class="surface panel transactions">
        <div class="panel-header">
          <div>
            <div class="panel-title">充值记录 / 资金流水</div>
            <div class="panel-desc">最近 50 条记录，按时间倒序排列</div>
          </div>
          <el-button link type="primary" :loading="txLoading" @click="load">刷新流水</el-button>
        </div>

        <el-table v-loading="txLoading" :data="transactions" row-key="id">
          <el-table-column label="类型" width="96">
            <template #default="{ row }">
              <StatusTag kind="tx" :value="row.type" />
            </template>
          </el-table-column>
          <el-table-column label="金额" width="140">
            <template #default="{ row }">
              <span :class="Number(row.amountCents) >= 0 ? 'amount-positive' : 'amount-negative'">
                {{ signedMoney(row.amountCents) }}
              </span>
            </template>
          </el-table-column>
          <el-table-column label="余额" width="140">
            <template #default="{ row }">
              <span class="money">{{ money(row.balanceAfterCents) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="说明" min-width="220" prop="remark">
            <template #default="{ row }">{{ row.remark || '—' }}</template>
          </el-table-column>
          <el-table-column label="关联订单" width="120">
            <template #default="{ row }">
              <span class="mono">{{ row.orderId ? '#' + row.orderId : '—' }}</span>
            </template>
          </el-table-column>
          <el-table-column label="时间" width="172" prop="createdAt" />

          <template #empty>
            <div class="empty-wrap">
              <el-empty description="暂无资金流水，充值后会显示在这里" :image-size="92">
                <el-button type="primary" @click="openRecharge(100)">立即充值</el-button>
              </el-empty>
            </div>
          </template>
        </el-table>
      </section>
    </template>

    <el-dialog v-model="rechargeVisible" title="钱包充值" width="min(480px, 92vw)">
      <div class="recharge-block">
        <span class="recharge-label">充值金额</span>
        <div class="recharge-input">
          <span class="currency">¥</span>
          <el-input-number
            v-model="amountYuan"
            :min="1"
            :max="500000"
            :precision="2"
            :step="10"
            :controls="false"
            size="large"
          />
        </div>
        <p class="recharge-hint">单次充值范围 ¥1.00 ~ ¥500,000.00</p>
      </div>

      <div class="recharge-quick">
        <button v-for="amount in quickAmounts" :key="amount" type="button" @click="amountYuan = amount">
          ¥{{ amount }}
        </button>
      </div>

      <el-alert
        type="info"
        :closable="false"
        show-icon
        title="演示环境模拟支付"
        description="确认充值后余额立即到账，不会产生真实扣款。"
      />

      <div class="recharge-summary">
        <span>预计到账</span>
        <b>{{ money(amountCents) }}</b>
      </div>

      <template #footer>
        <el-button @click="rechargeVisible = false">取消</el-button>
        <el-button type="primary" :loading="recharging" @click="submitRecharge">确认充值</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.wallet-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.45fr) minmax(300px, 0.8fr);
  gap: 18px;
  margin-bottom: 18px;
}

.balance-card {
  position: relative;
  overflow: hidden;
  padding: 28px 30px;
  border-radius: 18px;
  color: #e2e8f0;
  background: radial-gradient(600px 300px at 90% -10%, rgba(59, 130, 246, 0.4), transparent 60%),
    linear-gradient(135deg, #0b1220, #111c33 65%, #172554);
  box-shadow: 0 18px 42px rgba(15, 23, 42, 0.2);
  min-height: 268px;
}

.balance-glow {
  position: absolute;
  right: -60px;
  bottom: -100px;
  width: 300px;
  height: 300px;
  border-radius: 50%;
  background: rgba(124, 58, 237, 0.22);
  filter: blur(70px);
  pointer-events: none;
}

.balance-head {
  position: relative;
  z-index: 2;
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.balance-label {
  color: #94a3b8;
  font-size: 12.5px;
  letter-spacing: 0.04em;
}

.balance-state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 9px;
  border-radius: 999px;
  background: rgba(34, 197, 94, 0.12);
  border: 1px solid rgba(34, 197, 94, 0.2);
  color: #86efac;
  font-size: 11px;
}

.balance-state i {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: #22c55e;
}

.balance-amount {
  position: relative;
  z-index: 2;
  margin-top: 14px;
  color: #fff;
  font-size: 42px;
  font-weight: 700;
  letter-spacing: -0.03em;
  font-variant-numeric: tabular-nums;
  line-height: 1.2;
}

.balance-hint {
  position: relative;
  z-index: 2;
  margin-top: 6px;
  color: #64748b;
  font-size: 12px;
}

.balance-stats {
  position: relative;
  z-index: 2;
  display: flex;
  gap: 44px;
  margin-top: 26px;
  padding-top: 18px;
  border-top: 1px solid rgba(148, 163, 184, 0.16);
}

.balance-stats span {
  display: block;
  color: #64748b;
  font-size: 11px;
}

.balance-stats b {
  display: block;
  margin-top: 4px;
  color: #e2e8f0;
  font-size: 16px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.balance-actions {
  position: relative;
  z-index: 2;
  display: flex;
  gap: 10px;
  margin-top: 22px;
}

.ghost-btn {
  background: rgba(148, 163, 184, 0.12) !important;
  border-color: rgba(148, 163, 184, 0.24) !important;
  color: #cbd5e1 !important;
}

.quick-card {
  display: flex;
  flex-direction: column;
}

.quick-grid {
  display: grid;
  grid-template-columns: repeat(3, 1fr);
  gap: 8px;
}

.quick-grid button {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 2px;
  padding: 12px 4px;
  border: 1px solid var(--line);
  border-radius: 9px;
  background: #f8fafc;
  cursor: pointer;
  transition: all 0.15s ease;
}

.quick-grid button:hover {
  border-color: #93c5fd;
  background: #eff6ff;
}

.quick-grid span {
  color: var(--ink-900);
  font-size: 14px;
  font-weight: 600;
}

.quick-grid em {
  color: var(--ink-400);
  font-size: 10px;
  font-style: normal;
}

.custom-btn {
  width: 100%;
  margin-top: 10px;
}

.quick-note {
  margin-top: auto;
  padding-top: 14px;
  color: var(--ink-400);
  font-size: 11px;
  line-height: 1.6;
}

.transactions {
  margin-bottom: 10px;
}

.recharge-block {
  padding: 4px 0 0;
}

.recharge-label {
  display: block;
  color: var(--ink-700);
  font-size: 13px;
  font-weight: 500;
  margin-bottom: 8px;
}

.recharge-input {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 0 16px;
  border: 1px solid var(--line);
  border-radius: 10px;
  height: 56px;
}

.currency {
  color: var(--ink-500);
  font-size: 20px;
  font-weight: 600;
}

.recharge-input :deep(.el-input-number) {
  width: 100%;
}

.recharge-input :deep(.el-input__wrapper) {
  box-shadow: none;
  padding: 0;
  background: transparent;
}

.recharge-input :deep(.el-input__inner) {
  font-size: 24px;
  font-weight: 600;
  color: var(--ink-900);
}

.recharge-hint {
  margin-top: 8px;
  color: var(--ink-400);
  font-size: 11.5px;
}

.recharge-quick {
  display: flex;
  gap: 8px;
  margin: 16px 0;
  flex-wrap: wrap;
}

.recharge-quick button {
  padding: 7px 14px;
  border: 1px solid var(--line);
  border-radius: 8px;
  background: #fff;
  color: var(--ink-600);
  font-size: 12px;
  cursor: pointer;
  transition: all 0.15s ease;
}

.recharge-quick button:hover {
  border-color: #93c5fd;
  color: var(--brand-600);
  background: #eff6ff;
}

.recharge-summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-top: 16px;
  padding-top: 14px;
  border-top: 1px solid var(--line-soft);
  color: var(--ink-500);
  font-size: 13px;
}

.recharge-summary b {
  color: var(--brand-700);
  font-size: 20px;
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1000px) {
  .wallet-grid {
    grid-template-columns: 1fr;
  }
  .quick-note {
    margin-top: 14px;
  }
}

@media (max-width: 600px) {
  .balance-card {
    padding: 22px 20px;
  }
  .balance-amount {
    font-size: 34px;
  }
  .balance-stats {
    gap: 28px;
  }
}
</style>