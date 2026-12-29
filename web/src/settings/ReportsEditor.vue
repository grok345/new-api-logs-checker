<template>
  <div>
    <n-card v-for="(r, i) in reports" :key="i" size="small" style="margin-bottom: 12px">
      <template #header>
        <n-space align="center">
          <n-switch v-model:value="r.enabled" size="small" />
          <n-input v-model:value="r.name" size="small" style="width: 220px" placeholder="报表名称" />
        </n-space>
      </template>
      <template #header-extra>
        <n-space>
          <n-button size="small" @click="$emit('preview', r)">预览</n-button>
          <n-button size="small" :disabled="dirty" :title="dirty ? '请先保存设置' : ''" @click="$emit('send', r)">立即发送</n-button>
          <n-button size="small" type="error" ghost @click="reports.splice(i, 1)">删除</n-button>
        </n-space>
      </template>
      <n-form label-placement="left" label-width="90" size="small">
        <n-grid cols="1 m:2" responsive="screen" x-gap="16">
          <n-gi>
            <n-form-item label="发送时间">
              <n-dynamic-tags v-model:value="r.times" :max="12" />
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
            <n-form-item label="内容粒度">
              <n-radio-group v-model:value="r.detail">
                <n-radio-button value="channel">到渠道</n-radio-button>
                <n-radio-button value="model">到模型</n-radio-button>
                <n-radio-button value="anomaly">只列异常</n-radio-button>
              </n-radio-group>
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="收件人">
              <n-dynamic-tags v-model:value="r.recipients" />
            </n-form-item>
          </n-gi>
          <n-gi>
            <n-form-item label="附控制台链接">
              <n-switch v-model:value="r.include_link" />
              <span class="muted" style="margin-left: 8px; font-size: 12px">链接含随机路径，需先在「邮件」里填写控制台地址</span>
            </n-form-item>
          </n-gi>
        </n-grid>
      </n-form>
    </n-card>
    <n-button size="small" @click="add">+ 新建报表</n-button>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { NCard, NSpace, NSwitch, NInput, NButton, NForm, NFormItem, NGrid, NGi, NDynamicTags, NSelect, NRadioGroup, NRadioButton } from 'naive-ui'

const props = defineProps({ reports: Array, ranges: Array, groups: Array, dirty: Boolean })
defineEmits(['preview', 'send'])
const rangeOptions = computed(() => (props.ranges || []).map((r) => ({ label: r.Label, value: r.Name })))
const groupOptions = computed(() => (props.groups || []).map((g) => ({ label: g, value: g })))
function add() {
  props.reports.push({
    id: 'report-' + Date.now().toString(36), name: '新报表', enabled: false, times: ['09:00'], range: 'yesterday',
    groups: [], recipients: [], detail: 'model', include_link: false,
  })
}
</script>
