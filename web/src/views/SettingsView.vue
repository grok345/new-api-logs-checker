<template>
  <div class="page">
    <n-spin :show="!s">
      <n-card v-if="s" size="small">
        <template #header>
          设置
          <n-tag v-if="dirty" size="small" type="warning" style="margin-left: 8px">未保存</n-tag>
        </template>
        <template #header-extra>
          <n-space>
            <n-button size="small" :disabled="!dirty" @click="reset">撤销修改</n-button>
            <n-button size="small" type="primary" :disabled="!dirty" :loading="saving" @click="saveAll">保存</n-button>
          </n-space>
        </template>

        <div v-if="configFile" class="muted" style="font-size: 12px; margin: -4px 0 8px">
          设置保存在配置文件 <span class="mono">{{ configFile }}</span>（docker-compose 默认对应宿主机的 ./config 目录）。备份 ./config 即可，./data 里的数据库是实时数据，不用备份。
        </div>
        <n-tabs v-model:value="tab" type="line">
          <!-- vendors -->
          <n-tab-pane name="vendors" tab="供应商规则">
            <VendorRules :rules="s.vendors" />
          </n-tab-pane>

          <!-- vendor accounts -->
          <n-tab-pane name="accounts" tab="供应商账户">
            <VendorAccounts :accounts="s.vendor_accounts" :vendors="s.vendors" :dirty="dirty" />
          </n-tab-pane>

          <!-- metrics -->
          <n-tab-pane name="metrics" tab="指标阈值">
            <n-form label-placement="left" label-width="170" size="small" style="max-width: 760px">
              <n-form-item label="小 token 阈值">
                <n-select v-model:value="s.metrics.small_tok_threshold" :options="tokOptions" style="width: 160px" />
                <span class="hint">0 &lt; 输出 &lt; 阈值 记为小 token，≥ 阈值 记为大 token</span>
              </n-form-item>
              <n-form-item label="首字耗时慢（流式）">
                <n-select v-model:value="s.metrics.frt_slow_ms" :options="frtOptions" style="width: 160px" />
              </n-form-item>
              <n-form-item label="总耗时慢（流式）">
                <n-select v-model:value="s.metrics.stream_slow_sec" :options="utOptions" style="width: 160px" />
              </n-form-item>
              <n-form-item label="总耗时慢（非流式）">
                <n-select v-model:value="s.metrics.non_stream_slow_sec" :options="utOptions" style="width: 160px" />
              </n-form-item>
              <n-form-item label="QuotaPerUnit">
                <n-input-number v-model:value="s.metrics.quota_per_unit" :min="1" style="width: 160px" />
                <span class="hint">quota ÷ 此值 = 美元，new-api 默认 500000</span>
              </n-form-item>
              <n-form-item label="不统计 token 的模型">
                <n-dynamic-tags v-model:value="s.metrics.zero_tok_exclude" />
                <span class="hint">支持通配符 *，不区分大小写</span>
              </n-form-item>
              <n-form-item label="用户错误状态码">
                <div>
                  <n-checkbox-group v-model:value="s.metrics.user_error_status">
                    <n-space :size="[12, 4]">
                      <n-checkbox v-for="c in options.user_error_status || []" :key="c" :value="c" :label="String(c)" />
                    </n-space>
                  </n-checkbox-group>
                  <div class="hint" style="margin: 4px 0 0">
                    用户最终收到这些状态码时，算请求本身的问题（参数错误、上下文超长、请求体过大等）：用户成功率里单独列出，不计入失败。
                    日志里的 401 / 403 通常是渠道 key 或权限问题，一般不要勾选。只影响用户成功率，渠道成功率不变。
                  </div>
                </div>
              </n-form-item>
              <n-divider title-placement="left">流速基准（识别可能的假货 / 降级模型）</n-divider>
              <div class="hint" style="margin: -4px 0 8px 0">
                流速 = 输出 token ÷ 总耗时（与 new-api 日志页的 t/s 一致）。某个模型在某个渠道的平均流速超出「基准 ± 偏差」时标红，偏快或偏慢都会标；样本数不足时不判断。按顺序匹配，第一条命中的规则生效；模型名支持通配符 *（例如 <span class="mono">gemini-3-flash*</span>）。
              </div>
              <n-table size="small" :single-line="false" style="margin-bottom: 8px; max-width: 760px">
                <thead>
                  <tr><th>模型（通配符）</th><th style="width: 130px">基准 t/s</th><th style="width: 130px">偏差 ± t/s</th><th style="width: 120px">正常范围</th><th style="width: 70px"></th></tr>
                </thead>
                <tbody>
                  <tr v-for="(b, i) in s.metrics.speed_baselines" :key="i">
                    <td><n-input v-model:value="b.pattern" size="small" placeholder="例如 model-x*" /></td>
                    <td><n-input-number v-model:value="b.baseline" :min="0.1" size="small" /></td>
                    <td><n-input-number v-model:value="b.deviation" :min="0" size="small" /></td>
                    <td class="muted">{{ Math.max(0, (b.baseline || 0) - (b.deviation || 0)) }}–{{ (b.baseline || 0) + (b.deviation || 0) }}</td>
                    <td><n-button size="tiny" type="error" ghost @click="s.metrics.speed_baselines.splice(i, 1)">删除</n-button></td>
                  </tr>
                  <tr v-if="!s.metrics.speed_baselines.length"><td colspan="5" class="muted">还没有基准</td></tr>
                </tbody>
              </n-table>
              <n-form-item label="">
                <n-button size="small" @click="s.metrics.speed_baselines.push({ pattern: '', baseline: 60, deviation: 20 })">+ 添加基准</n-button>
                <span class="hint" style="margin-right: 8px">最少样本数</span>
                <n-input-number v-model:value="s.metrics.speed_min_samples" :min="1" size="small" style="width: 110px" />
              </n-form-item>
              <n-divider title-placement="left">按模型展开时合并的模型名</n-divider>
              <div class="hint" style="margin: -4px 0 8px 0">
                按模型展开时，把带别名后缀的模型并成一行，例如 <span class="mono">gemini-3.8-flash-1</span> 并入 <span class="mono">gemini-3.8-flash</span>。规则是匹配名字末尾的正则表达式；只有去掉后缀后剩下的名字里仍然带数字才会合并，避免把 <span class="mono">gpt-4</span> 并成 <span class="mono">gpt</span>。按渠道展开时始终显示真实模型名。
              </div>
              <n-form-item label="启用合并">
                <n-switch v-model:value="s.metrics.model_merge.enabled" />
              </n-form-item>
              <n-form-item label="后缀规则（正则）">
                <n-dynamic-tags v-model:value="s.metrics.model_merge.suffixes" />
                <span class="hint">默认 <span class="mono">-[0-9]$</span>（末尾的 -单个数字）</span>
              </n-form-item>
              <n-form-item label="不合并的模型">
                <n-dynamic-tags v-model:value="s.metrics.model_merge.exclude" />
                <span class="hint">通配符，例如 <span class="mono">claude-*</span>（claude-opus-4-1 是独立模型）</span>
              </n-form-item>
              <n-form-item label="预览（近 7 天）">
                <div style="width: 100%">
                  <div v-if="mergeErr" class="bad" style="font-size: 12px">{{ mergeErr }}</div>
                  <div v-else-if="!mergePreview.merged.length" class="muted" style="font-size: 12px">
                    共 {{ mergePreview.total_models }} 个模型名，按当前规则没有需要合并的
                  </div>
                  <template v-else>
                    <div class="muted" style="font-size: 12px; margin-bottom: 4px">共 {{ mergePreview.total_models }} 个模型名，以下会被合并：</div>
                    <div v-for="m in mergePreview.merged" :key="m.merged" style="font-size: 12px; line-height: 1.7">
                      <span class="mono">{{ m.models.join('、') }}</span> → <b class="mono">{{ m.merged }}</b>
                    </div>
                  </template>
                </div>
              </n-form-item>
              <n-divider title-placement="left">高亮阈值（红色 = 异常，绿色 = 健康）</n-divider>
              <n-form-item label="成功率">
                <PctInput v-model="s.metrics.highlight.succ_rate" /><span class="hint">用户成功率、渠道成功率达到标绿（不标红）；设为 0 关闭</span>
              </n-form-item>
              <n-form-item label="报错率">
                <PctInput v-model="s.metrics.highlight.err_rate" /><span class="hint">超过标红，不超过标绿</span>
              </n-form-item>
              <n-form-item label="流中断率">
                <PctInput v-model="s.metrics.highlight.stream_err_rate" /><span class="hint">超过标红，不超过标绿</span>
              </n-form-item>
              <n-form-item label="小 token 率">
                <PctInput v-model="s.metrics.highlight.small_rate" /><span class="hint">超过标红；设为 0 关闭</span>
              </n-form-item>
              <n-form-item label="大 token 占比">
                <PctInput v-model="s.metrics.highlight.large_good" /><span class="hint">达到即标绿；设为 0 关闭</span>
              </n-form-item>
              <n-form-item label="0 token 率">
                <PctInput v-model="s.metrics.highlight.zero_rate" /><span class="hint">超过标红</span>
              </n-form-item>
              <n-form-item label="慢请求占比">
                <PctInput v-model="s.metrics.highlight.slow_rate" /><span class="hint">超过标红</span>
              </n-form-item>
            </n-form>
          </n-tab-pane>

          <!-- email -->
          <n-tab-pane name="email" tab="邮件报表">
            <n-form label-placement="left" label-width="110" size="small" style="max-width: 760px">
              <n-form-item label="邮箱预设">
                <n-select :value="null" :options="smtpPresets" placeholder="选择后自动填写服务器" style="width: 220px" @update:value="applyPreset" />
              </n-form-item>
              <n-form-item label="SMTP 服务器">
                <n-input v-model:value="s.smtp.host" placeholder="smtp.example.com" style="width: 240px" />
                <n-input-number v-model:value="s.smtp.port" :min="1" :max="65535" style="width: 110px; margin-left: 8px" />
                <n-select v-model:value="s.smtp.security" :options="securityOptions" style="width: 130px; margin-left: 8px" />
              </n-form-item>
              <n-form-item label="账号">
                <n-input v-model:value="s.smtp.username" style="width: 300px" />
              </n-form-item>
              <n-form-item label="密码 / 授权码">
                <n-input v-model:value="s.smtp.password" type="password" show-password-on="click" style="width: 300px" />
                <span class="hint">163 / QQ 邮箱请填写「客户端授权码」</span>
              </n-form-item>
              <n-form-item label="发件人">
                <n-input v-model:value="s.smtp.from" placeholder="默认同账号" style="width: 300px" />
                <n-input v-model:value="s.smtp.from_name" placeholder="显示名，例如 渠道巡检" style="width: 200px; margin-left: 8px" />
              </n-form-item>
              <n-form-item label="控制台地址">
                <n-input v-model:value="s.console_url" placeholder="https://your.domain/c-xxxx/（可选，含随机路径）" style="width: 460px" />
              </n-form-item>
              <n-form-item label="发送测试邮件">
                <n-input v-model:value="testTo" placeholder="收件人" style="width: 260px" />
                <n-button style="margin-left: 8px" :disabled="dirty" :loading="testing === 'email'" @click="testEmail">发送</n-button>
                <span v-if="dirty" class="hint">请先保存</span>
              </n-form-item>
            </n-form>
            <n-divider title-placement="left">定时报表</n-divider>
            <ReportsEditor :reports="s.reports" :ranges="ranges" :groups="groups" :dirty="dirty" @preview="previewReport" @send="sendReport" />
          </n-tab-pane>

          <!-- telegram -->
          <n-tab-pane name="telegram" tab="Telegram">
            <n-form label-placement="left" label-width="130" size="small" style="max-width: 900px">
              <n-form-item label="启用推送">
                <n-switch v-model:value="s.telegram.enabled" />
                <span class="hint">关闭时仍会评估规则并记录到「告警记录」</span>
              </n-form-item>
              <n-form-item label="Bot Token">
                <n-input v-model:value="s.telegram.bot_token" type="password" show-password-on="click" placeholder="123456:ABC-DEF…（@BotFather 创建）" style="width: 420px" />
              </n-form-item>
              <n-form-item label="Chat ID">
                <n-dynamic-tags v-model:value="s.telegram.chat_ids" />
                <span class="hint">个人或群的 chat id，可多个</span>
              </n-form-item>
              <n-form-item label="HTTP 代理">
                <n-input v-model:value="s.telegram.proxy" placeholder="可选，例如 http://127.0.0.1:7890 或 socks5://…" style="width: 360px" />
              </n-form-item>
              <n-form-item label="测试">
                <n-button :disabled="dirty" :loading="testing === 'tg'" @click="testTelegram">发送测试消息</n-button>
                <span v-if="dirty" class="hint">请先保存</span>
              </n-form-item>
              <n-divider title-placement="left">告警规则</n-divider>
              <n-form-item label="告警分组">
                <n-select v-model:value="s.alerts.groups" multiple filterable tag clearable :options="groupOptions" placeholder="全部分组" style="width: 420px" />
              </n-form-item>
              <n-form-item label="重复提醒间隔">
                <n-input-number v-model:value="s.alerts.cooldown_min" :min="1" style="width: 140px"><template #suffix>分钟</template></n-input-number>
                <span class="hint">同一对象持续异常时，每隔这么久再提醒一次；恢复时会发送「已恢复」</span>
              </n-form-item>
              <n-table size="small" :single-line="false" style="margin-bottom: 16px">
                <thead>
                  <tr><th>规则（渠道 + 模型）</th><th>启用</th><th>窗口</th><th>阈值（超过即告警）</th><th>最少样本数</th></tr>
                </thead>
                <tbody>
                  <tr v-for="r in ruleRows" :key="r.key">
                    <td>{{ r.label }}</td>
                    <td><n-switch v-model:value="s.alerts[r.key].enabled" size="small" /></td>
                    <td>
                      <n-input-number v-model:value="s.alerts[r.key].window_min" :min="1" :max="120" size="small" style="width: 110px"><template #suffix>分钟</template></n-input-number>
                    </td>
                    <td><PctInput v-model="s.alerts[r.key].threshold" /></td>
                    <td><n-input-number v-model:value="s.alerts[r.key].min_samples" :min="1" size="small" style="width: 110px" /></td>
                  </tr>
                </tbody>
              </n-table>
              <n-form-item label="渠道被自动禁用">
                <n-switch v-model:value="s.alerts.channel_disabled" />
                <span class="hint">渠道状态变为「自动禁用」时立即通知（附原因），恢复时也通知</span>
              </n-form-item>
              <n-form-item label="流量中断">
                <n-switch v-model:value="s.alerts.traffic.enabled" />
                <span class="hint" style="margin-right: 8px">之前</span>
                <n-input-number v-model:value="s.alerts.traffic.baseline_min" :min="10" size="small" style="width: 100px" />
                <span class="hint" style="margin-right: 8px">分钟平均 ≥</span>
                <n-input-number v-model:value="s.alerts.traffic.min_rpm" :min="0" size="small" style="width: 90px" />
                <span class="hint" style="margin-right: 8px">次/分钟的渠道，连续</span>
                <n-input-number v-model:value="s.alerts.traffic.silent_min" :min="1" size="small" style="width: 90px" />
                <span class="hint">分钟无请求</span>
              </n-form-item>
              <n-form-item label="采集器自身异常" style="margin-bottom: 0">
                <n-switch v-model:value="s.alerts.system" />
                <span class="hint" style="margin-right: 8px">数据延迟超过</span>
                <n-input-number v-model:value="s.alerts.system_lag_sec" :min="30" size="small" style="width: 110px"><template #suffix>秒</template></n-input-number>
                <span class="hint">、解析健康度下降、邮件发送失败</span>
              </n-form-item>
            </n-form>
            <n-divider title-placement="left">定时推送（图片或文本，按模型，不含渠道名和费用）</n-divider>
            <SnapshotsEditor :snapshots="s.snapshots" :ranges="ranges" :groups="groups" :dirty="dirty" @send="sendSnapshot" />
          </n-tab-pane>

          <!-- collect -->
          <n-tab-pane name="collect" tab="采集与保留">
            <n-form label-placement="left" label-width="170" size="small" style="max-width: 820px">
              <n-form-item label="采集分组">
                <n-select v-model:value="s.collect.groups" multiple filterable tag clearable :options="groupOptions" placeholder="全部分组（推荐）" style="width: 420px" />
                <span class="hint">读生产库的成本与分组无关；修改只影响之后采集的数据</span>
              </n-form-item>
              <n-form-item label="轮询间隔">
                <n-input-number v-model:value="s.collect.poll_interval_sec" :min="2" :max="300" style="width: 140px"><template #suffix>秒</template></n-input-number>
              </n-form-item>
              <n-form-item label="每批行数">
                <n-input-number v-model:value="s.collect.batch_size" :min="100" :max="10000" :step="500" style="width: 140px" />
              </n-form-item>
              <n-form-item label="第一阶段回填">
                <n-input-number v-model:value="s.collect.backfill_hours" :min="0" :max="168" style="width: 140px"><template #suffix>小时</template></n-input-number>
                <span class="hint">首次启动后随时运行（自适应节流）</span>
              </n-form-item>
              <n-form-item label="第二阶段回填到">
                <n-input-number v-model:value="s.collect.backfill_days" :min="0" :max="90" style="width: 140px"><template #suffix>天</template></n-input-number>
                <span class="hint">只在低峰时段运行</span>
              </n-form-item>
              <n-form-item label="低峰时段">
                <n-input v-model:value="s.collect.offpeak_start" style="width: 90px" placeholder="02:00" />
                <span style="margin: 0 8px">–</span>
                <n-input v-model:value="s.collect.offpeak_end" style="width: 90px" placeholder="07:00" />
              </n-form-item>
              <n-divider title-placement="left">本地数据保留</n-divider>
              <n-form-item label="分钟级数据">
                <n-input-number v-model:value="s.retention.minute_days" :min="2" :max="14" style="width: 140px"><template #suffix>天</template></n-input-number>
              </n-form-item>
              <n-form-item label="小时级数据">
                <n-input-number v-model:value="s.retention.hour_days" :min="7" :max="400" style="width: 140px"><template #suffix>天</template></n-input-number>
              </n-form-item>
              <n-form-item label="报错样本">
                <n-input-number v-model:value="s.retention.error_days" :min="1" :max="400" style="width: 140px"><template #suffix>天</template></n-input-number>
              </n-form-item>
            </n-form>
          </n-tab-pane>

          <!-- account -->
          <n-tab-pane name="account" tab="登录密码">
            <n-form label-placement="left" label-width="100" size="small" style="max-width: 420px">
              <n-form-item label="原密码"><n-input v-model:value="pw.old" type="password" /></n-form-item>
              <n-form-item label="新密码"><n-input v-model:value="pw.new" type="password" placeholder="至少 8 位" /></n-form-item>
              <n-form-item label="确认新密码"><n-input v-model:value="pw.confirm" type="password" /></n-form-item>
              <n-button type="primary" :loading="pwSaving" @click="changePassword">修改密码</n-button>
              <div class="hint" style="margin: 8px 0 0">修改后其他已登录的会话会失效。若通过环境变量 ADMIN_PASSWORD 设置了密码，重启后以环境变量为准。</div>
            </n-form>
          </n-tab-pane>
        </n-tabs>
      </n-card>
    </n-spin>

    <n-modal v-model:show="preview.show" preset="card" :title="preview.subject" style="width: min(1150px, 96vw)">
      <!-- as tall as the report (no inner scrollbar); same-origin only to measure it, scripts stay disabled -->
      <iframe
        sandbox="allow-same-origin"
        :srcdoc="preview.html"
        :style="{ width: '100%', height: preview.height + 'px', border: '1px solid #eee', borderRadius: '4px', background: '#fff' }"
        scrolling="no"
        @load="fitPreview"
      />
    </n-modal>
  </div>
