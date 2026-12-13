<script setup>
import { computed } from 'vue'
import { money } from '../utils/format'

// 近 7 日趋势柱状图：纯 CSS 实现，不引图表库。
// items: [{ date, label, sessions, revenueCents }]，metric: sessions | revenue
const props = defineProps({
  items: { type: Array, default: () => [] },
  metric: { type: String, default: 'sessions' },
})

function metricValue(item) {
  if (props.metric === 'revenue') return Number(item?.revenueCents) || 0
  return Number(item?.sessions) || 0
}

const values = computed(() => props.items.map(metricValue))
const maxValue = computed(() => Math.max(0, ...values.value))
const hasData = computed(() => values.value.some((value) => value > 0))

const gridLines = [4, 3, 2, 1, 0]

function barHeight(item) {
  const value = metricValue(item)
  if (!value || maxValue.value <= 0) return '0%'
  // 非零值至少给 4% 高度，避免小数值看不见
  return Math.max(4, (value / maxValue.value) * 100).toFixed(1) + '%'
}

function display(item) {
  const value = metricValue(item)
  return props.metric === 'revenue' ? money(value) : value + ' 次'
}

function tooltip(item) {
  return (
    (item?.date || '') +
    ' 会话 ' +
    (Number(item?.sessions) || 0) +
    ' 次，收入 ' +
    money(item?.revenueCents)
  )
}
</script>

<template>
  <div class="chart-wrap">
    <div v-if="!items.length" class="chart-empty">
      <el-empty description="暂无趋势数据" :image-size="76" />
    </div>
    <template v-else>
      <div class="chart">
        <div class="chart-grid" aria-hidden="true">
          <span v-for="line in gridLines" :key="line" class="grid-line" />
        </div>
        <div class="chart-body">
          <div v-for="item in items" :key="item.date" class="bar-col" :title="tooltip(item)">
            <div class="bar-track">
              <div
                class="bar"
                :class="{ empty: !metricValue(item) }"
                :style="{ height: barHeight(item) }"
              />
            </div>
            <span class="bar-value">{{ display(item) }}</span>
            <span class="bar-label">{{ item.label }}</span>
          </div>
        </div>
      </div>
      <p v-if="!hasData" class="chart-hint">近 7 日还没有产生数据，有新会话或扣费后会显示在这里。</p>
    </template>
  </div>
</template>

<style scoped>
.chart-wrap {
  width: 100%;
}

.chart {
  position: relative;
  height: 250px;
  padding: 0 4px;
}

.chart-grid {
  position: absolute;
  top: 0;
  left: 4px;
  right: 4px;
  bottom: 46px;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  pointer-events: none;
}

.grid-line {
  border-top: 1px dashed #eef1f7;
}

.chart-body {
  position: relative;
  display: flex;
  align-items: stretch;
  gap: 10px;
  height: 100%;
}

.bar-col {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: flex-end;
  height: 100%;
}

.bar-track {
  position: relative;
  width: 100%;
  flex: 1;
  min-height: 0;
  display: flex;
  align-items: flex-end;
  justify-content: center;
}

.bar {
  width: 58%;
  max-width: 44px;
  border-radius: 7px 7px 2px 2px;
  background: linear-gradient(180deg, #60a5fa, #2563eb);
  box-shadow: 0 4px 10px rgba(37, 99, 235, 0.18);
  transition: height 0.35s ease;
}

.bar.empty {
  background: #eef2f8;
  box-shadow: none;
}

.bar-value {
  margin-top: 8px;
  font-size: 11px;
  color: var(--ink-500);
  white-space: nowrap;
  font-variant-numeric: tabular-nums;
}

.bar-label {
  margin-top: 2px;
  font-size: 12px;
  color: var(--ink-400);
  white-space: nowrap;
}

.chart-hint {
  margin-top: 10px;
  font-size: 12px;
  color: var(--ink-400);
  text-align: center;
}

.chart-empty {
  padding: 18px 0;
}

@media (max-width: 720px) {
  .chart {
    height: 220px;
  }
  .bar-value {
    font-size: 10px;
  }
}
</style>
