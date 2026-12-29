// Package alert evaluates real-time alert rules against local minute
// aggregates (zero cost for the production database) and notifies Telegram.
package alert

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/collector"
	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/notify"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Deps are the engine's collaborators.
type Deps struct {
	Store        *store.Store
	Settings     func() *settings.Settings
	Status       func() collector.Status
	Channels     func(ctx context.Context) (map[int64]*store.Channel, error)
	SendTelegram func(html string) error // nil error = delivered
	Log          *slog.Logger
	Now          func() time.Time
}

// Engine evaluates alert rules.
type Engine struct {
	d Deps

	mu      sync.Mutex
	states  map[string]*store.AlertState
	pending []item // channel events waiting to be sent
}

// item is one alert line.
type item struct {
	Kind     string // rule id
	Resolved bool
	Title    string
	Subject  string
	Detail   string
}

// New creates an Engine.
func New(d Deps) *Engine {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Engine{d: d}
}

// Rule ids.
const (
	RuleErrRate   = "err_rate"
	RuleZeroTok   = "zero_tok"
	RuleSlowFrt   = "slow_frt"
	RuleStreamErr = "stream_err"
	RuleTraffic   = "traffic"
	RuleChannel   = "channel"
	RuleSystem    = "system"
	RuleBalance   = "balance"
)

var ruleTitle = map[string]string{
	RuleErrRate: "报错率过高", RuleZeroTok: "0 token 过多", RuleSlowFrt: "首字太慢", RuleStreamErr: "流异常中断",
	RuleTraffic: "流量中断", RuleChannel: "渠道状态", RuleSystem: "系统异常", RuleBalance: "供应商余额",
}

// Run evaluates rules every minute (at second ~20) and flushes channel events quickly.
func (e *Engine) Run(ctx context.Context) {
	if err := e.load(ctx); err != nil {
		e.d.Log.Warn("load alert state", "err", err)
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	lastEval := int64(0)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		now := e.d.Now()
		var items []item
		e.mu.Lock()
		items, e.pending = e.pending, nil
		e.mu.Unlock()
		minute := timeutil.FloorMinute(now.Unix())
		if minute != lastEval && now.Unix()-minute >= 20 {
			lastEval = minute
			more, err := e.Evaluate(ctx)
			if err != nil {
				e.d.Log.Warn("alert evaluation failed", "err", err)
			}
			items = append(items, more...)
		}
		if len(items) > 0 {
			e.deliver(ctx, items)
		}
	}
}

func (e *Engine) load(ctx context.Context) error {
	st, err := e.d.Store.LoadAlertStates(ctx)
	if err != nil {
		e.states = map[string]*store.AlertState{}
		return err
	}
	e.mu.Lock()
	e.states = st
	e.mu.Unlock()
	return nil
}

// OnBalance queues a vendor low-balance alert (low) or its recovery.
func (e *Engine) OnBalance(vendor string, low bool, detail string) {
	it := item{Kind: RuleBalance, Title: "供应商余额不足", Subject: vendor, Detail: detail}
	if !low {
		it.Resolved, it.Title = true, "供应商余额已恢复"
	}
	e.mu.Lock()
	e.pending = append(e.pending, it)
	e.mu.Unlock()
}

// OnChannelEvent queues channel auto-disable / recovery notifications.
func (e *Engine) OnChannelEvent(ev collector.ChannelEvent) {
	s := e.d.Settings()
	if !s.Alerts.ChannelDisabled || !groupsMatch(ev.Cur.Groups, s.Alerts.Groups) {
		return
	}
	cls := query.NewClassifier(s.Vendors)
	subject := fmt.Sprintf("%s › %s (#%d)", cls.Vendor(ev.Cur.ID, &ev.Cur), ev.Cur.Name, ev.Cur.ID)
	var it item
	switch {
	case ev.Cur.Status == 3 && ev.Prev.Status != 3:
		it = item{Kind: RuleChannel, Title: "渠道被自动禁用", Subject: subject}
		if ev.Cur.StatusReason != "" {
			it.Detail = "原因：" + ev.Cur.StatusReason
		}
		if len(ev.Cur.Groups) > 0 {
			it.Detail = strings.TrimSpace(it.Detail + "\n分组：" + strings.Join(ev.Cur.Groups, ","))
		}
	case ev.Prev.Status == 3 && ev.Cur.Status == 1:
		it = item{Kind: RuleChannel, Resolved: true, Title: "渠道已恢复启用", Subject: subject}
	default:
		return
	}
	e.mu.Lock()
	e.pending = append(e.pending, it)
	e.mu.Unlock()
}

// Notify sends an ad-hoc system notification (e.g. email delivery failure).
func (e *Engine) Notify(ctx context.Context, title, detail string) {
	s := e.d.Settings()
	if !s.Alerts.System {
		return
	}
	e.deliver(ctx, []item{{Kind: RuleSystem, Title: title, Detail: detail}})
}

