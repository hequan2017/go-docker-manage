<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppIcon from '../../components/AppIcon.vue'
import PageHeader from '../../components/PageHeader.vue'
import { orderApi, planApi } from '../../api'
import { memoryText, money } from '../../utils/format'
import { useWalletStore } from '../../store/wallet'

const router = useRouter()
const wallet = useWalletStore()

const plans = ref([])
const loading = ref(false)
const loadError = ref('')

const deployVisible = ref(false)
const submitting = ref(false)
const selectedPlan = ref(null)
const formRef = ref(null)
const form = reactive({ name: '' })

const rules = {
  name: [
    { required: true, message: '请输入实例名称', trigger: 'blur' },
    {
      pattern: /^[a-z0-9][a-z0-9-]{1,39}$/,
      message: '2-40 位小写字母、数字或中划线，需以字母或数字开头',
      trigger: 'blur',
    },
  ],
}

const availablePlans = computed(() => plans.value.filter((plan) => Number(plan.stock) > 0).length)
const stockTotal = computed(() =>
  plans.value.reduce((sum, plan) => sum + Number(plan.stock || 0), 0),
)
const gpuTotal = computed(() =>
  plans.value.reduce((sum, plan) => sum + Number(plan.stock || 0) * Number(plan.gpuCount || 0), 0),
)
const nodeTotal = computed(() => {
  const ids = new Set(plans.value.map((plan) => plan.nodeId).filter(Boolean))
  return ids.size
})

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const list = await planApi.list()
    plans.value = Array.isArray(list) ? list : []
  } catch (error) {
    loadError.value = error?.bizMessage || '套餐加载失败'
    plans.value = []
  } finally {
    loading.value = false
  }
}

function openDeploy(plan) {
  if (Number(plan.stock) <= 0) return
  selectedPlan.value = plan
  form.name = ''
  deployVisible.value = true
  nextTick(() => formRef.value?.clearValidate())
}

async function submitDeploy() {
  if (!formRef.value || !selectedPlan.value) return
  const valid = await formRef.value.validate().catch(() => false)
  if (!valid) return
  submitting.value = true
  try {
    const order = await orderApi.create({
      planId: selectedPlan.value.id,
      name: form.name.trim(),
    })
    deployVisible.value = false
    wallet.refresh().catch(() => {})
    ElMessage.success(order?.status === 'running' ? '实例创建成功，已开始计费' : '实例创建中，请稍候')
    router.push('/instances')
  } catch (error) {
    const message = error?.bizMessage || '实例创建失败'
    ElMessage.error(message)
    if (message.includes('余额')) {
      deployVisible.value = false
      try {
        await ElMessageBox.confirm('账户余额不足以预扣 1 小时费用，是否前往钱包充值？', '余额不足', {
          confirmButtonText: '去充值',
          cancelButtonText: '稍后再试',
          type: 'warning',
        })
        router.push('/wallet')
      } catch (cancel) {}
    } else if (message.includes('库存')) {
      load()
    }
  } finally {
    submitting.value = false
  }
}

onMounted(() => {
  load()
  wallet.refresh().catch(() => {})
})
</script>

