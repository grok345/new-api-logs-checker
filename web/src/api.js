import { reactive } from 'vue'

// Auth state shared by the whole app.
export const session = reactive({ authenticated: null, version: '', mock: false })

// All calls are relative to the page URL, which lives under the secret base path.
export async function api(path, { method = 'GET', body, params } = {}) {
  let url = 'api/' + path
  if (params) {
    const q = new URLSearchParams()
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== null && v !== '') q.set(k, v)
    }
    const s = q.toString()
    if (s) url += '?' + s
  }
  const headers = { 'X-Requested-With': 'new-api-logs-checker' }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const res = await fetch(url, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
    credentials: 'same-origin',
    cache: 'no-store',
  })
  let data = {}
  try {
    data = await res.json()
  } catch {
    /* empty body */
  }
  if (res.status === 401 && path !== 'login') {
    session.authenticated = false
  }
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`)
  return data
}
