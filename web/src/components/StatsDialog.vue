<script setup>
import { computed, ref, watch } from 'vue'

const props = defineProps({
  modelValue: { type: Boolean, default: false },
  title: { type: String, default: '资源监控' },
  fetcher: { type: Function, required: true },
})
const emit = defineEmits(['update:modelValue'])

const visible = computed({
  get: () => props.modelValue,
  set: (value) => emit('update:modelValue', value),
})

const loading = ref(false)
const stats = ref(null)
const errorText = ref('')

const cpuPercent = computed(() => {
  const value = Number(stats.value?.cpuPercent || 0)
  return Math.max(0, Math.min(100, Number(value.toFixed(1))))
})

const memPercent = computed(() => {
  const used = Number(stats.value?.memUsageMb || 0)
  const limit = Number(stats.value?.memLimitMb || 0)
  if (!limit) return 0
  return Math.max(0, Math.min(100, Number(((used / limit) * 100).toFixed(1))))
})

function progressColor(percent) {
  if (percent >= 85) return '#dc2626'
  if (percent >= 65) return '#d97706'
  return '#2563eb'
}

function fixed(value, digits = 1) {
  return Number(value || 0).toFixed(digits)
}

async function load() {
  loading.value = true
  errorText.value = ''
  try {
    stats.value = await props.fetcher()
  } catch (error) {
    errorText.value = error?.bizMessage || error?.message || '监控数据加载失败'
    stats.value = null
  } finally {
    loading.value = false
  }
}

watch(visible, (value) => {
  if (value) {
    stats.value = null
    load()
  }
})
</script>

<template>
  <el-dialog v-model="visible" :title="title" width="min(640px, 92vw)" destroy-on-close>
    <div v-loading="loading" class="stats-body">
      <el-alert v-if="errorText" :title="errorText" type="error" :closable="false" show-icon class="mb-16" />
      <template v-if="stats">
        <div class="metric-block">
          <div class="metric-head">
            <span>CPU 使用率</span>
            <strong>{{ cpuPercent }}%</strong>
          </div>
          <el-progress
            :percentage="cpuPercent"
            :stroke-width="10"
            :color="progressColor(cpuPercent)"
            :show-text="false"
          />
        </div>
        <div class="metric-block">
          <div class="metric-head">
            <span>内存占用</span>
            <strong>{{ fixed(stats.memUsageMb, 0) }} / {{ fixed(stats.memLimitMb, 0) }} MB</strong>
          </div>
          <el-progress
            :percentage="memPercent"
            :stroke-width="10"
            :color="progressColor(memPercent)"
            :show-text="false"
          />
        </div>
        <el-descriptions :column="2" border class="details">
          <el-descriptions-item label="CPU">{{ fixed(stats.cpuPercent) }} %</el-descriptions-item>
          <el-descriptions-item label="进程数">{{ stats.pids ?? '—' }}</el-descriptions-item>
          <el-descriptions-item label="网络入站">{{ fixed(stats.netRxMb) }} MB</el-descriptions-item>
          <el-descriptions-item label="网络出站">{{ fixed(stats.netTxMb) }} MB</el-descriptions-item>
        </el-descriptions>
        <p class="hint">数据为最近一次采集结果，可点击“刷新”获取最新值。</p>
      </template>
      <el-empty v-else-if="!loading && !errorText" description="暂无监控数据" :image-size="80" />
    </div>
    <template #footer>
      <el-button :loading="loading" @click="load">刷新</el-button>
      <el-button @click="visible = false">关闭</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.stats-body {
  min-height: 160px;
}
.metric-block {
  margin-bottom: 18px;
}
.metric-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 8px;
  color: #475569;
  font-size: 13px;
}
.metric-head strong {
  color: #0f172a;
  font-variant-numeric: tabular-nums;
}
.details {
  margin-top: 22px;
}
.hint {
  margin-top: 12px;
  font-size: 12px;
  color: #94a3b8;
}
.mb-16 {
  margin-bottom: 16px;
}
</style>