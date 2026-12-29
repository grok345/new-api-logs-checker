<template>
  <div>
    <div class="muted" style="font-size: 12px; margin-bottom: 10px; line-height: 1.7">
      记录各供应商的 API 地址和 Key，并查询剩余金额。Key 和访问令牌加密保存，页面上只显示首尾几位；查询余额只调用供应商自己的接口（只读 GET），每
      {{ Math.round(intervalSec / 60) }} 分钟自动刷新一次，余额低于提醒值时发 Telegram 告警。供应商名称与「供应商规则」里的名称对应。巡检页的供应商行和渠道名后面会显示余额：Key 在「用于渠道」里关联了渠道的，显示该 Key 的剩余额度（令牌），否则显示供应商的账户余额。
    </div>
    <n-space align="center" style="margin-bottom: 12px">
      <n-button size="small" type="primary" ghost :loading="refreshing === '*'" :disabled="dirty || !accounts.length" :title="dirty ? '请先保存设置' : ''" @click="refresh('')">
        刷新全部余额
      </n-button>
      <span v-if="dirty" class="muted" style="font-size: 12px">有未保存的修改，保存后才能查询</span>
      <span v-if="total.length" class="muted" style="font-size: 12px">合计 {{ total.join(' + ') }}</span>
    </n-space>

    <n-card v-for="(a, i) in accounts" :key="a.id" size="small" style="margin-bottom: 12px">
      <template #header>
        <div style="display: flex; align-items: center; gap: 12px; flex-wrap: wrap">
          <n-select v-model:value="a.vendor" filterable tag size="small" :options="vendorOptions" placeholder="供应商名称" style="width: 200px" />
          <template v-if="res(a)">
            <span v-if="res(a).balance !== undefined" :class="res(a).low ? 'bad' : ''" style="font-size: 20px; font-weight: 700">
              {{ money(res(a).balance, res(a).currency) }}
            </span>
            <n-tag v-if="res(a).balance !== undefined" size="small" :bordered="false">{{ res(a).source === 'keys' ? '令牌余额合计' : '账户余额' }}</n-tag>
            <n-tag v-if="res(a).low" size="small" type="error" :bordered="false">低于 {{ money(a.low_balance, res(a).currency) }}</n-tag>
            <span v-if="res(a).used !== undefined" class="muted" style="font-size: 12px">已用 {{ money(res(a).used, res(a).currency) }}</span>
            <span class="muted" style="font-size: 12px">{{ ts(res(a).checked_at) }}</span>
          </template>
          <span v-else-if="a.balance_type !== 'none'" class="muted" style="font-size: 12px">还没有查询过</span>
        </div>
        <div v-if="res(a)?.error" class="bad" style="font-size: 12px; font-weight: normal; margin-top: 4px">{{ res(a).error }}</div>
      </template>
      <template #header-extra>
        <n-space>
          <n-button
            v-if="a.balance_type !== 'none'"
            size="small"
            :loading="refreshing === a.id"
            :disabled="dirty"
            :title="dirty ? '请先保存设置' : ''"
            @click="refresh(a.id)"
          >
            查询余额
          </n-button>
          <n-button size="small" type="error" ghost @click="accounts.splice(i, 1)">删除</n-button>
        </n-space>
      </template>

      <n-form label-placement="left" label-width="96" size="small">
        <n-grid cols="1 m:2" responsive="screen" x-gap="16">
          <n-gi>
            <n-form-item label="余额接口">
              <n-select v-model:value="a.balance_type" :options="typeOptions" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="Base URL">
              <n-input v-model:value="a.base_url" :placeholder="placeholders[a.balance_type]" />
            </n-form-item>
          </n-gi>
          <template v-if="a.balance_type === 'newapi'">
            <n-gi>
              <n-form-item label="用户 ID">
                <n-input v-model:value="a.user_id" placeholder="对方站点「个人设置」里的用户 ID" />
              </n-form-item>
            </n-gi>
            <n-gi>
              <n-form-item label="访问令牌">
                <div v-if="a.access_token === MASK" style="display: flex; align-items: center; gap: 8px">
                  <span class="muted">已保存</span>
                  <n-button size="tiny" quaternary @click="a.access_token = ''">更换 / 清除</n-button>
                </div>
                <n-input
                  v-else
                  v-model:value="a.access_token"
                  type="password"
                  show-password-on="click"
                  placeholder="对方站点「个人设置 → 系统访问令牌」"
                />
              </n-form-item>
            </n-gi>
          </template>
          <n-gi>
            <n-form-item label="低余额提醒">
              <n-input-number v-model:value="a.low_balance" :min="0" :precision="2" style="width: 160px">
                <template #prefix>{{ symbol(a) }}</template>
              </n-input-number>
              <span class="muted" style="margin-left: 8px; font-size: 12px">低于此值发 Telegram 告警，0 = 不提醒</span>
            </n-form-item>
          </n-gi>
          <n-gi v-if="a.balance_type === 'newapi'">
            <n-form-item label="额度换算">
              <n-input-number v-model:value="a.quota_per_unit" :min="1" style="width: 160px" />
              <span class="muted" style="margin-left: 8px; font-size: 12px">对方站点 1 美元 = 多少额度（new-api 默认 500000）</span>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="HTTP 代理">
              <n-input v-model:value="a.proxy" placeholder="可选，例如 http://127.0.0.1:7890" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="备注">
              <n-input v-model:value="a.note" placeholder="可选，例如 充值方式、联系人" />
            </n-form-item>
          </n-gi>
        </n-grid>
      </n-form>
      <div v-if="a.balance_type === 'newapi'" class="muted" style="font-size: 12px; margin: -6px 0 10px">
        填写用户 ID + 访问令牌时显示账户余额；只填 API Key 时显示各令牌的剩余额度（相同账户的令牌只算一次，不限额的令牌查不到余额）。
      </div>
      <div v-if="a.balance_type === 'sub2api'" class="muted" style="font-size: 12px; margin: -6px 0 10px">
        用 API Key 调用对方的 /v1/usage。没有设置额度和速率限制的 Key 返回账户的钱包余额（多个 Key 只算一次）；设置了额度的 Key 返回该 Key 的剩余额度；订阅分组的 Key 返回订阅当期（日 / 周 / 月）剩余额度。查不到钱包余额时，账户余额显示为各 Key 余额合计。
      </div>

      <n-table size="small" :single-line="false">
        <thead>
          <tr>
            <th style="width: 18%">名称</th><th>API Key</th>
            <th style="width: 26%" title="在 new-api 里配置了这个 Key 的渠道；巡检页这些渠道后面显示这个 Key 的剩余额度">用于渠道</th>
            <th style="width: 150px">令牌余额</th><th style="width: 110px"></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="(k, j) in a.keys" :key="k.id">
            <td><n-input v-model:value="k.name" size="small" placeholder="例如 主 key / 渠道 #12" /></td>
            <td>
              <div v-if="k.key === MASK" style="display: flex; align-items: center; gap: 8px">
                <span class="mono">{{ k.hint || '已保存' }}</span>
                <n-button size="tiny" quaternary @click="k.key = ''">更换</n-button>
              </div>
              <n-input v-else v-model:value="k.key" size="small" type="password" show-password-on="click" placeholder="sk-…" class="mono" />
            </td>
            <td>
              <n-select
                v-model:value="k.channels"
                multiple
                filterable
                clearable
                size="small"
                max-tag-count="responsive"
                :options="channelOptions(a)"
                placeholder="可选"
              />
            </td>
            <td>
              <template v-if="keyRes(a, k)">
                <span v-if="keyRes(a, k).error" class="bad" style="font-size: 12px" :title="keyRes(a, k).error">查询失败</span>
                <span v-else-if="keyRes(a, k).unlimited" class="muted">{{ keyRes(a, k).plan === '钱包余额' ? '用账户余额' : '不限额' }}</span>
                <span v-else-if="keyRes(a, k).balance !== undefined">{{ money(keyRes(a, k).balance, res(a).currency) }}</span>
                <span v-if="keyRes(a, k).used !== undefined" class="muted" style="font-size: 11px"> · 已用 {{ money(keyRes(a, k).used, res(a).currency) }}</span>
                <div v-if="keyRes(a, k).plan && keyRes(a, k).plan !== '钱包余额'" class="muted" style="font-size: 11px">{{ keyRes(a, k).plan }}</div>
              </template>
              <span v-else class="muted">—</span>
            </td>
            <td>
              <n-button-group size="tiny">
                <n-button :disabled="k.key !== MASK" :title="k.key !== MASK ? '保存后才能复制' : '复制完整 Key'" @click="copyKey(a, k)">复制</n-button>
                <n-button type="error" ghost @click="a.keys.splice(j, 1)">删除</n-button>
              </n-button-group>
            </td>
          </tr>
          <tr v-if="!a.keys.length"><td colspan="5" class="muted">还没有 Key</td></tr>
        </tbody>
      </n-table>
      <n-button size="tiny" style="margin-top: 8px" @click="addKey(a)">+ 添加 Key</n-button>
    </n-card>
    <n-button size="small" @click="add">+ 添加供应商账户</n-button>

    <n-modal v-model:show="reveal.show" preset="card" title="API Key" style="width: min(560px, 95vw)">
      <div class="muted" style="font-size: 12px; margin-bottom: 6px">浏览器不允许直接写入剪贴板（需要 HTTPS），请手动复制：</div>
      <n-input :value="reveal.key" readonly class="mono" />
    </n-modal>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import {
  NCard, NSpace, NButton, NButtonGroup, NInput, NInputNumber, NSelect, NForm, NFormItem, NGrid, NGi, NTable, NTag, NModal, useMessage,
} from 'naive-ui'
import { api } from '../api'
import { ts } from '../format'