<template>
  <div class="page">
    <PageHeader title="GPU 市场" subtitle="选择算力套餐，按小时计费，随用随停。">
      <el-button :loading="loading" @click="load">刷新套餐</el-button>
    </PageHeader>

    <section class="market-hero">
      <div class="hero-content">
        <div class="hero-eyebrow"><span class="pulse" />资源实时可售</div>
        <h2>为你的模型，选一块合适的 GPU</h2>
        <p>
          预置 PyTorch 运行时镜像，创建后即可进入训练环境。停止实例暂停计费，释放时按实际使用时长多退少补。
        </p>
        <div class="hero-stats">
          <div><b>{{ availablePlans }}</b><span>在售套餐</span></div>
          <div><b>{{ gpuTotal }}</b><span>可租 GPU 卡</span></div>
          <div><b>{{ nodeTotal }}</b><span>可用节点</span></div>
        </div>
      </div>
      <div class="hero-art" aria-hidden="true">
        <div class="orbit orbit-a" />
        <div class="orbit orbit-b" />
        <div class="hero-chip"><AppIcon name="chip" :size="64" /></div>
        <div class="float-tag tag-a"><span class="dot" />GPU 就绪</div>
        <div class="float-tag tag-b">按小时计费</div>
      </div>
    </section>

    <div v-if="loadError && !plans.length" class="surface empty-wrap">
      <el-empty :description="loadError">
        <el-button type="primary" @click="load">重新加载</el-button>
      </el-empty>
    </div>

    <div v-else-if="!loading && !plans.length" class="surface empty-wrap">
      <el-empty description="暂无在售 GPU 套餐，请联系管理员上架套餐">
        <el-button @click="load">刷新</el-button>
      </el-empty>
    </div>

    <div v-else v-loading="loading" class="plan-grid">
      <article
        v-for="plan in plans"
        :key="plan.id"
        class="plan-card"
        :class="{ soldout: Number(plan.stock) <= 0 }"
      >
        <div class="plan-top">
          <div class="gpu-badge"><AppIcon name="chip" :size="17" />{{ plan.gpuModel || 'GPU' }}</div>
          <el-tag
            size="small"
            effect="light"
            :type="Number(plan.stock) > 0 ? 'success' : 'info'"
            class="stock-tag"
          >
            {{ Number(plan.stock) > 0 ? '可部署' : '已售罄' }}
          </el-tag>
        </div>

        <h3 class="plan-name">{{ plan.name }}</h3>
        <p class="plan-desc">{{ plan.description || '预置深度学习镜像，创建后即可使用。' }}</p>

        <div class="spec-grid">
          <div><span>显存</span><b>{{ memoryText(plan.memoryMb) }}</b></div>
          <div><span>CPU</span><b>{{ plan.cpuCores }} 核</b></div>
          <div><span>GPU</span><b>{{ plan.gpuCount }} × {{ plan.gpuModel }}</b></div>
          <div><span>库存</span><b>{{ plan.stock }} 台</b></div>
        </div>

        <div class="image-line" :title="plan.image">
          <AppIcon name="images" :size="14" />
          <span class="mono">{{ plan.image }}</span>
        </div>

        <div class="plan-foot">
          <div class="price">
            <b>{{ money(plan.pricePerHourCents) }}</b>
            <span>/ 小时</span>
          </div>
          <el-button
            type="primary"
            :disabled="Number(plan.stock) <= 0"
            @click="openDeploy(plan)"
          >
            {{ Number(plan.stock) > 0 ? '立即部署' : '库存不足' }}
          </el-button>
        </div>

        <div class="node-line">
          <AppIcon name="server" :size="13" />
          <span>节点 {{ plan.nodeName || '—' }}</span>
        </div>
      </article>
    </div>

    <el-dialog v-model="deployVisible" title="部署 GPU 实例" width="min(520px, 92vw)" destroy-on-close>
      <div v-if="selectedPlan" class="deploy-summary">
        <div>
          <div class="summary-name">{{ selectedPlan.name }}</div>
          <div class="summary-meta">
            {{ selectedPlan.gpuModel }} × {{ selectedPlan.gpuCount }} ·
            {{ selectedPlan.cpuCores }} 核 · {{ memoryText(selectedPlan.memoryMb) }}
          </div>
        </div>
        <div class="summary-price">{{ money(selectedPlan.pricePerHourCents) }}<span>/ 小时</span></div>
      </div>

      <el-form ref="formRef" :model="form" :rules="rules" label-position="top">
        <el-form-item label="实例名称" prop="name">
          <el-input
            v-model="form.name"
            maxlength="40"
            show-word-limit
            placeholder="例如 my-train"
            @keyup.enter="submitDeploy"
          />
        </el-form-item>
      </el-form>

      <el-alert
        type="warning"
        :closable="false"
        show-icon
        :title="'创建时将预扣 1 小时费用 ' + money(selectedPlan?.pricePerHourCents || 0)"
        description="停止实例期间不计费；释放时按实际使用秒数向上取整到小时结算，多退少补。"
      />

      <template #footer>
        <el-button @click="deployVisible = false">取消</el-button>
        <el-button type="primary" :loading="submitting" @click="submitDeploy">确认部署</el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style scoped>
.market-hero {
  position: relative;
  overflow: hidden;
  display: flex;
  justify-content: space-between;
  gap: 30px;
  padding: 30px 34px;
  margin-bottom: 22px;
  border-radius: 18px;
  color: #e2e8f0;
  background: radial-gradient(700px 340px at 88% 50%, rgba(59, 130, 246, 0.32), transparent 62%),
    radial-gradient(500px 260px at 10% -10%, rgba(124, 58, 237, 0.28), transparent 60%), #0b1220;
  box-shadow: 0 18px 40px rgba(15, 23, 42, 0.16);
}

.hero-content {
  position: relative;
  z-index: 2;
  max-width: 660px;
}

.hero-eyebrow {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  padding: 5px 11px;
  border: 1px solid rgba(96, 165, 250, 0.24);
  border-radius: 999px;
  background: rgba(37, 99, 235, 0.16);
  color: #93c5fd;
  font-size: 11.5px;
  letter-spacing: 0.04em;
}

.pulse {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: #22c55e;
  box-shadow: 0 0 0 4px rgba(34, 197, 94, 0.14);
}

.hero-content h2 {
  margin-top: 16px;
  font-size: 27px;
  line-height: 1.3;
  letter-spacing: -0.02em;
  color: #f8fafc;
  font-weight: 700;
}

.hero-content p {
  margin-top: 10px;
  max-width: 590px;
  color: #94a3b8;
  font-size: 13px;
  line-height: 1.8;
}

.hero-stats {
  display: flex;
  gap: 36px;
  margin-top: 24px;
}

.hero-stats b {
  display: block;
  color: #f8fafc;
  font-size: 22px;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}

