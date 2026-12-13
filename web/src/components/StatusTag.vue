<script setup>
import { computed } from 'vue'
import { statusMeta } from '../utils/format'

const props = defineProps({
  kind: { type: String, default: 'order' },
  value: { type: [String, Number], default: '' },
  size: { type: String, default: 'small' },
})

const meta = computed(() => statusMeta(props.kind, props.value))
</script>

<template>
  <el-tag :type="meta.type" :size="size" effect="light" :class="['status-tag', 'tone-' + meta.tone]">
    {{ meta.label }}
  </el-tag>
</template>