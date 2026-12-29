<template>
  <n-input-number
    :value="modelValue === null || modelValue === undefined ? null : round(modelValue * 100)"
    :min="0"
    :max="100"
    :step="step"
    size="small"
    style="width: 120px"
    @update:value="(v) => $emit('update:modelValue', v === null ? 0 : v / 100)"
  >
    <template #suffix>%</template>
  </n-input-number>
</template>

<script setup>
import { NInputNumber } from 'naive-ui'
defineProps({ modelValue: Number, step: { type: Number, default: 1 } })
defineEmits(['update:modelValue'])
const round = (v) => Math.round(v * 100) / 100
</script>
