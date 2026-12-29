// Package settings holds the runtime-editable configuration (stored as JSON in
// the local SQLite database) together with defaults and validation.
package settings

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
)

// Settings is everything editable from the settings page.
type Settings struct {
	Collect   Collect        `json:"collect"`
	Retention Retention      `json:"retention"`
	Metrics   MetricSettings `json:"metrics"`
	Vendors   []VendorRule   `json:"vendors"`
	// VendorAccounts: API endpoints, keys and balance queries of vendors.
	VendorAccounts []VendorAccount `json:"vendor_accounts"`
	SMTP           SMTP            `json:"smtp"`
	Reports        []Report        `json:"reports"`
	Telegram       Telegram        `json:"telegram"`
	Snapshots      []Snapshot      `json:"snapshots"`
	Alerts         Alerts          `json:"alerts"`
	// ConsoleURL is optionally included in emails / alerts (contains the secret path!).
	ConsoleURL string `json:"console_url"`
}

// Collect configures the collector.
type Collect struct {
	Groups          []string `json:"groups"`            // empty = all groups
	PollIntervalSec int      `json:"poll_interval_sec"` // live polling interval
	BatchSize       int      `json:"batch_size"`
	BackfillHours   int      `json:"backfill_hours"` // phase 1, runs any time
	BackfillDays    int      `json:"backfill_days"`  // phase 2 target, runs only off-peak
	OffpeakStart    string   `json:"offpeak_start"`  // "HH:MM" local time
	OffpeakEnd      string   `json:"offpeak_end"`
}

// Retention configures how long local aggregates are kept.
type Retention struct {
	MinuteDays int `json:"minute_days"`
	HourDays   int `json:"hour_days"`
	ErrorDays  int `json:"error_days"`
}

// MetricSettings configures derived metrics and highlighting.
type MetricSettings struct {
	SmallTokThreshold int64     `json:"small_tok_threshold"`
	FrtSlowMs         int64     `json:"frt_slow_ms"`
	StreamSlowSec     int64     `json:"stream_slow_sec"`
	NonStreamSlowSec  int64     `json:"non_stream_slow_sec"`
	QuotaPerUnit      float64   `json:"quota_per_unit"`
	ZeroTokExclude    []string  `json:"zero_tok_exclude"` // glob patterns of models excluded from token stats
	Highlight         Highlight `json:"highlight"`
	// Per-model flow-speed baselines: a model whose streaming flow speed is
	// outside baseline ± deviation (with enough samples) is flagged red.
	SpeedBaselines  []SpeedBaseline `json:"speed_baselines"`
	SpeedMinSamples int64           `json:"speed_min_samples"`
	// ModelMerge folds alias suffixes (e.g. "-1") in the by-model view.
	ModelMerge ModelMerge `json:"model_merge"`
	// UserErrorStatus: final errors with these HTTP statuses were caused by
	// the request itself (bad parameters, context too long …); the user
	// success rate lists them separately instead of counting them as failures.
	UserErrorStatus []int `json:"user_error_status"`
}

// ModelMerge configures how model names are merged in the by-model view:
// a trailing match of one of Suffixes (regular expressions) is removed when
// the remaining name still contains a digit (so "gpt-4" never becomes "gpt").
type ModelMerge struct {
	Enabled  bool     `json:"enabled"`
	Suffixes []string `json:"suffixes"` // regular expressions, matched at the end of the name
	Exclude  []string `json:"exclude"`  // glob patterns never merged
}

// SpeedBaseline is the expected streaming flow speed of models matching Pattern.
type SpeedBaseline struct {
	Pattern   string  `json:"pattern"`   // glob on the requested model name
	Baseline  float64 `json:"baseline"`  // tokens/s
	Deviation float64 `json:"deviation"` // allowed ± tokens/s
}

// Highlight thresholds (0..1). Error / zero-token / small-token / slow /
// stream-interruption rates above their threshold are red; error and
// stream-interruption rates at or below it are green (healthy). A
// large-token share >= LargeGood is green. Success rates >= SuccRate are
// green (never red).
type Highlight struct {
	SuccRate      float64 `json:"succ_rate"` // 0 disables
	SmallRate     float64 `json:"small_rate"`
	ErrRate       float64 `json:"err_rate"`
	ZeroRate      float64 `json:"zero_rate"`
	SlowRate      float64 `json:"slow_rate"`
	StreamErrRate float64 `json:"stream_err_rate"`
	LargeGood     float64 `json:"large_good"` // 0 disables
}

