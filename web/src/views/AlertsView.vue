<template>
  <div class="page">
    <n-card title="告警记录" size="small" style="margin-bottom: 12px">
      <template #header-extra>
        <n-button size="small" :loading="loading" @click="load">刷新</n-button>
      </template>
      <n-data-table size="small" :columns="alertCols" :data="alerts" :pagination="{ pageSize: 20 }" :bordered="false" />
    </n-card>
    <n-card title="报表 / 截图发送记录" size="small">
      <n-data-table size="small" :columns="reportCols" :data="reports" :pagination="{ pageSize: 10 }" :bordered="false" />
    </n-card>
  </div>
</template>

<script setup>
import { h, onMounted, ref } from 'vue'
import { NCard, NButton, NDataTable, NTag, NTooltip } from 'naive-ui'
import { api } from '../api'
import { ts } from '../format'

const alerts = ref([])
const reports = ref([])
const loading = ref(false)

const kindName = {
  err_rate: '报错率', zero_tok: '0 token', slow_frt: '首字慢', stream_err: '流中断', traffic: '流量中断', channel: '渠道状态', system: '系统', balance: '余额',
}
const sentCell = (ok, err) => {
  const tag = h(NTag, { size: 'small', type: ok ? 'success' : 'default', bordered: false }, () => (ok ? '已发送' : '未发送'))
  return err ? h(NTooltip, null, { trigger: () => tag, default: () => err }) : tag
}

const alertCols = [
  { title: '时间', key: 'ts', width: 150, render: (r) => ts(r.ts) },
  {
    title: '类型', key: 'kind', width: 110,
    render: (r) => {
      const [k, resolved] = r.kind.split(':')
      return h(NTag, { size: 'small', type: resolved ? 'success' : 'error' }, () => (kindName[k] || k) + (resolved ? ' · 恢复' : ''))
    },
  },
  { title: '标题', key: 'title', width: 200 },
  { title: '内容', key: 'body', render: (r) => h('pre', { class: 'body' }, r.body) },
  { title: 'Telegram', key: 'sent', width: 100, render: (r) => sentCell(r.sent, r.error) },
]
const reportCols = [
  { title: '时间', key: 'ts', width: 150, render: (r) => ts(r.ts) },
  { title: '报表', key: 'name', width: 160, render: (r) => (r.report_id?.startsWith('tg:') ? '📷 ' : '') + r.name },
  { title: '时段', key: 'slot', width: 180 },
  { title: '收件人', key: 'recipients' },
  { title: '结果', key: 'ok', width: 100, render: (r) => sentCell(r.ok, r.error) },
  { title: '错误', key: 'error', ellipsis: { tooltip: true } },
]

async function load() {
  loading.value = true
  try {
    const [a, r] = await Promise.all([api('alerts'), api('report-logs')])
    alerts.value = a.items || []
    reports.value = r.items || []
  } finally {
    loading.value = false
  }
}
onMounted(load)
</script>