func groupsMatch(chGroups, want []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, g := range chGroups {
		for _, w := range want {
			if g == w {
				return true
			}
		}
	}
	return false
}

type subjKey struct {
	Grp     string
	Channel int64
	Model   string
}

// Evaluate runs all windowed rules once and returns new / repeated / resolved items.
func (e *Engine) Evaluate(ctx context.Context) ([]item, error) {
	s := e.d.Settings()
	now := e.d.Now().Unix()
	to := timeutil.FloorMinute(now)
	cooldown := int64(s.Alerts.CooldownMin) * 60
	chans, err := e.d.Channels(ctx)
	if err != nil {
		return nil, err
	}
	cls := query.NewClassifier(s.Vendors)
	excl := query.NewGlobSet(s.Metrics.ZeroTokExclude)
	var out []item

	windows := map[int]map[subjKey]*metrics.Agg{}
	window := func(min int) (map[subjKey]*metrics.Agg, error) {
		if w, ok := windows[min]; ok {
			return w, nil
		}
		raw, err := e.d.Store.QueryAggMinutes(ctx, to-int64(min)*60, to, s.Alerts.Groups)
		if err != nil {
			return nil, err
		}
		w := map[subjKey]*metrics.Agg{}
		for k, a := range raw {
			if k.Channel == 0 {
				continue
			}
			sk := subjKey{k.Grp, k.Channel, k.Model}
			if w[sk] == nil {
				w[sk] = &metrics.Agg{}
			}
			w[sk].Add(a)
		}
		windows[min] = w
		return w, nil
	}
	subject := func(k subjKey) string {
		ch := chans[k.Channel]
		name := "#" + strconv.FormatInt(k.Channel, 10)
		if ch != nil {
			name = fmt.Sprintf("%s (#%d)", ch.Name, k.Channel)
		}
		parts := []string{k.Grp, cls.Vendor(k.Channel, ch), name}
		if k.Model != "" {
			parts = append(parts, k.Model)
		}
		return strings.Join(parts, " › ")
	}

	type evalRule struct {
		id    string
		rule  settings.Rule
		value func(k subjKey, a *metrics.Agg) (v float64, n int64, ok bool)
		unit  string
	}
	frtSlow := s.Metrics.FrtSlowMs
	rules := []evalRule{
		{RuleErrRate, s.Alerts.ErrRate, func(_ subjKey, a *metrics.Agg) (float64, int64, bool) {
			n := a.Ok + a.Err
			return ratio(a.Err, n), n, true
		}, "次请求"},
		{RuleZeroTok, s.Alerts.ZeroTok, func(k subjKey, a *metrics.Agg) (float64, int64, bool) {
			if excl.Match(k.Model) {
				return 0, 0, false
			}
			var n int64
			for _, c := range a.Tok {
				n += c
			}
			return ratio(a.Tok[0], n), n, true
		}, "次成功请求"},
		{RuleSlowFrt, s.Alerts.SlowFrt, func(_ subjKey, a *metrics.Agg) (float64, int64, bool) {
			var slow int64
			for i, c := range a.Frt {
				if i > 0 && metrics.FrtEdgesMs[i-1] >= frtSlow {
					slow += c
				}
			}
			return ratio(slow, a.FrtCnt), a.FrtCnt, true
		}, "次流式请求"},
		{RuleStreamErr, s.Alerts.StreamErr, func(_ subjKey, a *metrics.Agg) (float64, int64, bool) {
			return ratio(a.StreamErr, a.Stream), a.Stream, true
		}, "次流式请求"},
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	if e.states == nil {
		e.states = map[string]*store.AlertState{}
	}
	for _, r := range rules {
		if !r.rule.Enabled {
			continue
		}
		w, err := window(r.rule.WindowMin)
		if err != nil {
			return out, err
		}
		seen := map[string]bool{}
		for k, a := range w {
			v, n, ok := r.value(k, a)
			if !ok {
				continue
			}
			key := r.id + "|" + k.Grp + "|" + strconv.FormatInt(k.Channel, 10) + "|" + k.Model
			seen[key] = true
			firing := n >= r.rule.MinSamples && v > r.rule.Threshold
			detail := fmt.Sprintf("当前 %s（阈值 %s，近 %d 分钟 %d %s）", pct(v), pct(r.rule.Threshold), r.rule.WindowMin, n, r.unit)
			if r.id == RuleErrRate && firing {
				detail += e.topError(ctx, k, to-int64(r.rule.WindowMin)*60, to)
			}
			if r.id == RuleStreamErr && firing {
				detail += e.topStreamError(ctx, k, to-int64(r.rule.WindowMin)*60, to)
			}
			out = append(out, e.transition(ctx, key, r.id, firing, n >= r.rule.MinSamples, v, now, cooldown, subject(k), detail)...)
		}
		// subjects that disappeared from the window
		for key, st := range e.states {
			if !strings.HasPrefix(key, r.id+"|") || seen[key] || !st.Firing {
				continue
			}
			if now-st.Since > int64(3*r.rule.WindowMin)*60 {
				out = append(out, item{Kind: r.id, Resolved: true, Title: ruleTitle[r.id] + " · 已结束", Subject: st.Info, Detail: "窗口内已无请求"})
				delete(e.states, key)
				_ = e.d.Store.SaveAlertState(ctx, st, true)
			}
		}
	}

	if s.Alerts.Traffic.Enabled {
		out = append(out, e.evalTraffic(ctx, s, to, now, cooldown, subject)...)
	}
	if s.Alerts.System {
		out = append(out, e.evalSystem(ctx, s, now, cooldown)...)
	}
	return out, nil
}

// transition updates state for one subject and returns items to send.
// Caller holds e.mu.
func (e *Engine) transition(ctx context.Context, key, rule string, firing, enoughSamples bool, v float64, now, cooldown int64, subject, detail string) []item {
	st := e.states[key]
	switch {
	case firing && (st == nil || !st.Firing):
		st = &store.AlertState{Key: key, Firing: true, Since: now, LastSent: now, LastValue: v, Info: subject}
		e.states[key] = st
		_ = e.d.Store.SaveAlertState(ctx, st, false)
		return []item{{Kind: rule, Title: ruleTitle[rule], Subject: subject, Detail: detail}}
	case firing:
		st.LastValue = v
		if now-st.LastSent >= cooldown {
			st.LastSent = now
			_ = e.d.Store.SaveAlertState(ctx, st, false)
			return []item{{Kind: rule, Title: ruleTitle[rule] + fmt.Sprintf(" · 持续 %d 分钟", (now-st.Since)/60), Subject: subject, Detail: detail}}
		}
		_ = e.d.Store.SaveAlertState(ctx, st, false)
	case st != nil && st.Firing && enoughSamples:
		delete(e.states, key)
		_ = e.d.Store.SaveAlertState(ctx, st, true)
		return []item{{Kind: rule, Resolved: true, Title: ruleTitle[rule] + " · 已恢复", Subject: subject, Detail: detail}}
	}
	return nil
}

func (e *Engine) topError(ctx context.Context, k subjKey, from, to int64) string {
	rows, err := e.d.Store.QueryErrors(ctx, from, to, 0, store.ErrFilter{Groups: []string{k.Grp}, Channels: []int64{k.Channel}, Models: []string{k.Model}, Kind: "relay"})
	if err != nil || len(rows) == 0 {
		return ""
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Cnt > rows[j].Cnt })
	r := rows[0]
	return fmt.Sprintf("\nTop 报错：%d ×%d %s", r.Status, r.Cnt, truncate(r.Text, 160))
}