</template>

<script setup>
import { computed, onMounted, reactive, ref, watch } from 'vue'
import {
  NCard, NTabs, NTabPane, NForm, NFormItem, NSelect, NInput, NInputNumber, NDynamicTags, NDivider, NSwitch, NButton, NSpace,
  NTag, NTable, NSpin, NModal, NCheckbox, NCheckboxGroup, useMessage, useDialog,
} from 'naive-ui'
import { api } from '../api'
import PctInput from '../settings/PctInput.vue'
import VendorRules from '../settings/VendorRules.vue'
import ReportsEditor from '../settings/ReportsEditor.vue'
import SnapshotsEditor from '../settings/SnapshotsEditor.vue'
import VendorAccounts from '../settings/VendorAccounts.vue'

const message = useMessage()
const dialog = useDialog()
const s = ref(null)
const saved = ref('')
const options = ref({})
const configFile = ref('')
const groups = ref([])
const ranges = ref([])
const tab = ref('vendors')
const saving = ref(false)
const testing = ref('')
const testTo = ref('')
const pw = reactive({ old: '', new: '', confirm: '' })
const pwSaving = ref(false)
const preview = reactive({ show: false, subject: '', html: '', height: 600 })
function fitPreview(e) {
  try {
    preview.height = e.target.contentDocument.documentElement.scrollHeight + 2
  } catch {
    /* keep the default height */
  }
}

