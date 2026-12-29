<template>
  <div>
    <div class="muted" style="font-size: 12px; margin-bottom: 8px">
      按顺序匹配，第一个命中的规则生效；都不匹配的渠道归入「未归类」。规则在查询时生效，修改后历史数据立即按新规则显示。
      「渠道名包含」不区分大小写，一条规则可以写多个关键字（例如同一供应商渠道名的不同写法）。
    </div>
    <n-table size="small" :single-line="false" style="margin-bottom: 8px">
      <thead>
        <tr><th style="width: 40px">#</th><th style="width: 180px">供应商名称</th><th style="width: 150px">匹配方式</th><th>关键字 / Tag</th><th style="width: 70px">命中</th><th style="width: 130px"></th></tr>
      </thead>
      <tbody>
        <tr v-for="(r, i) in rules" :key="i">
          <td>{{ i + 1 }}</td>
          <td><n-input v-model:value="r.vendor" size="small" placeholder="例如 vendor-a" /></td>
          <td><n-select v-model:value="r.type" size="small" :options="typeOptions" /></td>
          <td>
            <n-dynamic-tags v-if="r.type !== 'tag_equals'" v-model:value="r.keywords" size="small" />
            <n-input v-else v-model:value="r.value" size="small" placeholder="渠道 tag 的值" />
          </td>
          <td>{{ hits[r.vendor] || 0 }}</td>
          <td>
            <n-button-group size="tiny">
              <n-button :disabled="i === 0" @click="move(i, -1)">↑</n-button>
              <n-button :disabled="i === rules.length - 1" @click="move(i, 1)">↓</n-button>
              <n-button type="error" ghost @click="rules.splice(i, 1)">删除</n-button>
            </n-button-group>
          </td>
        </tr>
        <tr v-if="!rules.length"><td colspan="6" class="muted">还没有规则</td></tr>
      </tbody>
    </n-table>
    <n-space>
      <n-button size="small" @click="rules.push({ vendor: '', type: 'name_contains', keywords: [] })">+ 添加规则</n-button>
      <n-button size="small" @click="openJSON">导入 / 导出 JSON</n-button>
    </n-space>

    <n-divider title-placement="left" style="margin-top: 20px">预览（当前渠道）</n-divider>
    <n-space align="center" style="margin-bottom: 8px">
      <n-checkbox v-model:checked="onlyUnmatched">只看未归类（{{ unmatchedCount }}）</n-checkbox>
      <n-input v-model:value="q" size="small" clearable placeholder="搜索渠道" style="width: 200px" />
    </n-space>
    <n-data-table size="small" :columns="previewCols" :data="previewRows" :pagination="previewPager" :bordered="false" />

    <n-modal v-model:show="jsonShow" preset="card" title="供应商规则 JSON" style="width: min(720px, 95vw)">
      <n-input v-model:value="jsonText" type="textarea" :autosize="{ minRows: 12 }" class="mono" />
      <template #footer>
        <n-space justify="end">
          <n-button @click="jsonShow = false">关闭</n-button>
          <n-button type="primary" @click="importJSON">导入（替换当前规则）</n-button>
        </n-space>
      </template>
    </n-modal>
  </div>
</template>

<script setup>
import { computed, h, reactive, ref, watch } from 'vue'
import {
  NTable, NInput, NSelect, NDynamicTags, NButton, NButtonGroup, NSpace, NDivider, NCheckbox, NDataTable, NModal, NTag, useMessage,
} from 'naive-ui'
import { api } from '../api'
import { statusText } from '../format'

const props = defineProps({ rules: { type: Array, required: true } })
const message = useMessage()
const typeOptions = [
  { label: '渠道名包含', value: 'name_contains' },
  { label: '渠道 tag 等于', value: 'tag_equals' },
]
const preview = ref([])
const unmatched = ref('未归类')
const onlyUnmatched = ref(false)
const q = ref('')
const jsonShow = ref(false)
const jsonText = ref('')

function move(i, d) {
  const r = props.rules
  ;[r[i], r[i + d]] = [r[i + d], r[i]]
}

let t
watch(
  () => JSON.stringify(props.rules),
  () => {
    clearTimeout(t)
    t = setTimeout(loadPreview, 400)
  },
  { immediate: true },
)
async function loadPreview() {
  try {
    const d = await api('vendors/preview', { method: 'POST', body: { rules: props.rules } })
    preview.value = d.channels || []
    unmatched.value = d.unmatched
  } catch {
    /* ignore */
  }
}
const hits = computed(() => {
  const m = {}
  for (const c of preview.value) m[c.vendor] = (m[c.vendor] || 0) + 1
  return m
})
const unmatchedCount = computed(() => hits.value[unmatched.value] || 0)
const previewRows = computed(() => {
  let rows = [...preview.value].sort((a, b) => a.vendor.localeCompare(b.vendor) || a.id - b.id)
  if (onlyUnmatched.value) rows = rows.filter((r) => r.vendor === unmatched.value)
  const s = q.value.trim().toLowerCase()
  if (s) rows = rows.filter((r) => r.name.toLowerCase().includes(s))
  return rows
})
// paged instead of an inner scroll area: the page keeps the only vertical scrollbar
const previewPager = reactive({
  page: 1, pageSize: 20, showSizePicker: true, pageSizes: [20, 50, 100],
  onUpdatePage: (p) => (previewPager.page = p),
  onUpdatePageSize: (n) => Object.assign(previewPager, { pageSize: n, page: 1 }),
})
watch([onlyUnmatched, q], () => (previewPager.page = 1))
const previewCols = [
  { title: 'ID', key: 'id', width: 70 },
  { title: '渠道名', key: 'name', ellipsis: { tooltip: true } },
  { title: '分组', key: 'groups', width: 220, render: (r) => (r.groups || []).join(', ') },
  { title: 'Tag', key: 'tag', width: 100 },
  { title: '状态', key: 'status', width: 90, render: (r) => statusText[r.status] || r.status },
  {
    title: '归类到', key: 'vendor', width: 160,
    render: (r) => h(NTag, { size: 'small', type: r.vendor === unmatched.value ? 'warning' : 'info', bordered: false }, () => r.vendor),
  },
]

function openJSON() {
  jsonText.value = JSON.stringify(props.rules, null, 2)
  jsonShow.value = true
}
function importJSON() {
  try {
    const v = JSON.parse(jsonText.value)
    if (!Array.isArray(v)) throw new Error('应为数组')
    for (const r of v) {
      if (!r.vendor) throw new Error('每条规则都需要 vendor')
      r.type = r.type || 'name_contains'
      r.keywords = r.keywords || []
    }
    props.rules.splice(0, props.rules.length, ...v)
    jsonShow.value = false
    message.success(`已导入 ${v.length} 条规则，记得保存`)
  } catch (e) {
    message.error('JSON 无效：' + e.message)
  }
}
</script>
