<template>
  <n-modal :show="show" preset="card" :title="title" style="width: min(1000px, 96vw)" @update:show="$emit('update:show', $event)">
    <div class="muted" style="font-size: 12px; margin-top: -8px; margin-bottom: 8px">{{ path }} · {{ rangeLabel }}</div>
    <n-tabs v-model:value="tabValue" type="line" animated>
      <n-tab-pane v-if="node" name="outcome" :tab="`成功率 ${pct(node.uv ? m.u_succ_rate : m.succ_rate)}`">
        <template v-if="node.uv">
          <div class="sec-title">用户视角 <span class="muted">（每个用户请求按最后一次尝试的结果计一次）</span></div>
          <div class="muted note">
            被重试掉的报错用户看不到，不算失败；判断顺序：最终报错 → 流中断 → 0 token → 小 token（&lt; {{ th.small_tok }}）→ 其余为成功。
            用户错误（状态码 {{ (th.user_error_status || []).join('、') || '未设置' }}）和用户取消（客户端主动断开）单独列出，不计入成功率。
          </div>
          <div class="outcome-bar">
            <div v-for="o in userOutcomes" :key="o.key" :style="{ width: share(o.n, m.u_base, true), background: o.color }" :title="`${o.label} ${num(o.n)}`" />
          </div>
          <n-table size="small" :single-line="false" class="outcome-table">
            <thead>
              <tr><th>结果</th><th style="text-align: right">请求数</th><th style="text-align: right">占比</th></tr>
            </thead>
            <tbody>
              <tr v-for="o in userOutcomes" :key="o.key">
                <td><span class="swatch" :style="{ background: o.color }" />{{ o.label }}</td>
                <td style="text-align: right">{{ num(o.n) }}</td>
                <td style="text-align: right" :class="o.key === 'succ' ? succCls(m.u_succ_rate) : ''">{{ share(o.n, m.u_base) || '—' }}</td>
              </tr>
              <tr>
                <td><b>计入成功率的请求</b></td>
                <td style="text-align: right"><b>{{ num(m.u_base) }}</b></td>
                <td />
              </tr>
              <tr class="muted">
                <td>用户错误（不计入）</td>
                <td style="text-align: right">{{ num(m.u_user_err) }}</td>
                <td style="text-align: right">{{ share(m.u_user_err, m.u_req) }}</td>
              </tr>
              <tr class="muted">
                <td>用户取消（不计入）</td>
                <td style="text-align: right">{{ num(m.cancel) }}</td>
                <td style="text-align: right">{{ share(m.cancel, m.u_req) }}</td>
              </tr>
            </tbody>
          </n-table>
          <div class="muted note" style="margin-top: 8px">
            重试：{{ num(m.err_retried) }} 次报错被重试掉；{{ num(m.rescued) }} 个请求重试后成功<template v-if="m.ok">（占成功日志的 {{ share(m.rescued, m.ok) }}）</template>。
            <template v-if="finalErrs.length">最终报错按状态码：
              <span v-for="(e, i) in finalErrs" :key="e.k"><template v-if="i">、</template><span :class="e.user ? '' : 'bad'">{{ e.k === 'other' ? '其他/未知' : e.k }}</span> ×{{ num(e.n) }}</span>
              （红色计入失败）
            </template>
          </div>
        </template>

        <div class="sec-title" :style="{ marginTop: node.uv ? '18px' : 0 }">渠道视角 <span class="muted">（每次渠道尝试各算一次）</span></div>
        <div class="muted note">
          判断顺序：渠道报错 → 流中断（不论已输出多少）→ 0 token → 小 token → 其余为成功。用户取消不计入。
          <template v-if="node.tok_excluded"><br />该模型不统计 token，只扣除报错和流中断。</template>
        </div>
        <div class="outcome-bar">
          <div v-for="o in outcomes" :key="o.key" :style="{ width: share(o.n, m.req - (m.cancel || 0), true), background: o.color }" :title="`${o.label} ${num(o.n)}`" />
        </div>
        <n-table size="small" :single-line="false" class="outcome-table">
          <thead>
            <tr><th>结果</th><th style="text-align: right">次数</th><th style="text-align: right">占比</th></tr>
          </thead>
          <tbody>
            <tr v-for="o in outcomes" :key="o.key">
              <td><span class="swatch" :style="{ background: o.color }" />{{ o.label }}</td>
              <td style="text-align: right">{{ num(o.n) }}</td>
              <td style="text-align: right" :class="o.key === 'succ' ? succCls(m.succ_rate) : ''">{{ share(o.n, m.req - (m.cancel || 0)) || '—' }}</td>
            </tr>
            <tr>
              <td><b>全部尝试</b><span v-if="m.cancel" class="muted">（另有用户取消 {{ num(m.cancel) }}）</span></td>
              <td style="text-align: right"><b>{{ num(m.req - (m.cancel || 0)) }}</b></td>
              <td />
            </tr>
          </tbody>
        </n-table>
      </n-tab-pane>

      <n-tab-pane name="errors" :tab="`报错 Top5（${num(errs?.relay_total ?? 0)}）`">
        <n-spin :show="loading">
          <div v-if="errs && !errs.relay.length" class="muted">该时间段内没有报错</div>
          <div v-for="g in errs?.relay || []" :key="g.key" style="margin-bottom: 14px">
            <div style="display: flex; align-items: center; gap: 8px">
              <n-tag :type="tagType(g.key)" size="small" class="mono">{{ g.key === 'unknown' ? '未知状态码' : g.key }}</n-tag>
              <b>{{ num(g.cnt) }} 次</b>
              <span class="muted">{{ share(g.cnt, errs.relay_total) }}</span>
            </div>
            <div v-for="(it, i) in g.items" :key="i" style="margin: 4px 0 0 12px; font-size: 13px; display: flex; gap: 8px">
              <span class="muted mono" style="flex: none; width: 70px; text-align: right">×{{ num(it.cnt) }}</span>
              <span>
                <n-tag v-if="it.code" size="tiny" :bordered="false" style="margin-right: 4px">{{ it.code }}</n-tag>{{ it.text }}
              </span>
            </div>
          </div>
        </n-spin>
      </n-tab-pane>

      <n-tab-pane name="stream" :tab="`流中断（${num(errs?.stream_total ?? 0)}）`">
        <n-spin :show="loading">
          <div class="muted" style="font-size: 12px; margin-bottom: 8px">请求成功并计费，但流式输出异常结束（stream_status = error）。按结束原因统计。</div>
          <div v-if="errs && !errs.stream.length" class="muted">该时间段内没有流异常中断</div>
          <div v-for="g in errs?.stream || []" :key="g.key" style="margin-bottom: 14px">
            <div style="display: flex; align-items: center; gap: 8px">
              <n-tag type="warning" size="small" class="mono">{{ g.key }}</n-tag>
              <b>{{ num(g.cnt) }} 次</b>
              <span class="muted">{{ share(g.cnt, errs.stream_total) }}</span>
            </div>
            <div v-for="(it, i) in g.items" :key="i" style="margin: 4px 0 0 12px; font-size: 13px; display: flex; gap: 8px">
              <span class="muted mono" style="flex: none; width: 70px; text-align: right">×{{ num(it.cnt) }}</span>
              <span>{{ it.text }}</span>
            </div>
          </div>
        </n-spin>
      </n-tab-pane>

      <n-tab-pane v-if="node?.h" name="flow" tab="流速分布">
        <div style="display: flex; gap: 28px; flex-wrap: wrap; margin: 4px 0 10px">
          <n-statistic label="流式 平均流速">
            <span :class="{ bad: node.speed_flag }">{{ tps(m.flow_stream) }}</span><span class="muted" style="font-size: 13px"> t/s</span>
            <template #suffix><span class="muted" style="font-size: 12px">n={{ num(m.flow_stream_n) }}</span></template>
          </n-statistic>
          <n-statistic label="流式 P50 / P90">
            {{ m.flow_stream_n ? tps(m.flow_p50) + ' / ' + tps(m.flow_p90) : '—' }}<span class="muted" style="font-size: 13px"> t/s</span>
          </n-statistic>
          <n-statistic label="非流式 平均流速">
            {{ tps(m.flow_nonstream) }}<span class="muted" style="font-size: 13px"> t/s</span>
            <template #suffix><span class="muted" style="font-size: 12px">n={{ num(m.flow_nonstream_n) }}</span></template>
          </n-statistic>
          <n-statistic label="生成速度（不含首字等待）">
            {{ tps(m.gen_speed) }}<span class="muted" style="font-size: 13px"> t/s</span>
            <template #suffix><span class="muted" style="font-size: 12px">n={{ num(m.gen_speed_n) }}</span></template>
          </n-statistic>
        </div>
        <n-alert v-if="node.speed_ref" :type="node.speed_flag ? 'error' : 'success'" :show-icon="false" style="margin-bottom: 8px; font-size: 13px">
          流速基准（规则 <span class="mono">{{ node.speed_ref.pattern }}</span>）：{{ node.speed_ref.baseline }} ± {{ node.speed_ref.deviation }} t/s，正常范围
          {{ Math.max(0, node.speed_ref.baseline - node.speed_ref.deviation) }}–{{ node.speed_ref.baseline + node.speed_ref.deviation }} t/s。
          <template v-if="node.speed_flag">当前明显{{ node.speed_flag === 'slow' ? '偏慢' : '偏快' }}，可能不是原版模型或被降级。</template>
          <template v-else-if="m.flow_stream_n < (thresholds.speed_min_samples || 0)">样本数不足 {{ thresholds.speed_min_samples }}，暂不判断。</template>
          <template v-else>在正常范围内。</template>
        </n-alert>
        <HistBars
          title="流式流速分布（每个请求：输出 token ÷ 总耗时）"
          :counts="node.h.flow"
          :labels="flowLabels"
          :marks="flowMarks"
        />
        <div class="muted" style="font-size: 12px; margin-top: 8px">
          流速与 new-api 日志页显示的 t/s 一致（completion_tokens ÷ use_time，包含首字等待，use_time 为整秒）；输出为 0 或耗时为 0 的请求不计入。
          生成速度 = Σ输出 token ÷ Σ（总耗时 − 首字耗时），只统计生成 ≥ 1 秒的流式请求，更接近模型本身的出字速度。红色柱 = 超出流速基准范围。
        </div>
      </n-tab-pane>

      <n-tab-pane v-if="node?.h" name="latency" tab="耗时分布">
        <HistBars
          title="首字耗时（流式）"
          :summary="statLine(m.frt, 'ms', th.frt_slow_ms / 1000 + 's')"
          :counts="node.h.frt"
          :labels="frtLabels"
          :slow-from="slowIndex(th.frt_edges_ms, th.frt_slow_ms)"
        />
        <HistBars
          title="总耗时（流式）"
          :summary="statLine(m.uts, 's', th.stream_slow_sec + 's')"
          :counts="node.h.uts"
          :labels="utLabels"
          :slow-from="slowIndex(th.ut_edges_sec, th.stream_slow_sec)"
        />
        <HistBars
          title="总耗时（非流式）"
          :summary="statLine(m.utn, 's', th.non_stream_slow_sec + 's')"
          :counts="node.h.utn"
          :labels="utLabels"
          :slow-from="slowIndex(th.ut_edges_sec, th.non_stream_slow_sec)"
        />
        <div class="muted" style="font-size: 12px; margin-top: 8px">橙色 = 慢请求区间。P50/P90/P99 由直方图插值估算，误差不超过一个桶宽。</div>
      </n-tab-pane>

      <n-tab-pane v-if="node?.h" name="tokens" tab="输出 Token 分布">
        <div v-if="node.tok_excluded" class="muted">该模型在设置中被排除在 token 统计之外。</div>
        <HistBars
          v-else
          title="completion_tokens"
          :summary="`0 token ${pct(m.zero_rate)} · 小于 ${th.small_tok} ${pct(m.small_rate)} · 大于等于 ${th.small_tok} ${pct(m.large_rate)}`"
          :counts="node.h.tok"
          :labels="tokLabels"
          :slow-from="-1"
        />
      </n-tab-pane>

      <n-tab-pane v-if="node?.returned?.length" name="returned" tab="返回模型">
        <div class="muted" style="font-size: 12px; margin-bottom: 8px">
          上游实际返回的模型名（response_model.returned_model）。与上游模型名不一致可能意味着上游替换了模型。
        </div>
        <n-table size="small" :single-line="false">
          <thead>
            <tr><th>返回模型</th><th>次数</th><th>占比</th></tr>
          </thead>
          <tbody>
            <tr v-for="r in node.returned" :key="r.name">
              <td class="mono">
                {{ r.name }}
                <n-tag v-if="r.name !== expectedModel" type="error" size="tiny" style="margin-left: 6px">不一致</n-tag>
              </td>
              <td>{{ num(r.cnt) }}</td>
              <td>{{ share(r.cnt, returnedTotal) }}</td>
            </tr>
          </tbody>
        </n-table>
      </n-tab-pane>
    </n-tabs>
  </n-modal>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { NModal, NTabs, NTabPane, NTag, NSpin, NTable, NStatistic, NAlert } from 'naive-ui'