.hero-stats span {
  display: block;
  margin-top: 2px;
  color: #64748b;
  font-size: 11.5px;
}

.hero-art {
  position: relative;
  width: 240px;
  flex: none;
  display: grid;
  place-items: center;
}

.hero-chip {
  position: relative;
  z-index: 2;
  width: 118px;
  height: 118px;
  display: grid;
  place-items: center;
  border-radius: 26px;
  color: #dbeafe;
  background: linear-gradient(145deg, rgba(59, 130, 246, 0.32), rgba(124, 58, 237, 0.24));
  border: 1px solid rgba(147, 197, 253, 0.32);
  box-shadow: 0 20px 50px rgba(37, 99, 235, 0.3), inset 0 1px 0 rgba(255, 255, 255, 0.18);
  transform: rotate(-8deg);
}

.orbit {
  position: absolute;
  border: 1px dashed rgba(147, 197, 253, 0.18);
  border-radius: 50%;
}

.orbit-a {
  width: 180px;
  height: 180px;
}

.orbit-b {
  width: 230px;
  height: 230px;
  border-color: rgba(147, 197, 253, 0.1);
}

.float-tag {
  position: absolute;
  z-index: 3;
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 10px;
  border-radius: 8px;
  border: 1px solid rgba(148, 163, 184, 0.18);
  background: rgba(15, 23, 42, 0.75);
  color: #cbd5e1;
  font-size: 11px;
  backdrop-filter: blur(8px);
}

.tag-a {
  top: 8px;
  right: 0;
}

.tag-b {
  bottom: 4px;
  left: 0;
}

.dot {
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: #22c55e;
}

.plan-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(310px, 1fr));
  gap: 18px;
  min-height: 160px;
}

.plan-card {
  display: flex;
  flex-direction: column;
  padding: 22px;
  background: #fff;
  border: 1px solid var(--line);
  border-radius: 16px;
  box-shadow: var(--shadow-sm);
  transition: transform 0.18s ease, box-shadow 0.18s ease, border-color 0.18s ease;
}

.plan-card:hover {
  transform: translateY(-3px);
  border-color: #c7d2fe;
  box-shadow: 0 16px 36px rgba(15, 23, 42, 0.09);
}

.plan-card.soldout {
  opacity: 0.78;
}

.plan-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
}

.gpu-badge {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  padding: 6px 10px;
  border-radius: 8px;
  background: linear-gradient(135deg, #eff6ff, #eef2ff);
  border: 1px solid #dbeafe;
  color: #1d4ed8;
  font-size: 12px;
  font-weight: 600;
}

.stock-tag {
  border-radius: 6px;
}

.plan-name {
  margin-top: 15px;
  font-size: 17px;
  font-weight: 650;
  color: var(--ink-900);
  line-height: 1.4;
}

.plan-desc {
  margin-top: 6px;
  color: var(--ink-500);
  font-size: 12.5px;
  line-height: 1.65;
  min-height: 40px;
}

.spec-grid {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 10px 14px;
  margin-top: 16px;
  padding: 14px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid #f1f5f9;
}

.spec-grid span {
  display: block;
  color: var(--ink-400);
  font-size: 11px;
}

.spec-grid b {
  display: block;
  margin-top: 2px;
  color: var(--ink-700);
  font-size: 12.5px;
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.image-line {
  display: flex;
  align-items: center;
  gap: 7px;
  margin-top: 13px;
  color: var(--ink-400);
  min-width: 0;
}

.image-line .mono {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.plan-foot {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 12px;
  margin-top: 18px;
  padding-top: 16px;
  border-top: 1px solid var(--line-soft);
}

.price b {
  color: var(--ink-900);
  font-size: 24px;
  font-weight: 700;
  letter-spacing: -0.02em;
  font-variant-numeric: tabular-nums;
}

.price span {
  margin-left: 4px;
  color: var(--ink-400);
  font-size: 11.5px;
}

.node-line {
  display: flex;
  align-items: center;
  gap: 6px;
  margin-top: 12px;
  color: var(--ink-400);
  font-size: 11.5px;
}

.deploy-summary {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
  padding: 14px 16px;
  margin-bottom: 18px;
  border-radius: 10px;
  background: #f8fafc;
  border: 1px solid var(--line-soft);
}

.summary-name {
  font-size: 14px;
  font-weight: 600;
  color: var(--ink-900);
}

.summary-meta {
  margin-top: 4px;
  color: var(--ink-500);
  font-size: 12px;
}

.summary-price {
  color: var(--brand-600);
  font-size: 18px;
  font-weight: 700;
  white-space: nowrap;
}

.summary-price span {
  margin-left: 3px;
  color: var(--ink-400);
  font-size: 11px;
  font-weight: 400;
}

@media (max-width: 900px) {
  .market-hero {
    padding: 24px 20px;
  }
  .hero-content h2 {
    font-size: 22px;
  }
  .hero-art {
    display: none;
  }
  .hero-stats {
    gap: 26px;
  }
  .plan-grid {
    grid-template-columns: 1fr;
  }
}
</style>