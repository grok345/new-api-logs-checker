// Package report renders HTML email reports and runs their schedules.
package report

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Deps are the scheduler's collaborators.
type Deps struct {
	Store     *store.Store
	Engine    *query.Engine
	Settings  func() *settings.Settings
	SendEmail func(to []string, subject, html string) error
	// SendPhotos sends images to Telegram (chatIDs empty = the alert chats).
	SendPhotos func(chatIDs []string, photos [][]byte, caption string) error
	// SendText sends an HTML message to Telegram (chatIDs empty = the alert chats).
	SendText func(chatIDs []string, html string) error
	Notify   func(ctx context.Context, title, detail string)
	Log      *slog.Logger
	Now      func() time.Time
}

// Scheduler sends reports at their configured times.
type Scheduler struct {
	d        Deps
	mu       sync.Mutex
	attempts map[string]int // slot -> failed attempts
}

// New creates a Scheduler.
func New(d Deps) *Scheduler {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Scheduler{d: d, attempts: map[string]int{}}
}

const slotGrace = 15 * time.Minute

// Run checks schedules every 30 seconds.
func (s *Scheduler) Run(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

func (s *Scheduler) tick(ctx context.Context) {
	cfg := s.d.Settings()
	for _, r := range cfg.Reports {
		if !r.Enabled || len(r.Recipients) == 0 {
			continue
		}
		s.runSlots(ctx, r.ID, r.Name, r.Times, "邮件报表发送失败", func(slot string) error { return s.send(ctx, r, slot) })
	}
	for _, sn := range cfg.Snapshots {
		if !sn.Enabled {
			continue
		}
		s.runSlots(ctx, snapshotLogID(sn.ID), sn.Name, sn.Times, "Telegram 截图发送失败", func(slot string) error { return s.sendSnapshot(ctx, sn, slot) })
	}
}

// runSlots delivers every due, not yet delivered slot of a schedule (two
// attempts per slot; the second failure is notified).
func (s *Scheduler) runSlots(ctx context.Context, logID, name string, times []string, failTitle string, send func(slot string) error) {
	now := s.d.Now().In(timeutil.Loc)
	day := timeutil.StartOfDay(now)
	for _, hm := range times {
		m := timeutil.ParseHHMM(hm)
		if m < 0 {
			continue
		}
		at := day.Add(time.Duration(m) * time.Minute)
		if now.Before(at) || now.Sub(at) > slotGrace {
			continue
		}
		slot := at.Format("2006-01-02 15:04")
		if done, err := s.d.Store.ReportSlotDone(ctx, logID, slot); err != nil || done {
			continue
		}
		s.mu.Lock()
		n := s.attempts[logID+slot]
		s.mu.Unlock()
		if n >= 2 {
			continue
		}
		if err := send(slot); err != nil {
			s.mu.Lock()
			s.attempts[logID+slot] = n + 1
			s.mu.Unlock()
			if n+1 >= 2 && s.d.Notify != nil {
				s.d.Notify(ctx, failTitle, fmt.Sprintf("%s（%s）: %v", name, slot, err))
			}
		}
	}
}

// SendNow sends report id immediately (manual trigger from the UI).
func (s *Scheduler) SendNow(ctx context.Context, id string) error {
	for _, r := range s.d.Settings().Reports {
		if r.ID == id {
			if len(r.Recipients) == 0 {
				return fmt.Errorf("报表 %q 没有收件人", r.Name)
			}
			return s.send(ctx, r, "manual "+s.d.Now().In(timeutil.Loc).Format("2006-01-02 15:04:05"))
		}
	}
	return fmt.Errorf("报表不存在: %s", id)
}

func (s *Scheduler) send(ctx context.Context, r settings.Report, slot string) error {
	subject, html, err := s.Render(ctx, r)
	if err == nil {
		err = s.d.SendEmail(r.Recipients, subject, html)
	}
	l := store.ReportLog{Ts: s.d.Now().Unix(), ReportID: r.ID, Name: r.Name, Slot: slot, OK: err == nil, Recipients: strings.Join(r.Recipients, ",")}
	if err != nil {
		l.Error = err.Error()
		s.d.Log.Warn("report delivery failed", "report", r.Name, "err", err)
	} else {
		s.d.Log.Info("report sent", "report", r.Name, "slot", slot)
	}
	_ = s.d.Store.AddReportLog(ctx, l)
	return err
}

// ---------- rendering ----------

type row struct {
	Level     string
	Indent    int
	Name      string
	Note      string
	M         metrics.Metrics
	P         *metrics.Metrics
	SpeedFlag string // "slow" | "fast": flow speed outside the model's baseline
	SpeedRef  string
}

type groupView struct {
	Name   string
	M      metrics.Metrics
	P      *metrics.Metrics
	Rows   []row
	Errors []query.ErrGroup
	ErrTot int64
}

type view struct {
	Title       string
	RangeText   string
	Generated   string
	Groups      []groupView
	Detail      string
	Link        string
	Highlight   settings.Highlight
	SmallTok    int64
	FrtSlowSec  float64
	StreamSlow  int64
	NStreamSlow int64
	Empty       bool
}

// Render builds the subject and HTML body for report r.
func (s *Scheduler) Render(ctx context.Context, r settings.Report) (string, string, error) {
	cfg := s.d.Settings()
	tree, err := s.d.Engine.Tree(ctx, r.Range, r.Groups, true, query.TreeOptions{Mode: query.ModeChannel, Idle: query.IdleNone})
	if err != nil {
		return "", "", err
	}
	hl := cfg.Metrics.Highlight
	v := view{
		Title:       "new-api 渠道巡检报表",
		RangeText:   fmt.Sprintf("%s（%s – %s）", tree.Range.Label, fmtTs(tree.Range.From), fmtTs(tree.Range.To)),
		Generated:   s.d.Now().In(timeutil.Loc).Format("2006-01-02 15:04:05 MST"),
		Detail:      r.Detail,
		Highlight:   hl,
		SmallTok:    cfg.Metrics.SmallTokThreshold,
		FrtSlowSec:  float64(cfg.Metrics.FrtSlowMs) / 1000,
		StreamSlow:  cfg.Metrics.StreamSlowSec,
		NStreamSlow: cfg.Metrics.NonStreamSlowSec,
	}
	if r.IncludeLink && cfg.ConsoleURL != "" {
		v.Link = cfg.ConsoleURL
	}
	for _, g := range tree.Groups {
		gv := groupView{Name: g.Name, M: g.M, P: g.P}
		for _, vn := range g.Children {
			if r.Detail != "anomaly" {
				gv.Rows = append(gv.Rows, row{Level: "vendor", Name: vn.Name, M: vn.M, P: vn.P})
			}
			for _, cn := range vn.Children {
				note := channelNote(cn)
				if r.Detail != "anomaly" {
					gv.Rows = append(gv.Rows, row{Level: "channel", Indent: 1, Name: cn.Name, Note: note, M: cn.M, P: cn.P})
				}
				if r.Detail == "channel" {
					continue
				}
				for _, mn := range cn.Children {
					if r.Detail == "anomaly" {
						if !anomalous(mn.M, hl) && mn.SpeedFlag == "" {
							continue
						}
						gv.Rows = append(gv.Rows, modelRow(mn, vn.Name+" › "+cn.Name+" › "+mn.Name, 0, note))
						continue
					}
					gv.Rows = append(gv.Rows, modelRow(mn, mn.Name, 2, ""))
				}
			}
		}
		if g.Group != "" || g.Name != "" {
			er, err := s.d.Engine.Errors(ctx, query.ErrFilter{Range: r.Range, Groups: []string{g.Group}}, 5, 2)
			if err == nil {
				gv.Errors, gv.ErrTot = er.Relay, er.RelayTotal
			}
		}
		v.Groups = append(v.Groups, gv)
	}
	v.Empty = len(v.Groups) == 0
	var buf bytes.Buffer
	if err := tpl.Execute(&buf, v); err != nil {
		return "", "", err
	}
	subject := fmt.Sprintf("[巡检] %s · %s", r.Name, tree.Range.Label)
	if len(r.Groups) > 0 {
		subject += " · " + strings.Join(r.Groups, ",")
	}
	return subject, buf.String(), nil
}

func modelRow(n *query.Node, name string, indent int, note string) row {
	r := row{Level: "model", Indent: indent, Name: name, Note: note, M: n.M, P: n.P, SpeedFlag: n.SpeedFlag}
	if n.SpeedRef != nil {
		r.SpeedRef = fmt.Sprintf("基准 %.0f±%.0f", n.SpeedRef.Baseline, n.SpeedRef.Deviation)
	}
	return r
}

func channelNote(n *query.Node) string {
	switch {
	case n.Deleted:
		return "已删除"
	case n.Status == 2:
		return "手动禁用"
	case n.Status == 3:
		if n.StatusReason != "" {
			return "自动禁用：" + n.StatusReason
		}
		return "自动禁用"
	}
	return ""
}

func anomalous(m metrics.Metrics, h settings.Highlight) bool {
	return over(m.ErrRate, h.ErrRate) || over(m.ZeroRate, h.ZeroRate) || over(m.StreamErrRate, h.StreamErrRate) ||
		over(m.Frt.SlowRate, h.SlowRate) || over(m.Uts.SlowRate, h.SlowRate) || over(m.Utn.SlowRate, h.SlowRate)
}

func over(v, th float64) bool { return th > 0 && v >= 0 && v > th }

func fmtTs(ts int64) string { return time.Unix(ts, 0).In(timeutil.Loc).Format("01-02 15:04") }

var funcs = template.FuncMap{
	"pct": func(v float64) string {
		if v < 0 {
			return "—"
		}
		return fmt.Sprintf("%.1f%%", v*100)
	},
	"usd": func(v float64) string {
		switch {
		case v == 0:
			return "$0"
		case math.Abs(v) < 0.01:
			return fmt.Sprintf("$%.4f", v)
		case math.Abs(v) < 100:
			return fmt.Sprintf("$%.2f", v)
		}
		return fmt.Sprintf("$%.0f", v)
	},
	"usd4": func(v float64) string { return fmt.Sprintf("$%.4f", v) },
	"num":  func(v int64) string { return humanInt(v) },
	"sec": func(v float64) string {
		if v <= 0 {
			return "—"
		}
		return fmt.Sprintf("%.1fs", v)
	},
	"tps": func(v float64) string {
		switch {
		case v < 0:
			return "—"
		case v >= 100:
			return fmt.Sprintf("%.0f", v)
		}
		return fmt.Sprintf("%.1f", v)
	},
	"ms2s": func(v float64) string {
		if v <= 0 {
			return "—"
		}
		return fmt.Sprintf("%.1fs", v/1000)
	},
	"bad": func(v, th float64) bool { return over(v, th) },
	// healthy: rate at or below its threshold (error / stream interruption)
	"okBelow": func(v, th float64) bool { return th > 0 && v >= 0 && v <= th },
	// healthy: share at or above a target (large-token share)
	"okAtLeast": func(v, th float64) bool { return th > 0 && v >= 0 && v >= th },
	"delta": func(cur, prev float64) template.HTML {
		if prev <= 0 || cur < 0 {
			return ""
		}
		d := (cur - prev) / prev * 100
		if math.Abs(d) < 1 {
			return ""
		}
		color := "#888"
		arrow := "↑"
		if d < 0 {
			arrow = "↓"
		}
		return template.HTML(fmt.Sprintf(` <span style="color:%s;font-size:11px">%s%.0f%%</span>`, color, arrow, math.Abs(d)))
	},
	"deltaPP":   func(cur, prev float64) template.HTML { return deltaPP(cur, prev, false) }, // rates: higher = worse
	"deltaPPUp": func(cur, prev float64) template.HTML { return deltaPP(cur, prev, true) },  // success: higher = better
	// success rates: green at/above the target, never red
	"succOk": func(v, th float64) bool { return th > 0 && v >= th },
	"f64":    func(v int64) float64 { return float64(v) },
	"pad":    func(n int) template.HTML { return template.HTML(strings.Repeat("&nbsp;&nbsp;&nbsp;&nbsp;", n)) },
}

// deltaPP renders a change of a rate in percentage points.
func deltaPP(cur, prev float64, higherBetter bool) template.HTML {
	if cur < 0 || prev < 0 {
		return ""
	}
	d := (cur - prev) * 100
	if math.Abs(d) < 0.1 {
		return ""
	}
	arrow := "↑"
	if d < 0 {
		arrow = "↓"
	}
	color := "#c0392b"
	if (d < 0) != higherBetter {
		color = "#27ae60"
	}
	return template.HTML(fmt.Sprintf(` <span style="color:%s;font-size:11px">%s%.1fpp</span>`, color, arrow, math.Abs(d)))
}

func humanInt(v int64) string {
	s := fmt.Sprint(v)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

var tpl = template.Must(template.New("report").Funcs(funcs).Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>{{.Title}}</title></head>
<body style="margin:0;padding:16px;background:#f5f6f8;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC','Microsoft YaHei',sans-serif;color:#222">
<div style="max-width:1100px;margin:0 auto;background:#fff;border-radius:8px;padding:20px">
<h2 style="margin:0 0 4px">{{.Title}}</h2>
<div style="color:#666;font-size:13px;margin-bottom:16px">统计范围：{{.RangeText}} · 生成于 {{.Generated}}<br>
小 token &lt; {{.SmallTok}} · 首字慢 ≥ {{printf "%.0f" .FrtSlowSec}}s · 总耗时慢 ≥ {{.StreamSlow}}s（流式）/ {{.NStreamSlow}}s（非流式）· 流速 = 输出 token ÷ 总耗时（与 new-api 日志页一致）· 成功 = 未报错、流未中断且输出 ≥ {{.SmallTok}} token；用户成功率按用户请求计（重试后的最终结果，用户错误和用户取消不计入），渠道成功率按渠道尝试计 · 红色 = 报错率、流中断、0 / 小 token、慢请求超过阈值或偏离流速基准，绿色 = 健康（成功率达标，成功率不标红） · ↑↓ 为与上一周期对比</div>
{{if .Empty}}<p>该时间段内没有数据。</p>{{end}}
{{$hl := .Highlight}}{{$detail := .Detail}}
{{range .Groups}}
<h3 style="margin:20px 0 8px;border-left:4px solid #2080f0;padding-left:8px">分组 {{.Name}}</h3>
<table cellpadding="6" cellspacing="0" style="border-collapse:collapse;font-size:13px;margin-bottom:8px">
<tr style="background:#f0f4fa"><td>用户请求</td><td>用户成功率</td><td>渠道成功率</td><td>费用</td><td>报错率</td><td>0 / 小 token</td><td>流中断</td><td>流速</td><td>首字 P90</td><td>首字慢</td></tr>
<tr><td><b>{{num .M.UReq}}</b>{{if .P}}{{delta (f64 .M.UReq) (f64 .P.UReq)}}{{end}}</td>
<td{{if succOk .M.USuccRate $hl.SuccRate}} style="color:#18a058;font-weight:bold"{{end}}>{{pct .M.USuccRate}}{{if .P}}{{deltaPPUp .M.USuccRate .P.USuccRate}}{{end}}</td>
<td{{if succOk .M.SuccRate $hl.SuccRate}} style="color:#18a058"{{end}}>{{pct .M.SuccRate}}{{if .P}}{{deltaPPUp .M.SuccRate .P.SuccRate}}{{end}}</td>
<td><b>{{usd .M.Cost}}</b>{{if .P}}{{delta .M.Cost .P.Cost}}{{end}}</td>
<td{{if bad .M.ErrRate $hl.ErrRate}} style="color:#c0392b;font-weight:bold"{{else if okBelow .M.ErrRate $hl.ErrRate}} style="color:#18a058"{{end}}>{{pct .M.ErrRate}}{{if .P}}{{deltaPP .M.ErrRate .P.ErrRate}}{{end}}</td>
<td><span{{if bad .M.ZeroRate $hl.ZeroRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.ZeroRate}}</span>{{if .P}}{{deltaPP .M.ZeroRate .P.ZeroRate}}{{end}} / <span{{if bad .M.SmallRate $hl.SmallRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.SmallRate}}</span></td>
<td{{if bad .M.StreamErrRate $hl.StreamErrRate}} style="color:#c0392b;font-weight:bold"{{else if okBelow .M.StreamErrRate $hl.StreamErrRate}} style="color:#18a058"{{end}}>{{pct .M.StreamErrRate}}</td>
<td>{{tps .M.FlowStream}} t/s</td>
<td>{{ms2s .M.Frt.P90}}</td>
<td{{if bad .M.Frt.SlowRate $hl.SlowRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.Frt.SlowRate}}</td></tr>
</table>
{{if .Rows}}
<table cellpadding="5" cellspacing="0" style="border-collapse:collapse;font-size:12px;width:100%">
<tr style="background:#f0f4fa;text-align:left">
<th>{{if eq $detail "anomaly"}}异常项（供应商 › 渠道 › 模型）{{else}}供应商 / 渠道 / 模型{{end}}</th><th>请求</th><th>渠道成功率</th><th>费用</th><th>单次均费</th><th>报错率</th><th>0 / 小 tok</th><th>大tok</th><th>流中断</th><th>流速 t/s 流/非流</th><th>首字P90</th><th>首字慢</th><th>耗时P90 流/非流</th><th>慢 流/非流</th></tr>
{{range .Rows}}
<tr style="border-top:1px solid #eee{{if eq .Level "vendor"}};background:#fafafa;font-weight:bold{{end}}">
<td>{{pad .Indent}}{{.Name}}{{if .Note}} <span style="color:#c0392b;font-size:11px">[{{.Note}}]</span>{{end}}</td>
<td>{{num .M.Req}}</td>
<td{{if succOk .M.SuccRate $hl.SuccRate}} style="color:#18a058"{{end}}>{{pct .M.SuccRate}}{{if .P}}{{deltaPPUp .M.SuccRate .P.SuccRate}}{{end}}</td>
<td>{{usd .M.Cost}}{{if .P}}{{delta .M.Cost .P.Cost}}{{end}}</td>
<td>{{usd4 .M.AvgCost}}</td>
<td{{if bad .M.ErrRate $hl.ErrRate}} style="color:#c0392b;font-weight:bold"{{else if okBelow .M.ErrRate $hl.ErrRate}} style="color:#18a058"{{end}}>{{pct .M.ErrRate}}{{if .P}}{{deltaPP .M.ErrRate .P.ErrRate}}{{end}}</td>
<td><span{{if bad .M.ZeroRate $hl.ZeroRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.ZeroRate}}</span> / <span{{if bad .M.SmallRate $hl.SmallRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.SmallRate}}</span></td>
<td{{if okAtLeast .M.LargeRate $hl.LargeGood}} style="color:#18a058"{{end}}>{{pct .M.LargeRate}}</td>
<td{{if bad .M.StreamErrRate $hl.StreamErrRate}} style="color:#c0392b;font-weight:bold"{{else if okBelow .M.StreamErrRate $hl.StreamErrRate}} style="color:#18a058"{{end}}>{{pct .M.StreamErrRate}}</td>
<td{{if .SpeedFlag}} style="color:#c0392b;font-weight:bold" title="{{.SpeedRef}}"{{end}}>{{tps .M.FlowStream}} / {{tps .M.FlowNonStream}}{{if eq .SpeedFlag "slow"}} ↓偏慢{{else if eq .SpeedFlag "fast"}} ↑偏快{{end}}</td>
<td>{{ms2s .M.Frt.P90}}</td>
<td{{if bad .M.Frt.SlowRate $hl.SlowRate}} style="color:#c0392b;font-weight:bold"{{end}}>{{pct .M.Frt.SlowRate}}</td>
<td>{{sec .M.Uts.P90}} / {{sec .M.Utn.P90}}</td>
<td>{{pct .M.Uts.SlowRate}} / {{pct .M.Utn.SlowRate}}</td>
</tr>{{end}}
</table>{{else if eq $detail "anomaly"}}<p style="color:#27ae60;font-size:13px">没有超过阈值的异常项 ✓</p>{{end}}
{{if .Errors}}
<div style="margin-top:10px;font-size:12px"><b>Top 报错</b>（共 {{num .ErrTot}} 次）
<table cellpadding="4" cellspacing="0" style="border-collapse:collapse;font-size:12px;width:100%">
{{range .Errors}}<tr style="border-top:1px solid #eee"><td style="white-space:nowrap;vertical-align:top"><b>{{.Key}}</b> ×{{num .Cnt}}</td><td>{{range .Items}}<div>×{{num .Cnt}} {{if .Code}}[{{.Code}}] {{end}}{{.Text}}</div>{{end}}</td></tr>{{end}}
</table></div>{{end}}
{{end}}
{{if .Link}}<p style="margin-top:20px"><a href="{{.Link}}">打开控制台</a></p>{{end}}
<p style="color:#aaa;font-size:11px;margin-top:20px">由 new-api-logs-checker 自动发送</p>
</div></body></html>`))