// VendorRule maps channels to a vendor.
type VendorRule struct {
	Vendor   string   `json:"vendor"`
	Type     string   `json:"type"`               // "name_contains" | "tag_equals"
	Keywords []string `json:"keywords,omitempty"` // name_contains
	Value    string   `json:"value,omitempty"`    // tag_equals
}

// Balance query types of vendor accounts.
const (
	BalanceNewAPI      = "newapi"  // new-api / one-api and compatible relays
	BalanceSub2API     = "sub2api" // sub2api relays (GET /v1/usage with an API key)
	BalanceOpenRouter  = "openrouter"
	BalanceDeepSeek    = "deepseek"
	BalanceSiliconFlow = "siliconflow"
	BalanceMoonshot    = "moonshot"
	BalanceNone        = "none"
)

// ValidBalanceTypes lists the accepted balance query types.
var ValidBalanceTypes = []string{BalanceNewAPI, BalanceSub2API, BalanceOpenRouter, BalanceDeepSeek, BalanceSiliconFlow, BalanceMoonshot, BalanceNone}

// VendorAccount is a vendor's API endpoint, keys and balance query.
// AccessToken and the keys are encrypted at rest and masked in the UI.
type VendorAccount struct {
	ID          string `json:"id"`
	Vendor      string `json:"vendor"` // vendor name, as in the vendor rules
	BalanceType string `json:"balance_type"`
	BaseURL     string `json:"base_url"`
	// new-api account balance (/api/user/self): user id + system access token
	UserID       string      `json:"user_id"`
	AccessToken  string      `json:"access_token"`
	QuotaPerUnit float64     `json:"quota_per_unit"` // new-api: quota per 1 USD (default 500000)
	LowBalance   float64     `json:"low_balance"`    // Telegram alert below this amount (0 = off)
	Proxy        string      `json:"proxy"`
	Note         string      `json:"note"`
	Keys         []VendorKey `json:"keys"`
}

// VendorKey is one API key of a vendor account.
type VendorKey struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Key  string `json:"key"`  // encrypted; masked in the UI
	Hint string `json:"hint"` // e.g. "sk-ab…wxyz", derived when saved
	// Channels: new-api channel ids configured with this key; the dashboard
	// shows the key's remaining quota next to them.
	Channels []int64 `json:"channels"`
}

// SMTP server settings.
type SMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"` // "ssl" | "starttls" | "none"
	Username string `json:"username"`
	Password string `json:"password"` // encrypted at rest
	From     string `json:"from"`
	FromName string `json:"from_name"`
}

// Report is one scheduled email report.
type Report struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Enabled     bool     `json:"enabled"`
	Times       []string `json:"times"` // "HH:MM" local time
	Range       string   `json:"range"` // see query range names
	Groups      []string `json:"groups"`
	Recipients  []string `json:"recipients"`
	Detail      string   `json:"detail"` // "channel" | "model" | "anomaly"
	IncludeLink bool     `json:"include_link"`
}

// Snapshot is a scheduled image of the by-model view sent to Telegram. It
// never shows channel names or costs.
type Snapshot struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Enabled    bool     `json:"enabled"`
	Times      []string `json:"times"` // "HH:MM" local time
	Range      string   `json:"range"`
	Groups     []string `json:"groups"`      // empty = all
	ChatIDs    []string `json:"chat_ids"`    // empty = the Telegram alert chats
	MaxModels  int      `json:"max_models"`  // per group, most requested first
	HideGroups bool     `json:"hide_groups"` // "分组 1", "分组 2" … instead of names
	Format     string   `json:"format"`      // SnapshotImage | SnapshotText
}

// Snapshot formats.
const (
	SnapshotImage = "image" // PNG pages (album when long)
	SnapshotText  = "text"  // Telegram HTML message
)

// Telegram bot settings.
type Telegram struct {
	Enabled  bool     `json:"enabled"`
	BotToken string   `json:"bot_token"` // encrypted at rest
	ChatIDs  []string `json:"chat_ids"`
	Proxy    string   `json:"proxy"`
}

// Rule is a windowed threshold alert rule.
type Rule struct {
	Enabled    bool    `json:"enabled"`
	WindowMin  int     `json:"window_min"`
	Threshold  float64 `json:"threshold"`
	MinSamples int64   `json:"min_samples"`
}

// TrafficRule detects channels that suddenly stop receiving traffic.
type TrafficRule struct {
	Enabled     bool    `json:"enabled"`
	BaselineMin int     `json:"baseline_min"`
	MinRPM      float64 `json:"min_rpm"`
	SilentMin   int     `json:"silent_min"`
}