func (e *Engine) topStreamError(ctx context.Context, k subjKey, from, to int64) string {
	rows, err := e.d.Store.QueryErrors(ctx, from, to, 0, store.ErrFilter{Groups: []string{k.Grp}, Channels: []int64{k.Channel}, Models: []string{k.Model}, Kind: "stream"})
	if err != nil || len(rows) == 0 {
		return ""
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Cnt > rows[j].Cnt })
	r := rows[0]
	return fmt.Sprintf("\nTop 原因：%s ×%d %s", r.Code, r.Cnt, truncate(r.Text, 160))
}

func (e *Engine) evalTraffic(ctx context.Context, s *settings.Settings, to, now, cooldown int64, subject func(subjKey) string) []item {
	t := s.Alerts.Traffic
	silentFrom := to - int64(t.SilentMin)*60
	base, err := e.d.Store.QueryAggMinutes(ctx, silentFrom-int64(t.BaselineMin)*60, silentFrom, s.Alerts.Groups)
	if err != nil {
		return nil
	}
	recent, err := e.d.Store.QueryAggMinutes(ctx, silentFrom, to, s.Alerts.Groups)
	if err != nil {
		return nil
	}
	sum := func(m map[store.Key]*metrics.Agg) map[subjKey]int64 {
		out := map[subjKey]int64{}
		for k, a := range m {
			if k.Channel != 0 {
				out[subjKey{k.Grp, k.Channel, ""}] += a.Ok + a.Err
			}
		}
		return out
	}
	b, r := sum(base), sum(recent)
	var out []item
	seen := map[string]bool{}
	for k, n := range b {
		rpm := float64(n) / float64(t.BaselineMin)
		if rpm < t.MinRPM {
			continue
		}
		key := RuleTraffic + "|" + k.Grp + "|" + strconv.FormatInt(k.Channel, 10) + "|"
		seen[key] = true
		firing := r[k] == 0
		detail := fmt.Sprintf("近 %d 分钟 0 次请求（之前 %d 分钟平均 %.1f 次/分钟）", t.SilentMin, t.BaselineMin, rpm)
		out = append(out, e.transition(ctx, key, RuleTraffic, firing, r[k] > 0, 0, now, cooldown, subject(k), detail)...)
	}
	for key, st := range e.states {
		if strings.HasPrefix(key, RuleTraffic+"|") && !seen[key] && st.Firing {
			delete(e.states, key)
			_ = e.d.Store.SaveAlertState(ctx, st, true)
		}
	}
	return out
}

