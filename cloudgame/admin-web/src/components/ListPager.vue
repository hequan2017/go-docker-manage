<script setup>
// 列表分页器：统一 20/50/100 三档与中文分页布局。
// 后端老版本不返回分页信息时 paged=false，此时不渲染分页器，保持旧行为。
const props = defineProps({
  total: { type: Number, default: 0 },
  page: { type: Number, default: 1 },
  pageSize: { type: Number, default: 20 },
  pageSizes: { type: Array, default: () => [20, 50, 100] },
  disabled: { type: Boolean, default: false },
  paged: { type: Boolean, default: true },
})

const emit = defineEmits(['page-change', 'size-change'])

// 页码与每页条数分开上报：切换 pageSize 时父组件统一回到第 1 页，
// 避免 Element Plus 内部夹取页码与本地上限不一致。
function onCurrentChange(value) {
  emit('page-change', Number(value) || 1)
}

function onSizeChange(value) {
  emit('size-change', Number(value) || 20)
}
</script>

<template>
  <div v-if="paged" class="list-pager">
    <el-pagination
      background
      layout="total, sizes, prev, pager, next, jumper"
      :total="total"
      :current-page="page"
      :page-size="pageSize"
      :page-sizes="pageSizes"
      :disabled="disabled"
      @current-change="onCurrentChange"
      @size-change="onSizeChange"
    />
  </div>
</template>

<style scoped>
.list-pager {
  display: flex;
  justify-content: flex-end;
  padding-top: 14px;
}

@media (max-width: 720px) {
  .list-pager {
    justify-content: center;
    overflow-x: auto;
  }
}
</style>