import HistBars from './HistBars.vue'
import { api } from '../api'
import { num, pct, ms, sec, tps } from '../format'
import { edgeLabels, tokLabels, slowIndex } from '../buckets'

const props = defineProps({
  show: Boolean,
  node: Object,
  tab: String,
  range: String,
  rangeLabel: String,
  thresholds: { type: Object, default: () => ({}) },
  privacy: Boolean,
  groupAlias: { type: Function, default: (g) => g },
  vendorAlias: { type: Function, default: (v) => v },
})
defineEmits(['update:show'])

const tabValue = ref('errors')
const errs = ref(null)
const loading = ref(false)
const th = computed(() => props.thresholds || {})
const m = computed(() => props.node?.m || {})
const frtLabels = computed(() => edgeLabels(th.value.frt_edges_ms || [], 's', 1000))
const utLabels = computed(() => edgeLabels(th.value.ut_edges_sec || [], 's'))
const flowLabels = computed(() => edgeLabels(th.value.flow_edges || [], ''))
// buckets entirely outside baseline ± deviation
const flowMarks = computed(() => {
  const ref = props.node?.speed_ref
  const edges = th.value.flow_edges || []
  if (!ref) return []
  const lo = ref.baseline - ref.deviation
  const hi = ref.baseline + ref.deviation
  return Array.from({ length: edges.length + 1 }, (_, i) => {
    const bLo = i === 0 ? 0 : edges[i - 1]
    const bHi = i < edges.length ? edges[i] : Infinity
    return bHi <= lo || bLo > hi
  })
})