const dirty = computed(() => s.value && JSON.stringify(s.value) !== saved.value)
const groupOptions = computed(() => groups.value.map((g) => ({ label: g, value: g })))
const tokOptions = Array.from({ length: 20 }, (_, i) => ({ label: `${(i + 1) * 100} token`, value: (i + 1) * 100 }))
const frtOptions = computed(() => (options.value.frt_edges_ms || []).map((v) => ({ label: `≥ ${v / 1000} 秒`, value: v })))
const utOptions = computed(() => (options.value.ut_edges_sec || []).map((v) => ({ label: `≥ ${v} 秒`, value: v })))
const securityOptions = [
  { label: 'SSL/TLS', value: 'ssl' },
  { label: 'STARTTLS', value: 'starttls' },
  { label: '不加密', value: 'none' },
]
const presets = {
  163: { host: 'smtp.163.com', port: 465, security: 'ssl' },
  126: { host: 'smtp.126.com', port: 465, security: 'ssl' },
  qq: { host: 'smtp.qq.com', port: 465, security: 'ssl' },
  exmail: { host: 'smtp.exmail.qq.com', port: 465, security: 'ssl' },
  gmail: { host: 'smtp.gmail.com', port: 465, security: 'ssl' },
  outlook: { host: 'smtp-mail.outlook.com', port: 587, security: 'starttls' },
}
const smtpPresets = [
  { label: '163 邮箱', value: '163' }, { label: '126 邮箱', value: '126' }, { label: 'QQ 邮箱', value: 'qq' },
  { label: '腾讯企业邮', value: 'exmail' }, { label: 'Gmail', value: 'gmail' }, { label: 'Outlook / Hotmail', value: 'outlook' },
]
const ruleRows = [
  { key: 'err_rate', label: '报错率过高' },
  { key: 'zero_tok', label: '0 token 过多' },
  { key: 'slow_frt', label: '首字太慢（慢请求占比）' },
  { key: 'stream_err', label: '流异常中断' },
]

