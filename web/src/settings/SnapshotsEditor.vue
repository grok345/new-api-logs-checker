<template>
  <div>
    <div class="muted" style="font-size: 12px; margin-bottom: 10px; line-height: 1.6">
      按时把「按模型展开」的结果发到 Telegram：每个分组一栏，每个模型一项，显示用户成功率（重试后的最终结果）、最终报错率、流中断、0/小 token、流速和首字耗时，不含渠道名和费用。
      可以发成图片（模型多时自动分成多张，以相册发送）或文本消息（按手机屏宽排版，太长时自动拆成多条）。使用上面配置的 Bot Token 和代理；不受「启用推送」开关影响。
    </div>
    <n-card v-for="(r, i) in snapshots" :key="i" size="small" style="margin-bottom: 12px">
      <template #header>
        <n-space align="center">
          <n-switch v-model:value="r.enabled" size="small" />
          <n-input v-model:value="r.name" size="small" style="width: 220px" placeholder="名称（显示在图片标题）" />
        </n-space>
      </template>
      <template #header-extra>
        <n-space>
          <n-button size="small" :loading="previewing === i" @click="doPreview(r, i)">预览</n-button>
          <n-button size="small" :disabled="dirty" :title="dirty ? '请先保存设置' : ''" @click="$emit('send', r)">立即发送</n-button>
          <n-button size="small" type="error" ghost @click="snapshots.splice(i, 1)">删除</n-button>
        </n-space>
      </template>
      <n-form label-placement="left" label-width="90" size="small">
        <n-grid cols="1 m:2" responsive="screen" x-gap="16">
          <n-gi>
            <n-form-item label="发送形式">
              <n-radio-group v-model:value="r.format">
                <n-radio-button value="image">图片</n-radio-button>
                <n-radio-button value="text">文本</n-radio-button>
              </n-radio-group>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="发送时间">
              <n-dynamic-tags v-model:value="r.times" :max="48" />
              <span class="muted" style="margin-left: 8px; font-size: 12px">HH:MM，可多个</span>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="统计时间段">
              <n-select v-model:value="r.range" :options="rangeOptions" style="width: 160px" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="分组">
              <n-select v-model:value="r.groups" multiple filterable tag clearable :options="groupOptions" placeholder="全部分组" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="发到">
              <n-dynamic-tags v-model:value="r.chat_ids" />
              <span class="muted" style="margin-left: 8px; font-size: 12px">群的 chat id（通常以 -100 开头）；留空 = 告警的 Chat ID</span>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="每组最多">
              <n-input-number v-model:value="r.max_models" :min="1" :max="100" style="width: 130px"><template #suffix>个模型</template></n-input-number>
              <span class="muted" style="margin-left: 8px; font-size: 12px">按请求数从多到少</span>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="隐藏分组名">
              <n-switch v-model:value="r.hide_groups" />
              <span class="muted" style="margin-left: 8px; font-size: 12px">显示为「分组 1」「分组 2」…</span>
            </n-form-item>
          </n-gi>
        </n-grid>
      </n-form>
    </n-card>
    <n-button size="small" @click="add">+ 新建定时截图</n-button>

    <n-modal v-model:show="preview.show" preset="card" :title="preview.text ? '文本预览' : '截图预览'" style="width: min(620px, 96vw)">
      <template v-if="preview.text">
        <div class="muted" style="font-size: 12px; margin-bottom: 6px">Telegram 里的显示效果（粗体、斜体按 Telegram 格式渲染）：</div>
        <!-- server-escaped Telegram HTML (b / i only) -->
        <div class="tg-bubble" v-html="preview.text" />
      </template>
      <template v-else>
        <div class="muted" style="font-size: 12px; margin-bottom: 6px">图片说明（caption）：</div>
        <div style="font-size: 13px; white-space: pre-wrap; margin-bottom: 10px" v-html="preview.caption" />
        <img v-for="(p, i) in preview.pages" :key="i" :src="p" style="width: 100%; display: block; margin-bottom: 10px; border: 1px solid #eee" />
      </template>
    </n-modal>
  </div>
</template>

<script setup>
import { computed, reactive, ref } from 'vue'
import {
  NCard, NSpace, NSwitch, NInput, NInputNumber, NButton, NForm, NFormItem, NGrid, NGi, NDynamicTags, NSelect, NModal, NRadioGroup, NRadioButton,
  useMessage,
} from 'naive-ui'
import { api } from '../api'

const props = defineProps({ snapshots: Array, ranges: Array, groups: Array, dirty: Boolean })
defineEmits(['send'])
const message = useMessage()
const rangeOptions = computed(() => (props.ranges || []).map((r) => ({ label: r.Label, value: r.Name })))
const groupOptions = computed(() => (props.groups || []).map((g) => ({ label: g, value: g })))
const preview = reactive({ show: false, pages: [], caption: '', text: '' })
const previewing = ref(-1)

function add() {
  props.snapshots.push({
    id: 'snapshot-' + Date.now().toString(36), name: '模型巡检', enabled: false, times: ['09:00', '21:00'], range: '1h',
    groups: [], chat_ids: [], max_models: 30, hide_groups: false, format: 'image',
  })
}
async function doPreview(r, i) {
  previewing.value = i
  try {
    const d = await api('snapshots/preview', { method: 'POST', body: r })
    Object.assign(preview, { show: true, pages: d.pages || [], caption: d.caption || '', text: d.text || '' })
  } catch (e) {
    message.error(e.message)
  } finally {
    previewing.value = -1
  }
}
</script>

<style scoped>
/* roughly how Telegram shows a message on a phone */
.tg-bubble {
  max-width: 400px;
  background: #eef6e4;
  border-radius: 12px;
  padding: 10px 12px;
  font-size: 14px;
  line-height: 1.45;
  white-space: pre-wrap;
  word-break: break-word;
  font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', 'PingFang SC', sans-serif;
}
</style>
