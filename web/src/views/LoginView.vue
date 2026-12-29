<template>
  <div style="display: flex; align-items: center; justify-content: center; min-height: 100vh">
    <n-card title="new-api-logs-checker" style="width: 340px">
      <n-form @submit.prevent="login">
        <n-form-item label="密码" :feedback="error" :validation-status="error ? 'error' : undefined">
          <n-input v-model:value="password" type="password" show-password-on="click" placeholder="请输入密码" autofocus @keyup.enter="login" />
        </n-form-item>
        <n-button type="primary" block :loading="loading" @click="login">登录</n-button>
      </n-form>
    </n-card>
  </div>
</template>

<script setup>
import { ref } from 'vue'
import { NCard, NForm, NFormItem, NInput, NButton } from 'naive-ui'
import { api, session } from '../api'

const password = ref('')
const error = ref('')
const loading = ref(false)

async function login() {
  if (!password.value) return
  loading.value = true
  error.value = ''
  try {
    await api('login', { method: 'POST', body: { password: password.value } })
    const me = await api('me')
    session.version = me.version
    session.mock = !!me.mock
    session.authenticated = true
  } catch (e) {
    error.value = e.message
  } finally {
    loading.value = false
  }
}
</script>
