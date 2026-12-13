<script setup>
import { computed } from 'vue'

// 轻量内联图标，避免为几个图标额外引入图标库；统一 24x24 线性风格。
const ICONS = {
  dashboard:
    '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="4" rx="1.5"/><rect x="14" y="11" width="7" height="10" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/>',
  games:
    '<path d="M6.5 8h11a4.5 4.5 0 0 1 4.4 5.4l-.5 3A3 3 0 0 1 16 18l-1.3-1.7H9.3L8 18a3 3 0 0 1-5.4-1.6l-.5-3A4.5 4.5 0 0 1 6.5 8Z"/><path d="M6 11v4M4 13h4"/><circle cx="16" cy="12" r=".9"/><circle cx="18" cy="14" r=".9"/>',
  nodes:
    '<rect x="3" y="3" width="18" height="7" rx="2"/><rect x="3" y="14" width="18" height="7" rx="2"/><path d="M7 6.5h.01M7 17.5h.01"/><path d="M12 6.5h5M12 17.5h5"/>',
  image:
    '<rect x="3" y="4" width="18" height="16" rx="2"/><circle cx="8.5" cy="9.5" r="1.8"/><path d="M21 15.5l-4.5-4.5L7 20"/>',
  deploy:
    '<path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3Z"/><path d="M4 7.5l8 4.5 8-4.5M12 21v-9"/>',
  sessions:
    '<circle cx="12" cy="12" r="9"/><path d="M10 8.5l6 3.5-6 3.5V8.5Z"/>',
  users:
    '<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0"/><path d="M16 5.2a3.5 3.5 0 0 1 0 6.6"/><path d="M18 14.2a6.5 6.5 0 0 1 3.5 5.8"/>',
  billing:
    '<rect x="3" y="5" width="18" height="14" rx="2"/><path d="M3 10h18"/><path d="M7 15h4"/>',
  clock:
    '<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3 2"/>',
  menu: '<path d="M4 7h16M4 12h16M4 17h16"/>',
  logout:
    '<path d="M15 4h3a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-3"/><path d="M10 8l-4 4 4 4"/><path d="M6 12h10"/>',
  plus: '<path d="M12 5v14M5 12h14"/>',
  refresh:
    '<path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/>',
  search:
    '<circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/>',
  copy:
    '<rect x="9" y="9" width="11" height="11" rx="2"/><path d="M6 15H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h8a2 2 0 0 1 2 2v1"/>',
  key:
    '<circle cx="8" cy="15" r="4"/><path d="M11 12l8-8M15 5l3 3M13 7l3 3"/>',
  cloud:
    '<path d="M7 18a4 4 0 0 1 .6-8 5 5 0 0 1 9.6 1.2A3.5 3.5 0 0 1 17 18H7Z"/><path d="M10.5 11.5l4 2.5-4 2.5v-5Z"/>',
}

const props = defineProps({
  name: { type: String, default: 'dashboard' },
  size: { type: [Number, String], default: 20 },
})

const markup = computed(() => ICONS[props.name] || ICONS.dashboard)
</script>

<template>
  <svg
    class="app-icon"
    :width="size"
    :height="size"
    viewBox="0 0 24 24"
    fill="none"
    stroke="currentColor"
    stroke-width="1.7"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
    v-html="markup"
  />
</template>

<style scoped>
.app-icon {
  display: inline-block;
  flex: none;
  vertical-align: -0.15em;
}
</style>
