<template>
  <div class="page">
    <n-alert v-if="d?.source_error" type="error" title="无法连接数据源" style="margin-bottom: 12px">{{ d.source_error }}</n-alert>
    <n-alert v-if="c?.last_error" type="warning" :title="`最近错误（${ts(c.last_error_at)}）`" style="margin-bottom: 12px">{{ c.last_error }}</n-alert>
    <n-grid v-if="c" cols="1 s:2 l:4" responsive="screen" x-gap="12" y-gap="12">
      <n-gi>
        <n-card size="small" title="实时采集">
          <n-descriptions :column="1" size="small" label-placement="left">
            <n-descriptions-item label="数据延迟">
              <span :class="{ bad: c.lag_sec > 180 }">{{ c.lag_sec }} 秒</span>
              <n-tag v-if="c.catching_up" size="tiny" type="warning" style="margin-left: 6px">追赶中</n-tag>
            </n-descriptions-item>
            <n-descriptions-item label="数据截至">{{ ts(c.data_as_of) }}</n-descriptions-item>
            <n-descriptions-item label="游标（logs.id）">{{ num(c.cursor) }}</n-descriptions-item>
            <n-descriptions-item label="待回查空洞">{{ c.gaps }}（已补回 {{ num(c.gap_recovered) }}）</n-descriptions-item>
            <n-descriptions-item label="本次启动处理">实时 {{ num(c.rows_live) }} 行 · 回填 {{ num(c.rows_backfill) }} 行</n-descriptions-item>
            <n-descriptions-item label="启动于">{{ ts(c.started) }}</n-descriptions-item>
          </n-descriptions>
        </n-card>
      </n-gi>
      <n-gi>
        <n-card size="small" title="历史回填">
          <n-progress type="line" :percentage="Math.round(c.backfill.progress * 1000) / 10" :status="c.backfill.phase === 'done' ? 'success' : 'info'" />
          <n-descriptions :column="1" size="small" label-placement="left" style="margin-top: 8px">
            <n-descriptions-item label="阶段">{{ phaseText[c.backfill.phase] || c.backfill.phase || '—' }}</n-descriptions-item>
            <n-descriptions-item label="已覆盖到">{{ ts(c.backfill.low_ts) }}</n-descriptions-item>
            <n-descriptions-item label="第一阶段边界">{{ ts(c.backfill.phase1_ts) }}</n-descriptions-item>
            <n-descriptions-item label="最终目标">{{ ts(c.backfill.target_ts) }}</n-descriptions-item>
          </n-descriptions>
        </n-card>
      </n-gi>
      <n-gi>
        <n-card size="small" title="解析健康（近 1 小时）">
          <n-descriptions :column="1" size="small" label-placement="left">
            <n-descriptions-item label="处理行数">{{ num(c.health.rows) }}</n-descriptions-item>
            <n-descriptions-item label="other JSON 可解析">
              <span :class="{ bad: c.health.json_rate >= 0 && c.health.json_rate < 0.9 }">{{ pct(c.health.json_rate) }}</span>
            </n-descriptions-item>
            <n-descriptions-item label="流式 frt 有效">
              <span :class="{ bad: c.health.frt_rate >= 0 && c.health.frt_rate < 0.5 }">{{ pct(c.health.frt_rate) }}</span>（{{ num(c.health.stream) }} 次流式）
            </n-descriptions-item>
            <n-descriptions-item label="报错状态码可解析">
              <span :class="{ bad: c.health.status_rate >= 0 && c.health.status_rate < 0.5 }">{{ pct(c.health.status_rate) }}</span>（{{ num(c.health.errors) }} 次报错）
            </n-descriptions-item>
            <n-descriptions-item label="未知日志类型">{{ c.health.unknown }}</n-descriptions-item>
          </n-descriptions>
        </n-card>
      </n-gi>
      <n-gi>
        <n-card size="small" title="其他">
          <n-descriptions :column="1" size="small" label-placement="left">
            <n-descriptions-item label="渠道数">{{ c.channels }}（同步于 {{ ts(c.channels_sync_at, false) }}）</n-descriptions-item>
            <n-descriptions-item label="禁用原因可读">{{ c.other_info_readable ? '是' : '否（未授权 other_info）' }}</n-descriptions-item>
            <n-descriptions-item label="本地数据库">{{ bytes(d.db_size) }}</n-descriptions-item>
            <n-descriptions-item label="最早数据">{{ ts(d.oldest_hour) }}</n-descriptions-item>
            <n-descriptions-item label="版本">{{ d.version }}</n-descriptions-item>
          </n-descriptions>
        </n-card>
      </n-gi>
    </n-grid>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { NAlert, NGrid, NGi, NCard, NDescriptions, NDescriptionsItem, NTag, NProgress } from 'naive-ui'
import { api } from '../api'
import { ts, num, pct, bytes } from '../format'

const d = ref(null)
const c = computed(() => d.value?.collector)
const phaseText = { phase1: '第一阶段（随时运行）', phase2: '第二阶段（低峰时段运行中）', waiting_offpeak: '第二阶段（等待低峰时段）', done: '已完成' }

async function load() {
  try {
    d.value = await api('status')
  } catch {
    /* ignore */
  }
}
let timer
onMounted(() => {
  load()
  timer = setInterval(load, 10000)
})
onBeforeUnmount(() => clearInterval(timer))
</script>
