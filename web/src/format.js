// Display helpers. Rates are 0..1 and -1 means "no data".

export function pct(v, digits = 1) {
  if (v === undefined || v === null || v < 0) return '—'
  return (v * 100).toFixed(digits) + '%'
}

export function num(v) {
  if (v === undefined || v === null) return '—'
  return Number(v).toLocaleString('en-US')
}

export function usd(v) {
  if (v === undefined || v === null) return '—'
  if (v === 0) return '$0'
  const a = Math.abs(v)
  if (a < 0.01) return '$' + v.toFixed(4)
  if (a < 100) return '$' + v.toFixed(2)
  return '$' + Math.round(v).toLocaleString('en-US')
}

// fixed 4 decimals (average cost per call)
export function usd4(v) {
  if (v === undefined || v === null) return '—'
  return '$' + v.toFixed(4)
}

export function ms(v) {
  if (!v || v <= 0) return '—'
  return v >= 10000 ? (v / 1000).toFixed(0) + 's' : (v / 1000).toFixed(1) + 's'
}

export function sec(v) {
  if (!v || v <= 0) return '—'
  return v >= 100 ? v.toFixed(0) + 's' : v.toFixed(1) + 's'
}

export function ts(t, withDate = true) {
  if (!t) return '—'
  const d = new Date(t * 1000)
  const p = (n) => String(n).padStart(2, '0')
  const time = `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`
  return withDate ? `${p(d.getMonth() + 1)}-${p(d.getDate())} ${time}` : time
}

export function bytes(n) {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB']
  let i = 0
  while (n >= 1024 && i < u.length - 1) {
    n /= 1024
    i++
  }
  return n.toFixed(i ? 1 : 0) + ' ' + u[i]
}

export function duration(s) {
  if (s < 60) return s + ' 秒'
  if (s < 3600) return Math.round(s / 60) + ' 分钟'
  if (s < 86400) return (s / 3600).toFixed(1) + ' 小时'
  return (s / 86400).toFixed(1) + ' 天'
}

// Relative change of a count/amount: returns { text, cls } or null.
export function delta(cur, prev) {
  if (prev === undefined || prev === null || prev <= 0 || cur < 0) return null
  const d = ((cur - prev) / prev) * 100
  if (Math.abs(d) < 1) return null
  return { text: (d > 0 ? '↑' : '↓') + Math.abs(d).toFixed(0) + '%', cls: 'neutral' }
}

// Change of a rate in percentage points; higher = worse (red) unless
// higherBetter (success rate).
export function deltaPP(cur, prev, higherBetter = false) {
  if (cur === undefined || prev === undefined || cur === null || prev === null || cur < 0 || prev < 0) return null
  const d = (cur - prev) * 100
  if (Math.abs(d) < 0.1) return null
  return { text: (d > 0 ? '↑' : '↓') + Math.abs(d).toFixed(1), cls: d > 0 !== higherBetter ? 'up' : 'down' }
}

export const statusText = { 1: '启用', 2: '手动禁用', 3: '自动禁用' }

// tokens/second (-1 = no data)
export function tps(v) {
  if (v === undefined || v === null || v < 0) return '—'
  return v >= 100 ? Math.round(v).toString() : v.toFixed(1)
}
