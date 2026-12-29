// Bucket labels for the fixed histograms (see internal/metrics).

export function edgeLabels(edges, unit, scale = 1) {
  const f = (v) => {
    const x = v / scale
    return (Number.isInteger(x) ? x : x.toFixed(1)) + unit
  }
  const out = ['<' + f(edges[0])]
  for (let i = 1; i < edges.length; i++) out.push(`${f(edges[i - 1])}–${f(edges[i])}`)
  out.push('≥' + f(edges[edges.length - 1]))
  return out
}

export const tokLabels = (() => {
  const out = ['0', '1–99']
  for (let i = 2; i <= 20; i++) out.push(`${(i - 1) * 100}–${i * 100 - 1}`)
  out.push('2000–3999', '4000–7999', '8000–15999', '≥16000')
  return out
})()

// Index of the first bucket whose lower bound >= threshold.
export function slowIndex(edges, threshold) {
  const i = edges.indexOf(threshold)
  return i < 0 ? -1 : i + 1
}
