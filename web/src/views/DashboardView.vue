<template>
  <div class="page">
    <n-card size="small" :style="{ marginBottom: isMobile ? '8px' : '12px' }">
      <div :style="{ display: 'flex', flexWrap: 'wrap', alignItems: 'center', gap: isMobile ? '8px' : '10px 12px' }">
        <template v-if="isMobile">
          <n-select v-model:value="range" size="small" :options="rangeOptions" style="width: 96px" @update:value="reload" />
          <n-radio-group v-model:value="mode" size="small" @update:value="onModeChange">
            <n-radio-button value="model">模型</n-radio-button>
            <n-radio-button value="channel">渠道</n-radio-button>
          </n-radio-group>
          <n-button size="small" :loading="loading" @click="reload">刷新</n-button>
          <n-button size="small" quaternary style="padding: 0 6px" @click="showFilters = !showFilters">{{ showFilters ? '收起' : '更多' }}</n-button>
        </template>
        <template v-else>
          <n-radio-group v-model:value="range" size="small" @update:value="reload">
            <n-radio-button v-for="r in ranges" :key="r.Name" :value="r.Name" :label="r.Label" />
          </n-radio-group>
          <n-radio-group v-model:value="mode" size="small" @update:value="onModeChange">
            <n-radio-button value="channel">按渠道展开</n-radio-button>
            <n-radio-button value="model">按模型展开</n-radio-button>
          </n-radio-group>
        </template>
        <template v-if="!isMobile || showFilters">
        <n-select
          v-model:value="groups"
          multiple
          clearable
          filterable
          size="small"
          :options="groupSelectOptions"
          placeholder="全部分组"
          :style="isMobile ? 'width: 100%' : 'min-width: 180px; max-width: 320px'"
          @update:value="reload"
        />
        <n-input v-model:value="search" size="small" clearable placeholder="搜索：只显示名称包含关键字的行" :style="isMobile ? 'width: 100%' : 'width: 240px'" />
        <n-select
          v-model:value="idle"
          size="small"
          :options="idleOptions"
          style="width: 190px"
          title="按优先级路由时，低优先级渠道可能整段时间都没有请求"
          @update:value="reload"
        />
        <n-checkbox v-model:checked="compare" @update:checked="reload">环比</n-checkbox>
        <n-checkbox v-model:checked="privacy" @update:checked="(v) => save('privacy', v)" title="渠道、分组、供应商名换成代号，并隐藏总费用、单次均费，方便截图分享">隐藏名称与费用</n-checkbox>
        <span style="display: inline-flex; align-items: center; gap: 6px; font-size: 13px">
          <n-switch v-model:value="auto" size="small" @update:value="setupAuto" />自动刷新
        </span>
        <n-button v-if="!isMobile" size="small" :loading="loading" @click="reload">刷新</n-button>
        <n-button size="small" quaternary @click="toggleAll">{{ allExpanded ? '全部收起' : '全部展开' }}</n-button>
        <n-popover trigger="click" placement="bottom-start" :show-arrow="false">
          <template #trigger>
            <n-button size="small" quaternary>列设置</n-button>
          </template>
          <div style="width: 250px">
            <div class="muted" style="font-size: 12px; margin-bottom: 6px">勾选显示的列，用箭头调整顺序（也可以直接拖动表头）</div>
            <div v-for="(k, i) in colOrder" :key="k" class="colset-row">
              <n-checkbox :checked="!colHidden.includes(k)" @update:checked="(v) => setHidden(k, !v)">{{ colTitle[k] }}</n-checkbox>
              <span style="flex: 1" />
              <n-button size="tiny" quaternary :disabled="i === 0" @click="moveCol(i, -1)">↑</n-button>
              <n-button size="tiny" quaternary :disabled="i === colOrder.length - 1" @click="moveCol(i, 1)">↓</n-button>
            </div>
            <n-space size="small" style="margin-top: 8px">
              <n-button size="tiny" @click="resetCols">恢复默认顺序</n-button>
              <n-button size="tiny" @click="resetWidths">重置列宽</n-button>
            </n-space>
          </div>
        </n-popover>
        </template>
        <div v-if="!isMobile" style="flex: 1" />
        <span class="muted" :style="{ fontSize: isMobile ? '11px' : '12px', width: isMobile ? '100%' : 'auto' }">
          数据截至 {{ ts(dataAsOf, false) }}（延迟 {{ lag }}s）
          <template v-if="tree && !isMobile"> · 统计 {{ ts(tree.range.from) }} – {{ ts(tree.range.to) }}</template>
          <template v-if="isMobile && backfill?.phase && backfill.phase !== 'done'"> · 历史回填中 {{ (backfill.progress * 100).toFixed(0) }}%</template>
        </span>
      </div>
      <n-alert v-if="!isMobile && backfill?.phase && backfill.phase !== 'done'" type="info" :show-icon="false" style="margin-top: 10px; font-size: 12px">
        历史数据回填中（{{ phaseText[backfill.phase] || backfill.phase }}）：已覆盖到 {{ ts(backfill.low_ts) }}，目标 {{ ts(backfill.target_ts) }}，进度
        {{ (backfill.progress * 100).toFixed(1) }}%。在此之前的时间段统计可能不完整。
      </n-alert>
      <n-alert v-if="error" type="error" style="margin-top: 10px">{{ error }}</n-alert>
    </n-card>

    <div v-if="isMobile && overall" class="m-summary">
      <span class="muted" title="用户视角：每个请求按重试后的最终结果计一次">整体成功率</span>
      <b :class="succClass(overall.rate)" style="font-size: 22px">{{ pct(overall.rate) }}</b>
      <span v-if="overall.delta" :class="'delta ' + overall.delta.cls">{{ overall.delta.text }}</span>
      <span class="muted" style="margin-left: auto; font-size: 12px">请求 {{ num(overall.req) }}</span>
    </div>

    <div v-if="searching" class="muted" style="font-size: 12px; margin: -4px 0 6px">
      搜索「{{ search.trim() }}」：{{ rows.length }} 行匹配（每行可继续展开）
    </div>
    <n-data-table
      size="small"
      :columns="columns"
      :data="rows"
      :row-key="(r) => r.key"
      :expanded-row-keys="expanded"
      :loading="loading && !tree"
      :scroll-x="scrollX"
      table-layout="fixed"
      :indent="treeIndent"
      :max-height="1e6"
      :row-class-name="rowClass"
      :row-props="rowProps"
      :bordered="false"
      :single-line="false"
      @update:expanded-row-keys="(k) => (expanded = k)"
      @update:sorter="onSort"
      @unstable-column-resize="onResize"
    />
    <!-- legend: one metric per line, grouped -->
    <div class="legend">
      <div v-for="sec in legend" :key="sec.title" class="legend-sec">
        <div class="legend-title">{{ sec.title }}</div>
        <div class="legend-grid">
          <template v-for="it in sec.items" :key="it.k">
            <div class="legend-k" :class="it.cls">{{ it.k }}</div>
            <div class="legend-v">{{ it.v }}</div>
          </template>
        </div>
      </div>
    </div>

    <NodeDetail
      v-model:show="detail.show"
      :node="detail.node"
      :tab="detail.tab"
      :range="range"
      :range-label="tree?.range?.label"
      :thresholds="th"
      :privacy="privacy"
      :group-alias="groupAlias"
      :vendor-alias="vendorAlias"
    />
  </div>
