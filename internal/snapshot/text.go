package snapshot

import (
	"fmt"
	"html"
	"math"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// RenderText formats the snapshot as a Telegram message (HTML parse mode),
// laid out for a phone: a header line per group and three short lines per
// model. Same content and rules as the image: user-view rates, no channel
// names or costs. Long messages are split on line boundaries when sent.
func RenderText(tree *query.TreeResult, o Options) string {
	o = o.withDefaults()
	hl := o.Highlight
	esc := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, "📊 <b>%s</b> · %s\n", esc(o.title()), esc(tree.Range.Label))
	fmt.Fprintf(&b, "<i>%s – %s · 生成于 %s</i>\n", fmtTs(tree.Range.From), fmtTs(tree.Range.To), o.Now.In(timeutil.Loc).Format("01-02 15:04"))

	groups := selectGroups(tree, o)
	if len(groups) == 0 {
		b.WriteString("\n该时间段内没有数据\n")
	}
	// warn marks a value above its red threshold
	warn := func(v, th float64) string {
		if th > 0 && v >= 0 && v > th {
			return "⚠️"
		}
		return ""
	}
	rateLine := func(m metrics.Metrics) string {
		s := fmt.Sprintf("请求 %s · 报错 %s%s", humanInt(m.UReq), pct(m.UErrRate), warn(m.UErrRate, hl.ErrRate))
		if m.Stream > 0 {
			s += fmt.Sprintf(" · 中断 %s%s", pct(m.StreamErrRate), warn(m.StreamErrRate, hl.StreamErrRate))
		}
		return s
	}
	for _, g := range groups {
		m := g.Node.M
		fmt.Fprintf(&b, "\n━━━━━━━━━━━━\n<b>%s</b>  成功率 <b>%s</b>%s\n", esc(g.Name), pct(m.USuccRate), deltaPPText(m, g.Node.P))
		b.WriteString(rateLine(m) + "\n")
		for _, n := range g.Models {
			mm := n.M
			dot := "⚪"
			if hl.SuccRate > 0 && mm.USuccRate >= hl.SuccRate {
				dot = "🟢"
			}
			fmt.Fprintf(&b, "\n%s <b>%s</b>  %s%s\n", dot, esc(n.Name), pct(mm.USuccRate), deltaPPText(mm, n.P))
			b.WriteString(rateLine(mm) + "\n")
			var parts []string
			switch {
			case n.TokExcluded:
				parts = append(parts, "不统计 token")
			case mm.TokN > 0:
				parts = append(parts, fmt.Sprintf("0/小 %s%s / %s%s", pct(mm.ZeroRate), warn(mm.ZeroRate, hl.ZeroRate), pct(mm.SmallRate), warn(mm.SmallRate, hl.SmallRate)))
			}
			if mm.FlowStream >= 0 {
				flag := ""
				if n.SpeedFlag != "" {
					flag = "⚠️"
				}
				parts = append(parts, tps(mm.FlowStream)+" t/s"+flag)
			}
			if mm.Frt.Cnt > 0 {
				parts = append(parts, fmt.Sprintf("首字 %.1fs", mm.Frt.P90/1000))
			}
			if len(parts) > 0 {
				b.WriteString(strings.Join(parts, " · ") + "\n")
			}
		}
		if g.RestN > 0 {
			fmt.Fprintf(&b, "\n… 另有 %d 个模型未列出（共 %s 次请求）\n", g.RestN, humanInt(g.RestReq))
		}
	}
	note := fmt.Sprintf("用户视角：每个请求按重试后的最终结果计一次，用户错误和用户取消不计入。成功 = 未报错、未中断且输出 ≥ %d token", o.SmallTok)
	if hl.SuccRate > 0 {
		note += "；🟢 = 成功率 ≥ " + strings.TrimSuffix(fmt.Sprintf("%.1f", hl.SuccRate*100), ".0") + "%"
	}
	note += "；⚠️ = 超过阈值；首字为 P90"
	if tree.Prev != nil {
		note += "；↑↓ 较上期（百分点）"
	}
	fmt.Fprintf(&b, "\n<i>%s</i>", esc(note))
	return b.String()
}

// deltaPPText: change of the user success rate in percentage points.
func deltaPPText(m metrics.Metrics, p *metrics.Metrics) string {
	if p == nil || p.USuccRate < 0 || m.USuccRate < 0 {
		return ""
	}
	d := (m.USuccRate - p.USuccRate) * 100
	if math.Abs(d) < 0.1 {
		return ""
	}
	if d > 0 {
		return fmt.Sprintf(" ↑%.1f", d)
	}
	return fmt.Sprintf(" ↓%.1f", -d)
}