const MASK = '********'
const props = defineProps({ accounts: { type: Array, required: true }, vendors: { type: Array, default: () => [] }, dirty: Boolean })
const message = useMessage()
const results = ref({})
const intervalSec = ref(600)
const refreshing = ref('')
const reveal = reactive({ show: false, key: '' })

const typeOptions = [
  { label: 'new-api / one-api（及兼容中转站）', value: 'newapi' },
  { label: 'sub2api', value: 'sub2api' },
  { label: 'OpenRouter', value: 'openrouter' },
  { label: 'DeepSeek 官方', value: 'deepseek' },
  { label: '硅基流动 SiliconFlow', value: 'siliconflow' },
  { label: 'Moonshot（Kimi）', value: 'moonshot' },
  { label: '不查询余额（只记录 Key）', value: 'none' },
]
const placeholders = {
  newapi: '对方站点地址，例如 https://api.example.com（填 new-api 渠道里的地址即可）',
  sub2api: '对方站点地址，例如 https://api.example.com（带不带 /v1 都可以）',
  openrouter: '默认 https://openrouter.ai/api/v1',
  deepseek: '默认 https://api.deepseek.com',
  siliconflow: '默认 https://api.siliconflow.cn',
  moonshot: '默认 https://api.moonshot.cn',
  none: '可选',
}
const cnyTypes = new Set(['deepseek', 'siliconflow', 'moonshot'])
const vendorOptions = computed(() => [...new Set(props.vendors.map((r) => r.vendor).filter(Boolean))].map((v) => ({ label: v, value: v })))