const levelName = { group: '分组', vendor: '供应商', channel: '渠道', model: '模型', upstream: '上游模型' }
const chName = (n) => (props.privacy ? '渠道 #' + n.channel_id : n.name)
const title = computed(() => {
  const n = props.node
  if (!n) return ''
  if (n.level === 'group') return `${levelName.group}：${props.groupAlias(n.group)}`
  if (n.level === 'vendor') return `${levelName.vendor}：${props.vendorAlias(n.name)}`
  return `${levelName[n.level]}：${n.level === 'channel' && n.channel_id ? chName(n) : n.name}`
})
const path = computed(() => {
  const n = props.node
  if (!n) return ''
  const parts = [props.groupAlias(n.group)]
  if (n.vendor) parts.push(props.vendorAlias(n.vendor))
  if (n.filter?.nochannel) parts.push('（未进入渠道）')
  else if (n.channel_id && n.level !== 'group' && n.level !== 'vendor') parts.push('#' + n.channel_id)
  if (n.model) parts.push(n.model + (n.merged?.length > 1 ? `（合并：${n.merged.join('、')}）` : ''))
  if (n.upstream && n.upstream !== n.model) parts.push('上游 ' + n.upstream)
  return parts.join(' › ')
})
const expectedModel = computed(() => props.node?.upstream || props.node?.model)
const returnedTotal = computed(() => (props.node?.returned || []).reduce((a, r) => a + r.cnt, 0))

