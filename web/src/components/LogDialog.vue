<script setup>
import { computed, ref, watch } from 'vue'

const props = defineProps({
  modelValue: { type: Boolean, default: false },
  title: { type: String, default: '日志' },
  fetcher: { type: Function, required: true },
  tail: { type: Number, default: 200 },
})
const emit = defineEmits(['update:modelValue'])

const visible = computed({
  get: () => props.modelValue,
  set: (value) => emit('update:modelValue', value),
})

const loading = ref(false)
const tailCount = ref(props.tail)
const logText = ref('')
const errorText = ref('')

async function load() {
  loading.value = true
  errorText.value = ''
  try {
    const result = await props.fetcher(tailCount.value)
    logText.value = typeof result === 'string' ? result : ''
  } catch (error) {
    errorText.value = error?.bizMessage || error?.message || '日志加载失败'
    logText.value = ''
  } finally {
    loading.value = false
  }
}

watch(visible, (value) => {
  if (value) {
    logText.value = ''
    load()
  }
})
</script>

<template>
  <el-dialog v-model="visible" :title="title" width="min(900px, 92vw)" destroy-on-close>
    <div class="log-toolbar">
      <el-radio-group v-model="tailCount" size="small" @change="load">
        <el-radio-button :value="100">100 行</el-radio-button>
        <el-radio-button :value="200">200 行</el-radio-button>
        <el-radio-button :value="500">500 行</el-radio-button>
      </el-radio-group>
      <div class="spacer" />
      <el-button size="small" :loading="loading" @click="load">刷新日志</el-button>
    </div>
    <el-alert v-if="errorText" :title="errorText" type="error" :closable="false" show-icon class="mb-12" />
    <pre v-loading="loading" class="log-view">{{ logText || (loading ? '正在加载日志…' : '暂无日志输出') }}</pre>
    <template #footer>
      <el-button @click="visible = false">关闭</el-button>
    </template>
  </el-dialog>
</template>

<style scoped>
.mb-12 {
  margin-bottom: 12px;
}
</style>