func (e *Engine) evalSystem(ctx context.Context, s *settings.Settings, now, cooldown int64) []item {
	st := e.d.Status()
	var out []item
	lagDetail := fmt.Sprintf("数据延迟 %d 秒（阈值 %d 秒）", st.LagSec, s.Alerts.SystemLagSec)
	if st.LastError != "" {
		lagDetail += "\n最近错误：" + truncate(st.LastError, 300)
	}
	lagFiring := st.LagSec > int64(s.Alerts.SystemLagSec)
	out = append(out, e.transition(ctx, RuleSystem+"|lag", RuleSystem, lagFiring, true, float64(st.LagSec), now, cooldown, "采集器", lagDetail)...)

	h := st.Health
	checks := []struct {
		key, name string
		firing    bool
		enough    bool
		detail    string
	}{
		{"frt", "首字耗时字段（other.frt）", h.Stream >= 50 && h.FrtRate >= 0 && h.FrtRate < 0.5, h.Stream >= 50,
			fmt.Sprintf("近 1 小时流式请求 %d 次，frt 解析成功率 %s", h.Stream, pct(h.FrtRate))},
		{"status", "报错状态码（other.status_code）", h.Errors >= 20 && h.StatusRate >= 0 && h.StatusRate < 0.5, h.Errors >= 20,
			fmt.Sprintf("近 1 小时报错 %d 次，状态码解析成功率 %s", h.Errors, pct(h.StatusRate))},
		{"json", "日志 other 字段 JSON", h.Rows >= 50 && h.JSONRate >= 0 && h.JSONRate < 0.9, h.Rows >= 50,
			fmt.Sprintf("近 1 小时 %d 行，JSON 解析成功率 %s", h.Rows, pct(h.JSONRate))},
	}
	for _, c := range checks {
		detail := c.detail + "\nnew-api 升级后字段格式可能有变化，请检查。"
		out = append(out, e.transition(ctx, RuleSystem+"|parse_"+c.key, RuleSystem, c.firing, c.enough, 0, now, cooldown, "解析健康 · "+c.name, detail)...)
	}
	return out
}

// deliver sends items as one Telegram message and records them.
func (e *Engine) deliver(ctx context.Context, items []item) {
	if len(items) == 0 {
		return
	}
	s := e.d.Settings()
	var b strings.Builder
	fmt.Fprintf(&b, "<b>new-api-logs-checker</b> · %s\n", e.d.Now().In(timeutil.Loc).Format("01-02 15:04"))
	for _, it := range items {
		icon := "🔴"
		if it.Resolved {
			icon = "✅"
		}
		b.WriteString("\n" + icon + " <b>" + notify.EscapeHTML(it.Title) + "</b>")
		if it.Subject != "" {
			b.WriteString("\n" + notify.EscapeHTML(it.Subject))
		}
		if it.Detail != "" {
			b.WriteString("\n" + notify.EscapeHTML(it.Detail))
		}
		b.WriteString("\n")
	}
	if s.ConsoleURL != "" {
		b.WriteString("\n" + notify.EscapeHTML(s.ConsoleURL))
	}
	var sendErr error
	if !s.Telegram.Enabled {
		sendErr = fmt.Errorf("Telegram 告警未启用")
	} else {
		sendErr = e.d.SendTelegram(b.String())
	}
	errText := ""
	if sendErr != nil {
		errText = sendErr.Error()
		if s.Telegram.Enabled {
			e.d.Log.Warn("telegram delivery failed", "err", sendErr)
		}
	}
	now := e.d.Now().Unix()
	for _, it := range items {
		kind := it.Kind
		if it.Resolved {
			kind += ":resolved"
		}
		_ = e.d.Store.AddAlertLog(ctx, store.AlertLog{Ts: now, Kind: kind, Title: it.Title,
			Body: strings.TrimSpace(it.Subject + "\n" + it.Detail), Sent: sendErr == nil, Error: errText})
	}
}

func ratio(n, d int64) float64 {
	if d <= 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func pct(v float64) string {
	if v < 0 {
		return "—"
	}
	return strconv.FormatFloat(v*100, 'f', 1, 64) + "%"
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