// channels for the "用于渠道" picker: the account's vendor first, then the rest
const channels = ref([])
let chTimer
watch(
  () => JSON.stringify(props.vendors),
  () => {
    clearTimeout(chTimer)
    chTimer = setTimeout(loadChannels, 300)
  },
  { immediate: true },
)
async function loadChannels() {
  try {
    const d = await api('vendors/preview', { method: 'POST', body: { rules: props.vendors } })
    channels.value = (d.channels || []).sort((x, y) => x.id - y.id)
  } catch {
    /* ignore */
  }
}
function channelOptions(a) {
  const opt = (c) => ({ label: `#${c.id} ${c.name}`, value: c.id })
  const mine = channels.value.filter((c) => c.vendor === a.vendor)
  const others = channels.value.filter((c) => c.vendor !== a.vendor)
  if (!mine.length) return others.map(opt)
  return [
    { type: 'group', label: a.vendor, key: 'mine', children: mine.map(opt) },
    { type: 'group', label: '其他供应商', key: 'others', children: others.map(opt) },
  ]
}

const res = (a) => results.value[a.id]
const keyRes = (a, k) => res(a)?.keys?.find((x) => x.key_id === k.id)
const symbol = (a) => ((res(a)?.currency || (cnyTypes.has(a.balance_type) ? 'CNY' : 'USD')) === 'CNY' ? '¥' : '$')
function money(v, cur) {
  if (v === undefined || v === null) return '—'
  const sym = cur === 'CNY' ? '¥' : '$'
  return sym + (Math.abs(v) >= 1000 ? Math.round(v).toLocaleString('en-US') : v.toFixed(2))
}
const total = computed(() => {
  const sum = {}
  for (const a of props.accounts) {
    const r = res(a)
    if (r && r.balance !== undefined) sum[r.currency] = (sum[r.currency] || 0) + r.balance
  }
  return Object.entries(sum).map(([c, v]) => money(v, c))
})

function setResults(items) {
  const m = {}
  for (const r of items || []) m[r.account_id] = r
  results.value = m
}
async function load() {
  try {
    const d = await api('vendors/balances')
    setResults(d.items)
    intervalSec.value = d.interval_sec || 600
  } catch {
    /* ignore */
  }
}
async function refresh(id) {
  refreshing.value = id || '*'
  try {
    const d = await api('vendors/balances/refresh', { method: 'POST', body: { account_id: id } })
    setResults(d.items)
    const failed = (d.items || []).filter((r) => (!id || r.account_id === id) && r.error)
    if (failed.length) message.warning(`${failed.length} 个账户查询失败，见卡片上的错误信息`)
    else message.success('已刷新')
  } catch (e) {
    message.error(e.message)
  } finally {
    refreshing.value = ''
  }
}
const rid = (p) => p + Date.now().toString(36) + Math.random().toString(36).slice(2, 6)
function add() {
  props.accounts.push({
    id: rid('va-'), vendor: '', balance_type: 'newapi', base_url: '', user_id: '', access_token: '', quota_per_unit: 500000,
    low_balance: 0, proxy: '', note: '', keys: [],
  })
}
function addKey(a) {
  a.keys.push({ id: rid('k-'), name: '', key: '', hint: '', channels: [] })
}
async function copyKey(a, k) {
  try {
    const d = await api('vendors/key', { method: 'POST', body: { account_id: a.id, key_id: k.id } })
    try {
      await navigator.clipboard.writeText(d.key)
      message.success('已复制到剪贴板')
    } catch {
      Object.assign(reveal, { show: true, key: d.key })
    }
  } catch (e) {
    message.error(e.message)
  }
}

onMounted(load)
defineExpose({ load })
</script>
