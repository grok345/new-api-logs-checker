<template>
  <n-config-provider :locale="zhCN" :date-locale="dateZhCN" :theme-overrides="themeOverrides">
    <n-message-provider>
      <n-dialog-provider>
        <div v-if="session.authenticated === null" style="padding: 40px; text-align: center">
          <n-spin />
        </div>
        <LoginView v-else-if="!session.authenticated" />
        <n-layout v-else style="min-height: 100%">
          <n-layout-header bordered class="app-header">
            <div class="app-title">new-api-logs-checker</div>
            <n-menu mode="horizontal" responsive :value="route" :options="menu" @update:value="go" style="flex: 1; min-width: 0" />
            <n-tag v-if="session.mock" size="small" type="error" :bordered="false" title="SOURCE_DSN=mock://，数据为模拟生成">模拟</n-tag>
            <span class="muted app-version" :title="versionTip">{{ session.version }}</span>
            <n-button size="small" quaternary @click="logout">退出</n-button>
          </n-layout-header>
          <n-layout-content>
            <DashboardView v-if="route === 'dashboard'" />
            <AlertsView v-else-if="route === 'alerts'" />
            <SettingsView v-else-if="route === 'settings'" />
            <StatusView v-else-if="route === 'status'" />
          </n-layout-content>
        </n-layout>
      </n-dialog-provider>
    </n-message-provider>
  </n-config-provider>
</template>

<script setup>
import { onMounted, onBeforeUnmount, ref } from 'vue'
import {
  NConfigProvider, NMessageProvider, NDialogProvider, NLayout, NLayoutHeader, NLayoutContent,
  NMenu, NButton, NSpin, NTag, zhCN, dateZhCN,
} from 'naive-ui'
import { api, session } from './api'
import LoginView from './views/LoginView.vue'
import DashboardView from './views/DashboardView.vue'
import SettingsView from './views/SettingsView.vue'
import AlertsView from './views/AlertsView.vue'
import StatusView from './views/StatusView.vue'

const versionTip = '版本号在构建时写入：打 v* tag 发布的镜像显示版本号（如 v1.2.1），main 分支自动构建的镜像显示 main-提交号，本地 go run / go build 未指定版本时显示 dev'

const themeOverrides = { common: { primaryColor: '#2080f0', primaryColorHover: '#4098fc', primaryColorPressed: '#1060c9' } }

const menu = [
  { label: '巡检', key: 'dashboard' },
  { label: '告警与发送记录', key: 'alerts' },
  { label: '设置', key: 'settings' },
  { label: '采集状态', key: 'status' },
]
const routes = menu.map((m) => m.key)
const route = ref(parseHash())

function parseHash() {
  const h = location.hash.replace(/^#\/?/, '')
  return routes.includes(h) ? h : 'dashboard'
}
function go(key) {
  location.hash = '#/' + key
}
function onHash() {
  route.value = parseHash()
}

async function logout() {
  try {
    await api('logout', { method: 'POST', body: {} })
  } finally {
    session.authenticated = false
  }
}

onMounted(async () => {
  window.addEventListener('hashchange', onHash)
  try {
    const me = await api('me')
    session.authenticated = me.authenticated
    session.version = me.version
    session.mock = !!me.mock
  } catch {
    session.authenticated = false
  }
})
onBeforeUnmount(() => window.removeEventListener('hashchange', onHash))
</script>