function share(n, total, raw = false) {
  if (raw) return total ? (n / total) * 100 + '%' : '0%'
  return total ? ((n / total) * 100).toFixed(1) + '%' : ''
}
const tail = (x) => [
  { key: 'serr', label: '流中断', n: x.stream_err || 0, color: '#f0a020' },
  { key: 'zero', label: '0 token（未中断）', n: x.bad_zero || 0, color: '#555' },
  { key: 'small', label: `小 token（未中断，< ${th.value.small_tok}）`, n: x.bad_small || 0, color: '#bbb' },
]
const outcomes = computed(() => {
  const x = m.value
  return [
    { key: 'succ', label: '成功', n: x.succ || 0, color: '#18a058' },
    { key: 'err', label: '渠道报错', n: x.err || 0, color: '#d03050' },
    ...tail(x),
  ]
})
const userOutcomes = computed(() => {
  const x = m.value
  return [
    { key: 'succ', label: '成功', n: x.succ || 0, color: '#18a058' },
    { key: 'err', label: '最终报错', n: x.u_err || 0, color: '#d03050' },
    ...tail(x),
  ]
})
const finalErrs = computed(() => {
  const user = new Set((th.value.user_error_status || []).map(String))
  return Object.entries(m.value.u_err_status || {})
    .map(([k, n]) => ({ k, n, user: user.has(k) }))
    .sort((a, b) => b.n - a.n)
})
// success rates: green at/above the target, never red
function succCls(v) {
  const t = th.value.highlight?.succ_rate
  if (!(t > 0) || v === undefined || v < 0) return ''
  return v >= t ? 'good' : ''
}
function tagType(k) {
  if (k === '429') return 'warning'
  if (k.startsWith('5')) return 'error'
  return 'default'
}
function statLine(s, unit, slowLabel) {
  if (!s || !s.cnt) return ''
  const f = unit === 'ms' ? ms : sec
  return `n=${num(s.cnt)} · 平均 ${f(s.avg)} · P50 ${f(s.p50)} · P90 ${f(s.p90)} · P99 ${f(s.p99)} · ≥${slowLabel} 占 ${pct(s.slow_rate)}`
}