// Alerts configures the real-time alert engine.
type Alerts struct {
	Groups          []string    `json:"groups"` // empty = all
	CooldownMin     int         `json:"cooldown_min"`
	ErrRate         Rule        `json:"err_rate"`
	ZeroTok         Rule        `json:"zero_tok"`
	SlowFrt         Rule        `json:"slow_frt"`
	StreamErr       Rule        `json:"stream_err"`
	ChannelDisabled bool        `json:"channel_disabled"`
	Traffic         TrafficRule `json:"traffic"`
	System          bool        `json:"system"`
	SystemLagSec    int         `json:"system_lag_sec"`
}

// Default returns the built-in defaults. No vendor names are shipped.
func Default() *Settings {
	return &Settings{
		Collect: Collect{
			PollIntervalSec: 10, BatchSize: 2000,
			BackfillHours: 48, BackfillDays: 14,
			OffpeakStart: "02:00", OffpeakEnd: "07:00",
		},
		Retention: Retention{MinuteDays: 3, HourDays: 90, ErrorDays: 30},
		Metrics: MetricSettings{
			SmallTokThreshold: 800, FrtSlowMs: 10000, StreamSlowSec: 60, NonStreamSlowSec: 30,
			QuotaPerUnit:    500000,
			ZeroTokExclude:  []string{"*embed*", "*image*", "*tts*", "*whisper*", "dall-e*", "*moderation*", "*rerank*", "mj_*", "*video*"},
			Highlight:       Highlight{SuccRate: 0.80, SmallRate: 0.05, ErrRate: 0.05, ZeroRate: 0.03, SlowRate: 0.20, StreamErrRate: 0.05, LargeGood: 0.80},
			SpeedBaselines:  []SpeedBaseline{},
			SpeedMinSamples: 20,
			ModelMerge:      ModelMerge{Enabled: true, Suffixes: []string{"-[0-9]$"}, Exclude: []string{}},
			UserErrorStatus: []int{400, 413},
		},
		Vendors:        []VendorRule{},
		VendorAccounts: []VendorAccount{},
		SMTP:           SMTP{Port: 465, Security: "ssl"},
		Reports: []Report{
			{ID: "daily-yesterday", Name: "昨日全天报表", Enabled: false, Times: []string{"09:00"}, Range: "yesterday", Detail: "model"},
			{ID: "daily-today", Name: "今日报表", Enabled: false, Times: []string{"21:00"}, Range: "today", Detail: "model"},
		},
		Telegram:  Telegram{},
		Snapshots: []Snapshot{},
		Alerts: Alerts{
			CooldownMin:     30,
			ErrRate:         Rule{Enabled: true, WindowMin: 5, Threshold: 0.30, MinSamples: 20},
			ZeroTok:         Rule{Enabled: true, WindowMin: 5, Threshold: 0.20, MinSamples: 20},
			SlowFrt:         Rule{Enabled: true, WindowMin: 10, Threshold: 0.50, MinSamples: 20},
			StreamErr:       Rule{Enabled: true, WindowMin: 10, Threshold: 0.10, MinSamples: 20},
			ChannelDisabled: true,
			Traffic:         TrafficRule{Enabled: false, BaselineMin: 60, MinRPM: 5, SilentMin: 10},
			System:          true,
			SystemLagSec:    180,
		},
	}
}

var hhmm = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)

// ValidHHMM reports whether s is "HH:MM".
func ValidHHMM(s string) bool { return hhmm.MatchString(s) }

// ValidRanges lists accepted report range names.
var ValidRanges = map[string]bool{"15m": true, "1h": true, "4h": true, "12h": true, "24h": true, "today": true, "yesterday": true, "7d": true}

