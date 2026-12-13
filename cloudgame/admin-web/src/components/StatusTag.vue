<script setup>
import { computed } from 'vue'
import { statusMeta } from '../utils/format'

const props = defineProps({
  // session / node / game / user / order
  kind: { type: String, default: 'session' },
  value: { type: String, default: '' },
})

const meta = computed(() => statusMeta(props.kind, props.value))
</script>

<template>
  <el-tag
    size="small"
    effect="light"
    :type="meta.type"
    class="status-tag"
    :class="'tone-' + meta.tone"
  >
    {{ meta.label }}
  </el-tag>
</template>

<style scoped>
.status-tag {
  border-radius: 6px;
  font-weight: 500;
}
</style>
