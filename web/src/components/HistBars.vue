<template>
  <div>
    <div v-if="title" style="font-weight: 600; margin: 8px 0 4px">
      {{ title }}
      <span class="muted" style="font-weight: normal; font-size: 12px">{{ summary }}</span>
    </div>
    <div v-if="!total" class="muted" style="font-size: 12px">无数据</div>
    <template v-else>
      <div v-for="(b, i) in rows" :key="i" class="bar-row">
        <div class="bar-label mono">{{ b.label }}</div>
        <div class="bar-track">
          <div class="bar-fill" :class="{ slow: b.slow, mark: b.mark }" :style="{ width: (b.cnt / maxCnt) * 100 + '%' }" />
        </div>
        <div class="bar-val">{{ b.cnt.toLocaleString('en-US') }} · {{ ((b.cnt / total) * 100).toFixed(1) }}%</div>
      </div>
    </template>
  </div>
</template>

<script setup>
import { computed } from 'vue'

const props = defineProps({
  title: String,
  summary: String,
  counts: { type: Array, default: () => [] },
  labels: { type: Array, default: () => [] },
  slowFrom: { type: Number, default: -1 }, // bucket index from which buckets are "slow"
  trim: { type: Boolean, default: true }, // hide empty buckets at the tail
  marks: { type: Array, default: () => [] }, // per-bucket highlight (e.g. outside the speed baseline)
})

const total = computed(() => props.counts.reduce((a, b) => a + b, 0))
const maxCnt = computed(() => Math.max(1, ...props.counts))
const rows = computed(() => {
  let last = props.counts.length - 1
  if (props.trim) while (last > 0 && !props.counts[last]) last--
  return props.counts.slice(0, last + 1).map((cnt, i) => ({
    cnt,
    label: props.labels[i] ?? i,
    slow: props.slowFrom >= 0 && i >= props.slowFrom,
    mark: !!props.marks[i],
  }))
})
</script>