// Validate checks s and fills zero values with defaults where sensible.
func (s *Settings) Validate() error {
	d := Default()
	c := &s.Collect
	if c.PollIntervalSec < 2 || c.PollIntervalSec > 300 {
		return fmt.Errorf("采集轮询间隔需在 2–300 秒之间")
	}
	if c.BatchSize < 100 || c.BatchSize > 10000 {
		return fmt.Errorf("每批行数需在 100–10000 之间")
	}
	if c.BackfillHours < 0 || c.BackfillHours > 24*7 {
		return fmt.Errorf("第一阶段回填小时数需在 0–168 之间")
	}
	if c.BackfillDays < 0 || c.BackfillDays > 90 {
		return fmt.Errorf("回填天数需在 0–90 之间")
	}
	if !ValidHHMM(c.OffpeakStart) || !ValidHHMM(c.OffpeakEnd) {
		return fmt.Errorf("低峰时段格式应为 HH:MM")
	}
	c.Groups = cleanList(c.Groups)

	r := &s.Retention
	if r.MinuteDays < 2 || r.MinuteDays > 14 {
		return fmt.Errorf("分钟数据保留天数需在 2–14 之间")
	}
	if r.HourDays < 7 || r.HourDays > 400 {
		return fmt.Errorf("小时数据保留天数需在 7–400 之间")
	}
	if r.ErrorDays < 1 || r.ErrorDays > 400 {
		return fmt.Errorf("报错样本保留天数需在 1–400 之间")
	}

	m := &s.Metrics
	if !metrics.ValidTokThreshold(m.SmallTokThreshold) {
		return fmt.Errorf("小 token 阈值需为 100–2000 之间 100 的整数倍")
	}
	if !metrics.ValidEdge(m.FrtSlowMs, metrics.FrtEdgesMs) {
		return fmt.Errorf("首字慢阈值必须是桶边界之一：%v ms", metrics.FrtEdgesMs)
	}
	if !metrics.ValidEdge(m.StreamSlowSec, metrics.UTEdgesSec) || !metrics.ValidEdge(m.NonStreamSlowSec, metrics.UTEdgesSec) {
		return fmt.Errorf("总耗时慢阈值必须是桶边界之一：%v s", metrics.UTEdgesSec)
	}
	if m.QuotaPerUnit <= 0 {
		m.QuotaPerUnit = d.Metrics.QuotaPerUnit
	}
	m.ZeroTokExclude = cleanList(m.ZeroTokExclude)
	for _, v := range []float64{m.Highlight.ErrRate, m.Highlight.ZeroRate, m.Highlight.SlowRate, m.Highlight.StreamErrRate, m.Highlight.LargeGood, m.Highlight.SuccRate, m.Highlight.SmallRate} {
		if v < 0 || v > 1 {
			return fmt.Errorf("高亮阈值需在 0–100%% 之间")
		}
	}
	if m.SpeedMinSamples < 1 {
		m.SpeedMinSamples = d.Metrics.SpeedMinSamples
	}
	bl := m.SpeedBaselines[:0]
	for _, b := range m.SpeedBaselines {
		b.Pattern = strings.TrimSpace(b.Pattern)
		if b.Pattern == "" {
			continue
		}
		if b.Baseline <= 0 || b.Deviation < 0 {
			return fmt.Errorf("流速基准 %q：基准值需 > 0，偏差需 ≥ 0", b.Pattern)
		}
		bl = append(bl, b)
	}
	m.SpeedBaselines = bl
	ues := []int{}
	for _, st := range m.UserErrorStatus {
		if !slices.Contains(metrics.UserErrStatusOptions, st) {
			return fmt.Errorf("用户错误状态码只能从 %v 中选择", metrics.UserErrStatusOptions)
		}
		if !slices.Contains(ues, st) {
			ues = append(ues, st)
		}
	}
	slices.Sort(ues)
	m.UserErrorStatus = ues
	m.ModelMerge.Suffixes = cleanList(m.ModelMerge.Suffixes)
	m.ModelMerge.Exclude = cleanList(m.ModelMerge.Exclude)
	for _, re := range m.ModelMerge.Suffixes {
		if _, err := regexp.Compile(re); err != nil {
			return fmt.Errorf("模型名合并规则 %q 不是有效的正则表达式: %v", re, err)
		}
	}

	vendors := s.Vendors[:0]
	for _, v := range s.Vendors {
		v.Vendor = strings.TrimSpace(v.Vendor)
		if v.Vendor == "" {
			continue
		}
		switch v.Type {
		case "", "name_contains":
			v.Type = "name_contains"
			v.Keywords = cleanList(v.Keywords)
			v.Value = ""
			if len(v.Keywords) == 0 {
				return fmt.Errorf("供应商 %q 至少需要一个关键字", v.Vendor)
			}
		case "tag_equals":
			v.Value = strings.TrimSpace(v.Value)
			v.Keywords = nil
			if v.Value == "" {
				return fmt.Errorf("供应商 %q 的 tag 不能为空", v.Vendor)
			}
		default:
			return fmt.Errorf("未知的规则类型 %q", v.Type)
		}
		vendors = append(vendors, v)
	}
	s.Vendors = vendors

	if err := s.validateAccounts(); err != nil {
		return err
	}

	switch s.SMTP.Security {
	case "ssl", "starttls", "none":
	case "":
		s.SMTP.Security = "ssl"
	default:
		return fmt.Errorf("SMTP 加密方式只能是 ssl / starttls / none")
	}

	ids := map[string]bool{}
	for i := range s.Reports {
		rp := &s.Reports[i]
		rp.ID = strings.TrimSpace(rp.ID)
		if rp.ID == "" {
			rp.ID = fmt.Sprintf("report-%d", i+1)
		}
		if ids[rp.ID] {
			return fmt.Errorf("报表 ID 重复：%s", rp.ID)
		}
		ids[rp.ID] = true
		rp.Times = cleanList(rp.Times)
		for _, t := range rp.Times {
			if !ValidHHMM(t) {
				return fmt.Errorf("报表 %q 的发送时间格式错误：%s", rp.Name, t)
			}
		}
		if !ValidRanges[rp.Range] {
			return fmt.Errorf("报表 %q 的时间段无效：%s", rp.Name, rp.Range)
		}
		switch rp.Detail {
		case "channel", "model", "anomaly":
		default:
			rp.Detail = "model"
		}
		rp.Groups = cleanList(rp.Groups)
		rp.Recipients = cleanList(rp.Recipients)
		if rp.Enabled && len(rp.Recipients) == 0 {
			return fmt.Errorf("报表 %q 已启用但没有收件人", rp.Name)
		}
	}

	if s.Snapshots == nil {
		s.Snapshots = []Snapshot{}
	}
	for i := range s.Snapshots {
		sn := &s.Snapshots[i]
		sn.ID = strings.TrimSpace(sn.ID)
		if sn.ID == "" {
			sn.ID = fmt.Sprintf("snapshot-%d", i+1)
		}
		if ids["tg:"+sn.ID] {
			return fmt.Errorf("截图任务 ID 重复：%s", sn.ID)
		}
		ids["tg:"+sn.ID] = true
		sn.Name = strings.TrimSpace(sn.Name)
		if sn.Name == "" {
			sn.Name = "定时截图"
		}
		sn.Times = cleanList(sn.Times)
		for _, t := range sn.Times {
			if !ValidHHMM(t) {
				return fmt.Errorf("截图任务 %q 的发送时间格式错误：%s", sn.Name, t)
			}
		}
		if !ValidRanges[sn.Range] {
			return fmt.Errorf("截图任务 %q 的时间段无效：%s", sn.Name, sn.Range)
		}
		sn.Groups = cleanList(sn.Groups)
		sn.ChatIDs = cleanList(sn.ChatIDs)
		if sn.MaxModels <= 0 || sn.MaxModels > 100 {
			sn.MaxModels = 30
		}
		switch sn.Format {
		case SnapshotImage, SnapshotText:
		case "":
			sn.Format = SnapshotImage
		default:
			return fmt.Errorf("截图任务 %q 的发送形式无效：%s", sn.Name, sn.Format)
		}
	}

	s.Telegram.ChatIDs = cleanList(s.Telegram.ChatIDs)
	s.Telegram.Proxy = strings.TrimSpace(s.Telegram.Proxy)

	a := &s.Alerts
	a.Groups = cleanList(a.Groups)
	if a.CooldownMin < 1 {
		a.CooldownMin = d.Alerts.CooldownMin
	}
	for _, r := range []*Rule{&a.ErrRate, &a.ZeroTok, &a.SlowFrt, &a.StreamErr} {
		if r.WindowMin < 1 || r.WindowMin > 120 {
			return fmt.Errorf("告警窗口需在 1–120 分钟之间")
		}
		if r.Threshold <= 0 || r.Threshold > 1 {
			return fmt.Errorf("告警阈值需在 0–1 之间（比例）")
		}
		if r.MinSamples < 1 {
			r.MinSamples = 1
		}
	}
	if a.Traffic.BaselineMin < 10 {
		a.Traffic.BaselineMin = d.Alerts.Traffic.BaselineMin
	}
	if a.Traffic.SilentMin < 1 {
		a.Traffic.SilentMin = d.Alerts.Traffic.SilentMin
	}
	if a.SystemLagSec < 30 {
		a.SystemLagSec = d.Alerts.SystemLagSec
	}
	s.ConsoleURL = strings.TrimSpace(s.ConsoleURL)
	return nil
}

