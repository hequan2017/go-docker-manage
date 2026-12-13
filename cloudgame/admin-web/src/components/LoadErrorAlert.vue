<script setup>
// 列表加载失败的统一提示。只在非静默加载（首屏/手动刷新）失败时展示，
// 自动刷新失败由各页面用更轻量的状态提示，避免反复打扰。
defineProps({
  message: { type: String, default: '' },
})
</script>

<template>
  <el-alert
    v-if="message"
    class="load-error-alert"
    type="error"
    :title="message"
    :closable="false"
    show-icon
  />
</template>

<style scoped>
.load-error-alert {
  margin-bottom: 16px;
  border-radius: 10px;
}
</style>