async function load() {
  const n = props.node
  if (!n) return
  const f = n.filter || {}
  const params = {
    range: props.range,
    groups: (f.groups || []).join(','),
    vendor: f.vendor,
    channel: f.channel,
    nochannel: f.nochannel ? '1' : '',
    models: (f.models || []).join(','),
    upstream: f.upstream,
  }
  loading.value = true
  try {
    errs.value = await api('errors', { params })
  } catch (e) {
    errs.value = { relay: [], stream: [], relay_total: 0, stream_total: 0, error: e.message }
  } finally {
    loading.value = false
  }
}

watch(
  () => [props.show, props.node],
  ([show]) => {
    if (show) {
      tabValue.value = props.tab || 'errors'
      errs.value = null
      load()
    }
  },
)
</script>

<style scoped>
.outcome-bar { display: flex; height: 12px; border-radius: 3px; overflow: hidden; background: #eee; margin-bottom: 10px; max-width: 520px; }
.outcome-table { max-width: 520px; white-space: nowrap; }
.sec-title { font-weight: 600; margin-bottom: 4px; }
.sec-title .muted { font-weight: normal; font-size: 12px; }
.note { font-size: 12px; margin-bottom: 8px; line-height: 1.6; }
.swatch { display: inline-block; width: 10px; height: 10px; border-radius: 2px; margin-right: 6px; vertical-align: -1px; }
</style>