// Thresholds converts metric settings into metrics.Thresholds.
func (s *Settings) Thresholds() metrics.Thresholds {
	return metrics.Thresholds{
		SmallTok:       s.Metrics.SmallTokThreshold,
		FrtSlowMs:      s.Metrics.FrtSlowMs,
		StreamSlowSec:  s.Metrics.StreamSlowSec,
		NonStreamSlowS: s.Metrics.NonStreamSlowSec,
		QuotaPerUnit:   s.Metrics.QuotaPerUnit,
		UserErrStatus:  s.Metrics.UserErrorStatus,
	}
}

// Clone deep-copies s.
func (s *Settings) Clone() *Settings {
	b, _ := json.Marshal(s)
	var c Settings
	_ = json.Unmarshal(b, &c)
	return &c
}

// MergeDefaults decodes raw JSON on top of defaults so that newly added fields
// get sensible values after upgrades.
func MergeDefaults(raw []byte) (*Settings, error) {
	s := Default()
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, s); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func cleanList(in []string) []string {
	out := make([]string, 0, len(in))
	seen := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func (s *Settings) validateAccounts() error {
	if s.VendorAccounts == nil {
		s.VendorAccounts = []VendorAccount{}
	}
	ids := map[string]bool{}
	for i := range s.VendorAccounts {
		a := &s.VendorAccounts[i]
		a.ID = strings.TrimSpace(a.ID)
		if a.ID == "" {
			a.ID = fmt.Sprintf("va-%d", i+1)
		}
		if ids[a.ID] {
			return fmt.Errorf("供应商账户 ID 重复：%s", a.ID)
		}
		ids[a.ID] = true
		a.Vendor = strings.TrimSpace(a.Vendor)
		if a.Vendor == "" {
			return fmt.Errorf("第 %d 个供应商账户没有填写供应商", i+1)
		}
		if a.BalanceType == "" {
			a.BalanceType = BalanceNewAPI
		}
		if !slices.Contains(ValidBalanceTypes, a.BalanceType) {
			return fmt.Errorf("供应商 %q 的余额接口类型无效：%s", a.Vendor, a.BalanceType)
		}
		a.BaseURL = strings.TrimRight(strings.TrimSpace(a.BaseURL), "/")
		if a.BaseURL != "" {
			if u, err := url.Parse(a.BaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("供应商 %q 的 Base URL 无效（需要 http:// 或 https:// 开头）", a.Vendor)
			}
		}
		if (a.BalanceType == BalanceNewAPI || a.BalanceType == BalanceSub2API) && a.BaseURL == "" {
			return fmt.Errorf("供应商 %q 需要填写 Base URL", a.Vendor)
		}
		a.UserID = strings.TrimSpace(a.UserID)
		a.AccessToken = strings.TrimSpace(a.AccessToken)
		if a.AccessToken != "" && a.UserID == "" {
			return fmt.Errorf("供应商 %q：填写了访问令牌，还需要填写用户 ID", a.Vendor)
		}
		if a.QuotaPerUnit <= 0 {
			a.QuotaPerUnit = 500000
		}
		if a.LowBalance < 0 {
			a.LowBalance = 0
		}
		a.Proxy = strings.TrimSpace(a.Proxy)
		if a.Proxy != "" {
			if u, err := url.Parse(a.Proxy); err != nil || u.Host == "" {
				return fmt.Errorf("供应商 %q 的代理地址无效", a.Vendor)
			}
		}
		a.Note = strings.TrimSpace(a.Note)
		if a.Keys == nil {
			a.Keys = []VendorKey{}
		}
		kids := map[string]bool{}
		keys := a.Keys[:0]
		for j, k := range a.Keys {
			k.ID = strings.TrimSpace(k.ID)
			k.Name = strings.TrimSpace(k.Name)
			k.Key = strings.TrimSpace(k.Key)
			if k.Key == "" && k.Name == "" {
				continue
			}
			if k.Key == "" {
				return fmt.Errorf("供应商 %q 的 Key「%s」为空", a.Vendor, k.Name)
			}
			if k.ID == "" {
				k.ID = fmt.Sprintf("k-%d", j+1)
			}
			chs := []int64{}
			for _, ch := range k.Channels {
				if ch > 0 && !slices.Contains(chs, ch) {
					chs = append(chs, ch)
				}
			}
			slices.Sort(chs)
			k.Channels = chs
			for kids[k.ID] {
				k.ID += "x"
			}
			kids[k.ID] = true
			keys = append(keys, k)
		}
		a.Keys = keys
	}
	return nil
}