// live preview of the model-merge rules against model names seen recently
const mergePreview = ref({ total_models: 0, merged: [] })
const mergeErr = ref('')
let mergeTimer
watch(
  () => JSON.stringify(s.value?.metrics?.model_merge || null),
  (v) => {
    if (v === 'null') return
    clearTimeout(mergeTimer)
    mergeTimer = setTimeout(async () => {
      try {
        mergePreview.value = await api('models/merge-preview', { method: 'POST', body: s.value.metrics.model_merge })
        mergeErr.value = ''
      } catch (e) {
        mergeErr.value = e.message
      }
    }, 400)
  },
)

function applyPreset(k) {
  Object.assign(s.value.smtp, presets[k])
}

async function load() {
  const [d, m] = await Promise.all([api('settings'), api('meta')])
  d.settings.metrics.speed_baselines = d.settings.metrics.speed_baselines || []
  d.settings.snapshots = (d.settings.snapshots || []).map((x) => ({ ...x, format: x.format || 'image' }))
  d.settings.vendor_accounts = (d.settings.vendor_accounts || []).map((a) => ({
    ...a,
    keys: (a.keys || []).map((k) => ({ ...k, channels: k.channels || [] })),
  }))
  d.settings.metrics.user_error_status = d.settings.metrics.user_error_status || []
  d.settings.metrics.model_merge = d.settings.metrics.model_merge || { enabled: true, suffixes: ['-[0-9]$'], exclude: [] }
  d.settings.metrics.model_merge.suffixes = d.settings.metrics.model_merge.suffixes || []
  d.settings.metrics.model_merge.exclude = d.settings.metrics.model_merge.exclude || []
  s.value = d.settings
  saved.value = JSON.stringify(d.settings)
  options.value = d.options || {}
  configFile.value = d.config_file || ''
  ranges.value = d.options?.ranges || m.ranges || []
  groups.value = m.groups || []
}
function reset() {
  s.value = JSON.parse(saved.value)
}
async function saveAll() {
  saving.value = true
  try {
    const d = await api('settings', { method: 'PUT', body: s.value })
    s.value = d.settings
    saved.value = JSON.stringify(d.settings)
    message.success('已保存')
  } catch (e) {
    message.error(e.message, { duration: 6000 })
  } finally {
    saving.value = false
  }
}
async function testEmail() {
  if (!testTo.value) return message.warning('请填写收件人')
  testing.value = 'email'
  try {
    await api('test/email', { method: 'POST', body: { to: testTo.value } })
    message.success('测试邮件已发送')
  } catch (e) {
    message.error(e.message, { duration: 8000 })
  } finally {
    testing.value = ''
  }
}
async function testTelegram() {
  testing.value = 'tg'
  try {
    await api('test/telegram', { method: 'POST', body: {} })
    message.success('测试消息已发送')
  } catch (e) {
    message.error(e.message, { duration: 8000 })
  } finally {
    testing.value = ''
  }
}
async function previewReport(r) {
  try {
    const d = await api('reports/preview', { method: 'POST', body: r })
    Object.assign(preview, { show: true, subject: d.subject, html: d.html })
  } catch (e) {
    message.error(e.message)
  }
}
function sendReport(r) {
  dialog.info({
    title: '立即发送',
    content: `把「${r.name}」发送给 ${r.recipients.join(', ') || '（无收件人）'}？`,
    positiveText: '发送',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await api('reports/send', { method: 'POST', body: { id: r.id } })
        message.success('已发送')
      } catch (e) {
        message.error(e.message, { duration: 8000 })
      }
    },
  })
}
function sendSnapshot(r) {
  dialog.info({
    title: '立即发送',
    content: `把「${r.name}」的截图发到 Telegram ${r.chat_ids?.length ? r.chat_ids.join(', ') : '（告警 Chat ID）'}？`,
    positiveText: '发送',
    negativeText: '取消',
    onPositiveClick: async () => {
      try {
        await api('snapshots/send', { method: 'POST', body: { id: r.id } })
        message.success('已发送')
      } catch (e) {
        message.error(e.message, { duration: 8000 })
      }
    },
  })
}
async function changePassword() {
  if (pw.new !== pw.confirm) return message.error('两次输入的新密码不一致')
  pwSaving.value = true
  try {
    await api('settings/password', { method: 'POST', body: { old: pw.old, new: pw.new } })
    Object.assign(pw, { old: '', new: '', confirm: '' })
    message.success('密码已修改')
  } catch (e) {
    message.error(e.message)
  } finally {
    pwSaving.value = false
  }
}

onMounted(load)
</script>

<style scoped>
.hint {
  color: #999;
  font-size: 12px;
  margin-left: 10px;
}
</style>