</template>

<script setup>
import { computed, h, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import {
  NCard, NRadioGroup, NRadioButton, NSelect, NCheckbox, NInput, NSwitch, NButton, NAlert, NDataTable, NTag, NTooltip, NPopover, NSpace,
} from 'naive-ui'
import { api } from '../api'
import { pct, num, usd, usd4, ms, sec, ts, tps, delta, deltaPP, statusText } from '../format'
import NodeDetail from '../components/NodeDetail.vue'

const ls = (k, d) => {
  try {
    const v = localStorage.getItem('nac.' + k)
    return v === null ? d : JSON.parse(v)
  } catch {
    return d
  }
}
const save = (k, v) => localStorage.setItem('nac.' + k, JSON.stringify(v))

const ranges = ref([
  { Name: '15m', Label: '15 分钟' }, { Name: '1h', Label: '1 小时' }, { Name: '4h', Label: '4 小时' },
  { Name: '12h', Label: '12 小时' }, { Name: '24h', Label: '24 小时' }, { Name: 'today', Label: '今天' },
  { Name: 'yesterday', Label: '昨天' }, { Name: '7d', Label: '最近 7 天' },
])
const MOBILE_MAX = 768
const winW = ref(window.innerWidth)
const isMobile = ref(winW.value < MOBILE_MAX)
const onWinResize = () => {
  winW.value = window.innerWidth
  isMobile.value = winW.value < MOBILE_MAX
}
const showFilters = ref(false)
// phones default to the by-model view and remember their own choice
const modeKey = () => (isMobile.value ? 'mobile.mode' : 'mode')
const range = ref(ls('range', '1h'))
const mode = ref(ls(modeKey(), isMobile.value ? 'model' : 'channel'))
const rangeOptions = computed(() => ranges.value.map((r) => ({ label: r.Label, value: r.Name })))
const idle = ref(ls('idle', 'enabled'))
const idleOptions = [
  { label: '无请求渠道：不显示', value: 'none' },
  { label: '无请求渠道：显示启用的', value: 'enabled' },
  { label: '无请求渠道：全部（含禁用）', value: 'all' },
]
const groups = ref(ls('groups', []))
const compare = ref(ls('compare', true))
const privacy = ref(ls('privacy', false))
const auto = ref(ls('auto', false))
const search = ref('')
const groupOptions = ref([])
const vendorNames = ref([]) // vendor rule order, for stable aliases
const balances = ref({}) // vendor name -> [balance results]
const keyByChannel = ref({}) // channel id -> { key result, currency } of the API key it uses

const tree = ref(null)
const dataAsOf = ref(0)
const lag = ref(0)
const backfill = ref(null)
const loading = ref(false)
const error = ref('')
const expanded = ref(ls('expanded.' + mode.value, []))
const selectedKey = ref(null)
const sorter = ref(null)
const detail = reactive({ show: false, node: null, tab: 'errors' })
const phaseText = { phase1: '第一阶段', phase2: '第二阶段 · 低峰时段运行', waiting_offpeak: '等待低峰时段' }

const th = computed(() => tree.value?.thresholds || {})
const hl = computed(() => th.value.highlight || {})

// legend under the table: one metric per line
const legend = computed(() => {
  const t = th.value
  const H = hl.value
  const p = (v) => pct(v, 0)
  const small = t.small_tok
  const userErr = (t.user_error_status || []).join(' / ') || '无'
  const metrics = {
    title: '指标',
    items: [
      { k: '成功', v: `未报错、流未中断，且输出 ≥ ${small} token` },
      { k: '用户成功率', v: `每个用户请求按重试后的最终结果计一次；用户错误（${userErr}）和用户取消不计入。只在分组行和按模型展开的模型行显示` },
      { k: '渠道成功率', v: '每次渠道尝试各算一次，反映渠道本身的质量；点击成功率看构成' },
      { k: '报错 / 流中断', v: '报错率 = 渠道报错 ÷（成功 + 渠道报错），按渠道尝试计算；流中断 = 流式输出异常结束 ÷ 成功的流式请求' },
      { k: '0 / 小 / 大 token', v: `成功请求的输出：0 token、1 ~ ${small - 1}、≥ ${small}，三者合计 100%` },
      { k: '流速', v: '输出 token ÷ 总耗时，每个请求单独算后取平均（与 new-api 日志页的 t/s 一致）' },
      { k: '首字耗时', v: `P50 / P90；慢 = 首字 ≥ ${(t.frt_slow_ms || 0) / 1000}s` },
      { k: '总耗时', v: `P90，流式 / 非流式；慢 = 流式 ≥ ${t.stream_slow_sec}s、非流式 ≥ ${t.non_stream_slow_sec}s` },
    ],
  }
  const colors = {
    title: '颜色',
    items: [
      { k: '红色', cls: 'bad', v: `报错率 > ${p(H.err_rate)}、流中断 > ${p(H.stream_err_rate)}、小 token > ${p(H.small_rate)}、0 token > ${p(H.zero_rate)}、慢请求 > ${p(H.slow_rate)}，或流速偏离基准` },
      { k: '绿色', cls: 'good', v: `成功率 ≥ ${p(H.succ_rate)}（成功率不标红）、报错率 / 流中断不超过阈值、大 token ≥ ${p(H.large_good)}` },
    ],
  }
  const usage = isMobile.value
    ? {
        title: '使用',
        items: [
          { k: '查看', v: '左侧名称固定，右侧左右滑动看更多数据；点击成功率看构成' },
          { k: '排序', v: '模型按总费用从高到低，渠道按优先级（ID 旁的 P）从高到低' },
          { k: '更多', v: '选分组、搜索、隐藏列或调整列顺序' },
        ],
      }
    : {
        title: '排序与操作',
        items: [
          { k: '默认排序', v: '分组、供应商按总费用从高到低；按模型展开时模型按总费用从高到低；渠道按优先级（ID 旁的 P）从高到低。点击列名改按该列排序' },
          { k: '列', v: '鼠标悬停在列名上看说明和计算方法；拖动表头调整列宽和顺序；「列设置」可隐藏列' },
          { k: '详情', v: '点击行高亮；点击带虚线的数值看报错、构成、分布等详情' },
        ],
      }
  return [metrics, colors, usage]
})

async function loadMeta() {
  try {
    const m = await api('meta')
    if (m.ranges?.length) ranges.value = m.ranges
    groupOptions.value = (m.groups || []).map((g) => ({ label: g || '（空分组）', value: g }))
    vendorNames.value = m.vendors || []
  } catch {
    /* ignore */
  }
}

let firstLoad = !localStorage.getItem('nac.expanded.' + mode.value)
async function loadBalances() {
  try {
    const d = await api('vendors/balances')
    const m = {}
    const kc = {}
    for (const r of d.items || []) {
      ;(m[r.vendor] ||= []).push(r)
      for (const k of r.keys || []) for (const ch of k.channels || []) kc[ch] ||= { ...k, currency: r.currency }
    }
    balances.value = m
    keyByChannel.value = kc
  } catch {
    /* ignore */
  }
}
async function reload() {
  loadBalances()
  save('range', range.value)
  save('groups', groups.value)
  save('compare', compare.value)
  save(modeKey(), mode.value)
  save('idle', idle.value)
  loading.value = true
  error.value = ''
  try {
    const d = await api('tree', {
      params: { range: range.value, groups: groups.value.join(','), compare: compare.value ? '1' : '', mode: mode.value, idle: idle.value },
    })
    tree.value = d.tree
    dataAsOf.value = d.data_as_of
    lag.value = d.lag_sec
    backfill.value = d.backfill
    if (firstLoad) {
      expanded.value = (d.tree.groups || []).map((g) => g.key)
      firstLoad = false
    }
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
function onModeChange() {
  expanded.value = ls('expanded.' + mode.value, [])
  firstLoad = expanded.value.length === 0
  reload()
}

// ---------- display helpers ----------
// Stable aliases for group names in privacy mode: sorted by name, "分组 1", "分组 2" …
const groupAliasMap = computed(() => {
  const names = new Set(groupOptions.value.map((o) => o.value))
  for (const g of tree.value?.groups || []) names.add(g.group)
  const m = {}
  ;[...names].sort().forEach((g, i) => (m[g] = '分组 ' + (i + 1)))
  return m
})
function groupAlias(g) {
  return privacy.value ? groupAliasMap.value[g] || '分组 ?' : g || '（空分组）'
}
// Vendor aliases follow the order of the vendor rules: "供应商 A", "供应商 B" …
const specialVendors = new Set(['未归类', '（未进入渠道）'])
const vendorAliasMap = computed(() => {
  const names = [...vendorNames.value]
  const extra = new Set()
  const walk = (ns) => {
    for (const n of ns || []) {
      if (n.vendor && !names.includes(n.vendor) && !specialVendors.has(n.vendor)) extra.add(n.vendor)
      walk(n.children)
    }
  }
  walk(tree.value?.groups)
  names.push(...[...extra].sort())
  const m = {}
  names.forEach((v, i) => (m[v] = '供应商 ' + (i < 26 ? String.fromCharCode(65 + i) : i + 1)))
  return m
})
function vendorAlias(v) {
  if (!privacy.value || !v || specialVendors.has(v)) return v
  return vendorAliasMap.value[v] || '供应商 ?'
}
const groupSelectOptions = computed(() =>
  groupOptions.value.map((o) => ({ value: o.value, label: privacy.value ? groupAlias(o.value) : o.label })),
)
function displayName(n) {
  if (privacy.value && n.level === 'channel' && n.channel_id) return '渠道 #' + n.channel_id
  if (privacy.value && n.level === 'group') return groupAlias(n.group)
  if (privacy.value && n.level === 'vendor') return vendorAlias(n.name)
  return n.name
}

// overall success of the listed groups (mobile summary)
const overall = computed(() => {
  const gs = tree.value?.groups || []
  if (!gs.length) return null
  let succ = 0, base = 0, req = 0, psucc = 0, pbase = 0
  for (const g of gs) {
    succ += g.m.succ || 0
    base += g.m.u_base || 0
    req += g.m.u_req || 0
    psucc += g.p?.succ || 0
    pbase += g.p?.u_base || 0
  }
  const rate = base ? succ / base : -1
  return { rate, delta: pbase ? deltaPP(rate, psucc / pbase, true) : null, req }
})

// ---------- sorting & search ----------
const sortValue = {
  req: (n) => n.m.req, succ: (n) => n.m.succ_rate, usucc: (n) => (n.uv ? n.m.u_succ_rate : n.m.succ_rate),
  msucc: (n) => (n.uv ? n.m.u_succ_rate : n.m.succ_rate), cost: (n) => n.m.cost, avg: (n) => n.m.avg_cost,
  errs: (n) => n.m.err_rate, tok: (n) => (n.tok_excluded ? -1 : n.m.zero_rate + n.m.small_rate),
  frt: (n) => n.m.frt.p90, ut: (n) => n.m.uts.p90 || n.m.utn.p90, flow: (n) => n.m.flow_stream,
}
function onSort(s) {
  sorter.value = s && s.order ? s : null
}
function sortTree(nodes) {
  if (!nodes) return nodes
  let out = nodes.map((n) => (n.children ? { ...n, children: sortTree(n.children) } : n))
  if (sorter.value) {
    const f = sortValue[sorter.value.columnKey]
    const dir = sorter.value.order === 'ascend' ? 1 : -1
    if (f) out = [...out].sort((a, b) => (f(a) - f(b)) * dir)
  }
  return out
}
// Search shows ONLY the rows whose name contains the keyword (at any level),
// each with its path; matched rows keep their children so they can be expanded.
function flatSearch(nodes, q, path = [], out = []) {
  for (const n of nodes || []) {
    const name = displayName(n)
    const hay = (name + (n.channel_id ? ' #' + n.channel_id : '') + (n.upstream ? ' ' + n.upstream : '') + ' ' + (n.merged || []).join(' ')).toLowerCase()
    if (hay.includes(q)) out.push({ ...n, _path: path.join(' › ') })
    flatSearch(n.children, q, [...path, name], out)
  }
  return out
}
const searching = computed(() => search.value.trim() !== '')
const rows = computed(() => {
  const d = tree.value?.groups || []
  const q = search.value.trim().toLowerCase()
  return sortTree(q ? flatSearch(d, q) : d)
})
function allKeys(nodes, acc = []) {
  for (const n of nodes || []) {
    if (n.children) {
      acc.push(n.key)
      allKeys(n.children, acc)
    }
  }
  return acc
}
const allExpanded = computed(() => {
  const keys = allKeys(rows.value)
  return keys.length > 0 && keys.every((k) => expanded.value.includes(k))
})
function toggleAll() {
  expanded.value = allExpanded.value ? [] : allKeys(rows.value)
}

// ---------- row selection ----------
function rowClass(r) {
  return 'row-' + r.level + (r.key === selectedKey.value ? ' row-selected' : '')
}
function rowProps(r) {
  return { onClick: () => (selectedKey.value = r.key) }
}

// ---------- column widths (draggable, remembered) ----------
const defaultWidths = {
  name: 340, req: 100, cost: 118, avg: 100, usucc: 155, succ: 110, errs: 150, tok: 210,
  flow: 105, frt: 140, ut: 150,
}
const widths = reactive({ ...ls('colw', {}) })
const w = (k) => widths[k] ?? defaultWidths[k]
let saveTimer
function onResize(_resized, limited, column) {
  widths[column.key] = Math.round(limited)
  clearTimeout(saveTimer)
  saveTimer = setTimeout(() => save('colw', { ...widths }), 300)
}
function resetWidths() {
  for (const k of Object.keys(widths)) delete widths[k]
  save('colw', {})
  location.reload()
}

// ---------- column order & visibility (remembered) ----------
const defaultOrder = ['req', 'cost', 'avg', 'usucc', 'succ', 'errs', 'tok', 'flow', 'frt', 'ut']
const colTitle = {
  req: '请求', cost: '总费用', avg: '单次均费', usucc: '用户成功率', succ: '渠道成功率', errs: '报错 / 流中断',
  tok: '0 / 小 / 大 token', flow: '流速 t/s', frt: '首字耗时 P50/P90', ut: '总耗时 P90 流/非流',
}
// hover help of every column: what it shows and how it is computed
function colHelp(k) {
  const t = th.value
  const H = hl.value
  const p = (v) => pct(v, 0)
  const small = t.small_tok
  const userErr = (t.user_error_status || []).join('、') || '（未设置）'
  return {
    name: [
      mode.value === 'model' ? '分组 → 模型 → 渠道 → 上游模型。' : '分组 → 供应商 → 渠道 → 模型 → 上游模型。',
      '默认排序：分组、供应商按总费用从高到低；按模型展开时模型按总费用从高到低；渠道按优先级（ID 旁的 P）从高到低。点击其他列名可改按该列排序。',
      '「无请求」= 所选时间段内没有请求的渠道。',
      '供应商行和渠道名后面的「余额 / 令牌」来自 设置 → 供应商账户。',
    ],
    req: [
      '请求：所选时间段内的渠道尝试次数 = 成功 + 渠道报错；被重试的请求，每次尝试各算一次。',
      '下方「未报错」= 成功返回的次数；箭头为与上一个同长度时间段相比的变化。',
    ],
    cost: ['总费用：成功请求的 quota 之和减去退款，按 QuotaPerUnit 换算成美元。'],
    avg: ['单次均费：成功请求的 quota 之和 ÷ 费用大于 0 的请求数（免费请求不计入），换算成美元。'],
    usucc: [
      '用户成功率（用户视角）：每个用户请求只按重试后的最终结果计一次，被 new-api 重试掉的报错用户看不到，不算失败。',
      `成功 = 未报错、流未中断且输出 ≥ ${small} token；成功率 = 成功 ÷（用户请求 − 用户错误 − 用户取消）。`,
      `用户错误 = 最终状态码为 ${userErr} 的请求；用户取消 = 客户端主动断开。两者单独列出，不计入成功率。`,
      '只在分组行和按模型展开的模型行显示（一个请求的多次重试可能分布在不同渠道）。下方「救回」= 重试后才成功的请求数。',
      `≥ ${p(H.succ_rate)} 标绿，不标红。点击看构成。`,
    ],
    succ: [
      '渠道成功率（渠道视角）：每次渠道尝试各算一次，成功 ÷（全部尝试 − 用户取消），反映渠道本身的质量。',
      `依次判断：渠道报错 → 流中断（不论已输出多少）→ 0 token → 小 token（< ${small}）→ 其余为成功。`,
      `≥ ${p(H.succ_rate)} 标绿，不标红。点击看构成。`,
    ],
    errs: [
      '报错率 = 渠道报错 ÷（成功 + 渠道报错），按渠道尝试计算：被重试救回的请求，在失败的那个渠道上也算一次报错。',
      '流中断 = 流式输出异常结束的请求 ÷ 成功的流式请求（客户端主动断开不算）。',
      `报错率超过 ${p(H.err_rate)}、流中断超过 ${p(H.stream_err_rate)} 标红，不超过标绿。下方为次数；点击报错率看报错 Top5，点击流中断看中断原因。`,
    ],
    tok: [
      `输出 token 分布（只看成功的请求）：0 token = 输出为 0；小 token = 输出 1 ~ ${small - 1}；大 token = 输出 ≥ ${small}；三者合计 100%。`,
      `0 token 超过 ${p(H.zero_rate)}、小 token 超过 ${p(H.small_rate)} 标红；大 token ≥ ${p(H.large_good)} 标绿。`,
      '不统计 token 的模型（embedding、图片等，见 设置 → 指标阈值）显示「—」。下方为次数；点击看分布。',
    ],
    flow: [
      '流速：每个请求的输出 token ÷ 总耗时，再取平均（与 new-api 日志页的 t/s 一致，包含首字等待）。',
      '上面是流式，下面是非流式；超出该模型的流速基准范围时标红（↓ 偏慢、↑ 偏快）。点击看分布。',
    ],
    frt: [
      '首字耗时：流式请求从发出到收到第一个字的时间。P50 = 一半请求不超过这个值（典型体验）；P90 = 90% 的请求不超过这个值（最慢的 10% 超过它）。',
      '由直方图估算，误差不超过一个区间；最后一个区间没有上限，显示 120s 表示 ≥ 120 秒。',
      `下方「慢」= 首字 ≥ ${(t.frt_slow_ms || 0) / 1000}s 的请求占比，超过 ${p(H.slow_rate)} 标红；n = 样本数。点击看分布。`,
    ],
    ut: [
      '总耗时 P90（流式 / 非流式）：请求的完整耗时（new-api 的 use_time），90% 的请求不超过这个值。',
      `下方「慢」= 流式 ≥ ${t.stream_slow_sec}s、非流式 ≥ ${t.non_stream_slow_sec}s 的请求占比，超过 ${p(H.slow_rate)} 标红。点击看分布。`,
    ],
  }[k]
}
// a header with its help text on hover
function helpTitle(k, label, attrs = {}, draggable = false) {
  return h(
    NTooltip,
    { placement: 'bottom', delay: 250, style: { maxWidth: '360px' } },
    {
      trigger: () => h('span', attrs, label),
      default: () =>
        h('div', { style: 'font-size:12px;line-height:1.6' }, [
          ...(colHelp(k) || []).map((l) => h('div', { style: 'margin-bottom:3px' }, l)),
          draggable ? h('div', { style: 'opacity:.6;margin-top:4px' }, '拖动列名可以调整列的顺序') : null,
        ]),
    },
  )
}
function normOrder(o) {
  const out = (Array.isArray(o) ? o : []).filter((k, i, a) => defaultOrder.includes(k) && a.indexOf(k) === i)
  for (const k of defaultOrder) if (!out.includes(k)) out.splice(Math.min(defaultOrder.indexOf(k), out.length), 0, k)
  return out
}
const colOrder = ref(normOrder(ls('colorder', defaultOrder)))
const colHidden = ref((ls('colhidden', []) || []).filter((k) => defaultOrder.includes(k)))
watch(colOrder, (v) => save('colorder', v), { deep: true })
watch(colHidden, (v) => save('colhidden', v), { deep: true })
function moveCol(i, d) {
  const o = [...colOrder.value]
  ;[o[i], o[i + d]] = [o[i + d], o[i]]
  colOrder.value = o
}
function setHidden(k, hidden) {
  colHidden.value = hidden ? [...colHidden.value, k] : colHidden.value.filter((x) => x !== k)
}
function resetCols() {
  colOrder.value = [...defaultOrder]
  colHidden.value = []
}
// drag a header onto another one to move the column there
let dragKey = null
function dragTitle(key) {
  return () =>
    helpTitle(
      key,
      colTitle[key],
      {
        draggable: true,
        class: 'col-drag',
        onDragstart: (e) => {
          dragKey = key
          e.dataTransfer.effectAllowed = 'move'
          e.dataTransfer.setData('text/plain', key)
        },
        onDragover: (e) => e.preventDefault(),
        onDrop: (e) => {
          e.preventDefault()
          e.stopPropagation()
          if (!dragKey || dragKey === key) return
          const o = colOrder.value.filter((k) => k !== dragKey)
          const at = o.indexOf(key)
          const from = colOrder.value.indexOf(dragKey)
          o.splice(from < colOrder.value.indexOf(key) ? at + 1 : at, 0, dragKey)
          colOrder.value = o
          dragKey = null
        },
        onDragend: () => (dragKey = null),
      },
      true,
    )
}

// ---------- cells ----------
function open(node, tab) {
  detail.node = node
  detail.tab = tab
  detail.show = true
}
const stop = (fn) => (e) => {
  e.stopPropagation()
  fn()
}
function deltaSpan(d) {
  return d ? h('span', { class: 'delta ' + d.cls }, d.text) : null
}
// success rates: at/above the target green, never red; a rise is good
function succClass(v) {
  const t = hl.value.succ_rate
  if (!(t > 0) || v === undefined || v === null || v < 0) return ''
  return v >= t ? 'good' : ''
}
// channel view: every attempt counted once
function succCell(row, mobileLabel = false) {
  const m = row.m
  const main = h('span', { class: succClass(m.succ_rate) + ' clickable', onClick: stop(() => open(row, 'outcome')) }, pct(m.succ_rate))
  const children = [main]
  if (row.p) children.push(deltaSpan(deltaPP(m.succ_rate, row.p.succ_rate, true)))
  children.push(h('div', { class: 'sub' }, mobileLabel ? `渠道 · ${num(m.req)} 次` : '×' + num(m.succ)))
  return h('div', { class: 'cell2' }, children)
}
// user view: every user request counted once, by its final attempt
const noUserView = '用户成功率只在分组行和按模型展开的模型行显示：一个请求的多次重试可能分布在不同渠道'
function usuccCell(row) {
  if (!row.uv) return h('span', { class: 'muted', title: noUserView }, '—')
  const m = row.m
  const main = h('span', { class: succClass(m.u_succ_rate) + ' clickable', style: 'font-weight:600', onClick: stop(() => open(row, 'outcome')) }, pct(m.u_succ_rate))
  const children = [main]
  if (row.p) children.push(deltaSpan(deltaPP(m.u_succ_rate, row.p.u_succ_rate, true)))
  let sub = num(m.u_req) + ' 次'
  if (!isMobile.value && m.rescued) sub += ' · 救回 ' + num(m.rescued)
  children.push(h('div', { class: 'sub', title: '用户请求数' + (m.rescued ? '；救回 = 重试后才成功的请求' : '') }, sub))
  return h('div', { class: 'cell2' }, children)
}
// error rate and stream interruptions in one cell; each part opens its breakdown
function errsCell(row) {
  const m = row.m
  const part = (v, thr, tab) => {
    const has = v !== undefined && v !== null && v >= 0
    const cls = has && thr > 0 ? (v > thr ? 'bad' : 'good') : ''
    return h('span', { class: cls + (has ? ' clickable' : ''), onClick: has ? stop(() => open(row, tab)) : undefined }, pct(v))
  }
  const main = [part(m.err_rate, hl.value.err_rate, 'errors'), h('span', { class: 'muted' }, ' / '), part(m.stream_err_rate, hl.value.stream_err_rate, 'stream')]
  if (row.p) main.push(deltaSpan(deltaPP(m.err_rate, row.p.err_rate)))
  const children = [h('span', null, main)]
  if (m.err || m.stream_err) children.push(h('div', { class: 'sub' }, `×${num(m.err)} / ×${num(m.stream_err)}`))
  return h('div', { class: 'cell2' }, children)
}
// 0 / small / large token shares in one cell; click for the distribution
function tokAllCell(row) {
  if (row.tok_excluded) return h('span', { class: 'muted', title: '该模型不统计 token' }, '—')
  const m = row.m
  if (!m.tok_n) return h('span', { class: 'muted' }, '—')
  const H = hl.value
  const over = (v, t) => t > 0 && v > t
  const sep = () => h('span', { class: 'muted' }, ' / ')
  const main = h('span', { class: 'clickable', onClick: stop(() => open(row, 'tokens')) }, [
    h('span', { class: over(m.zero_rate, H.zero_rate) ? 'bad' : '' }, pct(m.zero_rate)),
    sep(),
    h('span', { class: over(m.small_rate, H.small_rate) ? 'bad' : '' }, pct(m.small_rate)),
    sep(),
    h('span', { class: H.large_good > 0 && m.large_rate >= H.large_good ? 'good' : '' }, pct(m.large_rate)),
  ])
  return h('div', { class: 'cell2' }, [main, h('div', { class: 'sub' }, `×${num(m.zero)} / ×${num(m.small)} / ×${num(m.large)}`)])
}
const slowSpan = (rate) => h('span', { class: hl.value.slow_rate > 0 && rate > hl.value.slow_rate ? 'bad' : '' }, pct(rate, 0))
// first-token time (streaming only)
function frtCell(row) {
  const f = row.m.frt
  if (!f.cnt) return h('span', { class: 'muted' }, '—')
  return h('div', { class: 'cell2', title: `P50 ${ms(f.p50)}（典型）· P90 ${ms(f.p90)} · 平均 ${ms(f.avg)} · n=${num(f.cnt)}` }, [
    h('span', { class: 'clickable', onClick: stop(() => open(row, 'latency')) }, `${ms(f.p50)} / ${ms(f.p90)}`),
    h('div', { class: 'sub' }, ['慢 ', slowSpan(f.slow_rate), ' · n=' + num(f.cnt)]),
  ])
}
// total time: streaming / non-streaming
function utCell(row) {
  const { uts, utn } = row.m
  if (!uts.cnt && !utn.cnt) return h('span', { class: 'muted' }, '—')
  return h('div', { class: 'cell2', title: `流式 n=${num(uts.cnt)} · 非流式 n=${num(utn.cnt)}` }, [
    h('span', { class: 'clickable', onClick: stop(() => open(row, 'latency')) }, `${sec(uts.p90)} / ${sec(utn.p90)}`),
    h('div', { class: 'sub' }, ['慢 ', slowSpan(uts.slow_rate), ' / ', slowSpan(utn.slow_rate)]),
  ])
}
function flowCell(row) {
  const m = row.m
  if (m.flow_stream < 0 && m.flow_nonstream < 0) return h('span', { class: 'muted' }, '—')
  const flag = row.speed_flag
  const main = h(
    'span',
    { class: 'clickable' + (flag ? ' bad' : ''), onClick: stop(() => open(row, 'flow')) },
    (m.flow_stream >= 0 ? tps(m.flow_stream) : '—') + (flag === 'slow' ? ' ↓' : flag === 'fast' ? ' ↑' : ''),
  )
  const ref = row.speed_ref
  const tip = ref
    ? `基准 ${ref.baseline} ± ${ref.deviation} t/s（规则 ${ref.pattern}）` +
      (flag ? `\n当前 ${tps(m.flow_stream)} t/s，${flag === 'slow' ? '明显偏慢' : '明显偏快'}，可能不是原版模型` : '') +
      (m.flow_stream_n < (th.value.speed_min_samples || 0) ? `\n样本不足 ${th.value.speed_min_samples}，暂不判断` : '')
    : ''
  return h('div', { class: 'cell2', title: tip || undefined }, [main, h('div', { class: 'sub' }, '非流 ' + tps(m.flow_nonstream))])
}
function nameCell(row) {
  const parts = []
  if (row._path) parts.push(h('div', { class: 'muted', style: 'font-size:11px;line-height:1.2' }, row._path))
  const isChannel = row.level === 'channel' && row.channel_id
  const expect = row.upstream || row.model
  const mismatch = row.returned?.some((r) => r.name !== expect)
    ? h(NTag, { size: 'tiny', type: 'error', style: 'margin-right:6px;cursor:pointer', onClick: stop(() => open(row, 'returned')) }, () => '返回模型不一致')
    : null
  const idleTag = row.idle
    ? h(NTag, { size: 'tiny', bordered: false, style: 'margin-right:6px', title: '所选时间段内没有请求（按优先级路由时低优先级渠道常见）' }, () => '无请求')
    : null
  const upstream = (cls = '') =>
    h('span', { class: 'muted ' + cls, style: 'margin-left:4px;font-size:12px', title: '上游模型（模型映射）' }, '→ ' + row.upstream)

  if (isChannel) {
    // two lines: the channel name, then id / priority / status / vendor / balance
    const disabled = row.deleted || (row.status && row.status !== 1)
    parts.push(h('span', { class: 'name-line lvl-channel' + (disabled || row.idle ? ' ch-disabled' : '') }, displayName(row)))
    const bal = privacy.value ? null : channelBalanceInfo(row)
    const prio = h('span', { class: privacy.value ? 'ch-prio solo' : 'ch-prio' }, 'P' + row.priority)
    const idPrio = h('span', { class: 'ch-id', title: (privacy.value ? '' : `渠道 #${row.channel_id}，`) + `优先级 ${row.priority}` }, privacy.value ? [prio] : ['#' + row.channel_id, prio])
    const status = row.deleted ? { text: '已删除', type: 'default' }
      : row.status && row.status !== 1 ? { text: statusText[row.status] || String(row.status), type: row.status === 3 ? 'error' : 'warning', title: row.status_reason } : null
    const vendor = mode.value === 'model' && row.vendor ? vendorAlias(row.vendor) : ''
    const meta = [idPrio]
    // the whole second line on hover (it may be cut with …)
    const metaTitle = [
      (privacy.value ? '' : `#${row.channel_id} `) + `优先级 ${row.priority}`,
      status?.text, bal?.text, row.idle ? '无请求' : '', mismatch ? '返回模型不一致' : '', vendor,
      mode.value === 'model' && row.upstream ? '上游 ' + row.upstream : '',
    ].filter(Boolean).join(' · ')
    if (isMobile.value) {
      // phones: one line of text, most important first, cut with … at the end
      const items = []
      const txt = (text, cls, title) => h('span', { class: cls, title }, text)
      if (status) items.push(txt(status.text, 'meta-' + status.type, status.title))
      if (bal) items.push(txt(bal.text, 'meta-' + bal.type, bal.title))
      if (mismatch) items.push(h('span', { class: 'meta-error clickable', onClick: stop(() => open(row, 'returned')) }, '返回模型不一致'))
      if (row.idle) items.push(txt('无请求', 'muted'))
      if (vendor) items.push(txt(vendor, 'muted'))
      if (mode.value === 'model' && row.upstream) items.push(txt('→ ' + row.upstream, 'muted'))
      items.forEach((it, i) => meta.push(h('span', { class: 'muted' }, i ? ' · ' : ' '), it))
      parts.push(h('span', { class: 'name-meta', title: metaTitle }, meta))
    } else {
      if (status) {
        const tag = h(NTag, { size: 'tiny', type: status.type, style: 'margin-right:6px' }, () => status.text)
        meta.push(status.title ? h(NTooltip, null, { trigger: () => tag, default: () => status.title }) : tag)
      }
      if (bal) meta.push(infoTag(bal, 'margin-right:6px'))
      // the rest as text: if the line is too long, it is cut cleanly with …
      const rest = []
      if (row.idle) rest.push(h('span', { class: 'muted' }, '无请求'))
      if (mismatch) rest.push(h('span', { class: 'meta-error clickable', onClick: stop(() => open(row, 'returned')) }, '返回模型不一致'))
      if (vendor) rest.push(h('span', { class: 'muted' }, vendor))
      if (mode.value === 'model' && row.upstream) rest.push(h('span', { class: 'muted' }, '→ ' + row.upstream))
      rest.forEach((it, i) => meta.push(i ? h('span', { class: 'muted' }, ' · ') : null, it))
      parts.push(h('span', { class: 'name-meta', title: metaTitle }, meta))
    }
  } else {
    const line = []
    if (row.level === 'upstream') line.push(h('span', { class: 'muted' }, '上游 '))
    if (idleTag) line.push(idleTag)
    line.push(h('span', { class: 'lvl-' + row.level }, displayName(row)))
    if (row.level === 'model' && row.merged?.length > 1) {
      line.push(
        h(NTag, { size: 'tiny', bordered: false, type: 'info', style: 'margin-left:6px', title: '已合并：' + row.merged.join('、') }, () => `合并 ${row.merged.length} 个`),
      )
    }
    if (mismatch) line.push(h('span', { style: 'margin-left:6px' }, [mismatch]))
    if (!privacy.value && row.level === 'vendor') {
      const bal = infoTag(balanceInfo(row.name))
      if (bal) line.push(bal)
    }
    if (row.level === 'model' && row.upstream) line.push(upstream())
    parts.push(h('span', { class: 'name-line' }, line))
  }
  // keep the content next to the tree indentation: subtract the
  // indentation (16px per level + expand arrow) from the available width
  const indent = depthOf(row) * treeIndent.value + 30
  const full = (row._path ? row._path + ' › ' : '') + (isChannel && !privacy.value ? `#${row.channel_id} P${row.priority} ` : '') + displayName(row)
  return h('span', { class: 'name-cell', style: `max-width: calc(100% - ${indent}px)`, title: full }, parts)
}

// remaining balance of a vendor (from 设置 → 供应商账户)
const money = (v, c) => (c === 'CNY' ? '¥' : '$') + (Math.abs(v) >= 1000 ? Math.round(v).toLocaleString('en-US') : v.toFixed(2))
function balanceInfo(vendor, note = '') {
  const rs = (balances.value[vendor] || []).filter((r) => r.balance !== undefined)
  if (!rs.length) return null
  const sum = {}
  for (const r of rs) sum[r.currency] = (sum[r.currency] || 0) + r.balance
  const low = rs.some((r) => r.low)
  return {
    text: '余额 ' + Object.entries(sum).map(([c, v]) => money(v, c)).join(' + '),
    type: low ? 'error' : 'success',
    title: `供应商「${vendor}」的${rs.some((r) => r.source === 'keys') ? '令牌余额合计' : '账户余额'}，查询于 ` +
      rs.map((r) => ts(r.checked_at)).join('、') + (low ? '（低于提醒值）' : '') + note,
  }
}
// a channel: the remaining quota of its API key if linked (设置 → 供应商账户 →
// 用于渠道), otherwise its vendor's balance
function channelBalanceInfo(row) {
  const k = keyByChannel.value[row.channel_id]
  if (k && !k.error && k.balance !== undefined) {
    return {
      text: '令牌 ' + money(k.balance, k.currency), type: 'info',
      title: `该渠道使用的 Key「${k.name || '未命名'}」的剩余额度` + (k.used !== undefined ? `，已用 ${money(k.used, k.currency)}` : ''),
    }
  }
  const note = k?.unlimited ? '；该渠道的 Key 不限额' : k?.error ? '；该渠道的 Key 查询失败：' + k.error : ''
  return row.vendor ? balanceInfo(row.vendor, note) : null
}
const infoTag = (b, style = 'margin-left:8px') =>
  b && h(NTag, { size: 'tiny', bordered: false, type: b.type, style, title: b.title }, () => b.text)

// tree indentation per level; phones use less to leave room for names
const treeIndent = computed(() => (isMobile.value ? 8 : 16))
const depthByLevel = {
  channel: { group: 0, vendor: 1, channel: 2, model: 3, upstream: 4 },
  model: { group: 0, model: 1, channel: 2, upstream: 3 },
}
function depthOf(row) {
  if (row._path !== undefined) return 0 // flat search results are roots
  return depthByLevel[mode.value][row.level] ?? 0
}

const columns = computed(() => {
  const so = (k) => (sorter.value?.columnKey === k ? sorter.value.order : false)
  const dash = () => h('span', { class: 'muted' }, '—')
  const col = (key, render, extra = {}) => ({
    key, title: dragTitle(key), width: w(key), minWidth: 60, resizable: true, sorter: true, sortOrder: so(key), ...extra,
    // rows without requests: only the name and the request count carry information
    render: (r) => (r.idle && key !== 'req' ? dash() : render(r)),
  })
  const nameTitle = mode.value === 'model' ? '分组 / 模型 / 渠道' : '分组 / 供应商 / 渠道 / 模型'
  const render = {
    req: (r) =>
      h('div', { class: 'cell2' }, [num(r.m.req), deltaSpan(delta(r.m.req, r.p?.req)), h('div', { class: 'sub', title: '未报错的请求数' }, `未报错 ${num(r.m.ok)}`)]),
    cost: (r) => h('div', { class: 'cell2' }, [usd(r.m.cost), deltaSpan(delta(r.m.cost, r.p?.cost))]),
    avg: (r) => h('span', { title: '总费用 / 费用 > 0 的次数' }, usd4(r.m.avg_cost)),
    usucc: usuccCell,
    succ: (r) => succCell(r),
    errs: errsCell,
    tok: tokAllCell,
    flow: flowCell,
    frt: frtCell,
    ut: utCell,
  }
  // phones: the name column takes about half the width and stays put; the
  // other columns scroll sideways, starting with one success column (the
  // user view where it exists — groups, models — the channel view otherwise)
  const cols = [
    {
      key: 'name', title: () => helpTitle('name', nameTitle),
      width: isMobile.value ? Math.max(140, Math.floor((winW.value - 16) / 2)) : w('name'),
      minWidth: isMobile.value ? 120 : 160, resizable: !isMobile.value, fixed: 'left', className: 'name-col', render: nameCell,
    },
  ]
  if (isMobile.value) {
    cols.push({
      ...col('msucc', (r) => (r.uv ? usuccCell(r) : succCell(r, true))),
      title: () => helpTitle('usucc', '成功率'), width: 100, resizable: false,
    })
  }
  for (const k of colOrder.value) {
    if (colHidden.value.includes(k) || (privacy.value && (k === 'cost' || k === 'avg'))) continue
    if (isMobile.value && k === 'usucc') continue // already first
    cols.push(col(k, render[k], isMobile.value ? { resizable: false } : {}))
  }
  return cols
})
const scrollX = computed(() => columns.value.reduce((s, c) => s + (c.width || 100), 0))

// ---------- auto refresh ----------
let timer = null
function setupAuto() {
  save('auto', auto.value)
  clearInterval(timer)
  timer = auto.value ? setInterval(reload, 60000) : null
}

watch(expanded, (v) => save('expanded.' + mode.value, v.slice(0, 500)))

onMounted(async () => {
  window.addEventListener('resize', onWinResize)
  await loadMeta()
  await reload()
  setupAuto()
})
onBeforeUnmount(() => {
  clearInterval(timer)
  window.removeEventListener('resize', onWinResize)
})
// crossing the phone breakpoint switches to that layout's remembered mode
watch(isMobile, () => {
  const m = ls(modeKey(), isMobile.value ? 'model' : 'channel')
  if (m !== mode.value) {
    mode.value = m
    onModeChange()
  }
})
</script>

<style>
.name-col { white-space: nowrap; }
.ch-disabled { color: #a0a0a0; }
.ch-id { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; color: #555; background: #eef1f5; border-radius: 3px; padding: 0 4px; margin-right: 6px; }
.ch-prio { color: #8a94a6; margin-left: 6px; }
.ch-prio.solo { margin-left: 0; }
.col-drag { cursor: grab; }
.colset-row { display: flex; align-items: center; gap: 4px; padding: 1px 0; }
.name-cell { display: inline-block; vertical-align: middle; white-space: normal; }
.name-cell .name-line { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
/* channel rows: second line (id, priority, status, balance, vendor …) — one line, cut with … */
.name-cell .name-meta { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; font-size: 12px; line-height: 20px; margin-top: 2px; }
.meta-error { color: #d03050; }
.meta-warning { color: #f0a020; }
.meta-success { color: #18a058; }
.meta-info { color: #2080f0; }
.meta-default { color: #888; }
.n-data-table-th__title { white-space: nowrap; }
/* only the page scrolls vertically: the table gets a max-height it never
   reaches (which keeps naive's separate header), and that header sticks to
   the top of the window; horizontal scrolling stays inside the table */
.n-data-table .n-data-table-base-table-header { position: sticky; top: 0; z-index: 4; }
.legend { margin-top: 12px; padding: 12px 16px; background: #fff; border-radius: 3px; font-size: 12px; line-height: 1.7; color: #666; }
.legend-sec + .legend-sec { margin-top: 10px; }
.legend-title { font-weight: 600; color: #333; margin-bottom: 2px; }
.legend-grid { display: grid; grid-template-columns: 7.5em 1fr; gap: 1px 16px; }
.legend-k { color: #333; white-space: nowrap; }
.legend-k.bad, .legend-k.good { font-weight: 600; }
@media (max-width: 767px) {
  .legend { padding: 10px 12px; font-size: 11.5px; }
  .legend-grid { grid-template-columns: 1fr; gap: 0; }
  .legend-k { margin-top: 4px; font-weight: 600; }
}
.m-summary { display: flex; align-items: baseline; gap: 8px; background: #fff; border-radius: 3px; padding: 8px 12px; margin-bottom: 8px; }
.row-group td { background: #f3f7fd !important; }
.row-vendor td { background: #fafbfc !important; }
.n-data-table .n-data-table-tr.row-selected td { background: #fff4d6 !important; }
.n-data-table .n-data-table-tr.row-selected td:first-child { box-shadow: inset 3px 0 0 #f0a020; }
</style>
