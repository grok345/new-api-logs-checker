package source

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Mock is a deterministic, zero-memory fake of new-api's logs/channels tables
// for development and demos (SOURCE_DSN=mock://?rpm=600&days=15).
// Row N is generated from a PRNG seeded with N, so the "table" can be read in
// any order. It simulates late commits (ID gaps), rolled-back IDs, non-relay
// log types, model mapping, substituted models, error bursts, slow channels,
// zero-token responses, stream interruptions and auto-disabled channels.
type Mock struct {
	rpm   float64
	start int64 // created_at of id 1
	now   func() time.Time
}

// MockChannel describes one simulated channel.
type MockChannel struct {
	ID       int64
	Name     string
	Groups   string
	Models   []string
	Weight   int
	Priority int64
	// behaviour
	ErrRate   float64 // baseline error probability
	ZeroRate  float64 // probability of 0 completion tokens
	SlowFrt   bool
	SlowGen   bool // slow output speed (~12–25 tok/s)
	StreamErr float64
	Mapped    bool   // upstream model = model + "-up"
	Substitut string // returned model substitution (sometimes)
	Burst     bool   // error burst at minutes 20–29 of every hour
	Flapping  bool   // auto-disabled at minutes 40–44 of every hour
	ManualOff bool   // manually disabled at minutes 45–59 of every hour
}

// MockChannels is the simulated channel list (generic placeholder names).
var MockChannels = []MockChannel{
	{ID: 101, Priority: 10, Name: "vendor-a pro", Groups: "default,vip", Models: []string{"model-4-pro", "model-4-flash"}, Weight: 30, ErrRate: 0.01, ZeroRate: 0.003, StreamErr: 0.005, Mapped: true},
	{ID: 102, Priority: 5, Name: "vendor-a flash", Groups: "vip", Models: []string{"model-3-mini", "model-4-flash"}, Weight: 20, ErrRate: 0.02, ZeroRate: 0.01, StreamErr: 0.01},
	{ID: 103, Priority: 1, Name: "VendorA backup", Groups: "default", Models: []string{"model-4-pro", "embed-small"}, Weight: 8, ErrRate: 0.03, ZeroRate: 0.005, StreamErr: 0.01},
	{ID: 201, Priority: 8, Name: "vendor-b main", Groups: "default,vip", Models: []string{"model-4-pro", "model-3-mini"}, Weight: 25, ErrRate: 0.015, ZeroRate: 0.002, StreamErr: 0.01, Mapped: true, Substitut: "model-4-lite"},
	{ID: 202, Priority: 3, Name: "vendor-b reverse", Groups: "vip", Models: []string{"model-4-flash", "model-4-flash-2"}, Weight: 15, ErrRate: 0.04, ZeroRate: 0.22, StreamErr: 0.03, SlowGen: true},
	{ID: 203, Priority: 2, Name: "vendor-b flaky", Groups: "vip,default", Models: []string{"model-3-mini"}, Weight: 10, ErrRate: 0.05, ZeroRate: 0.01, StreamErr: 0.02, Flapping: true},
	{ID: 204, Priority: 0, Name: "vendor-b standby", Groups: "vip", Models: []string{"model-4-flash", "model-4-pro"}, Weight: 0}, // never receives traffic
	{ID: 301, Priority: 6, Name: "vendor-c east", Groups: "vip", Models: []string{"model-4-pro-1", "model-4-flash"}, Weight: 15, ErrRate: 0.02, ZeroRate: 0.005, StreamErr: 0.01, Burst: true},
	{ID: 302, Priority: 4, Name: "vendor-c slow", Groups: "default,vip", Models: []string{"model-4-flash"}, Weight: 8, ErrRate: 0.02, ZeroRate: 0.01, StreamErr: 0.15, SlowFrt: true},
	{ID: 401, Priority: 1, Name: "vendor-d image", Groups: "default", Models: []string{"image-gen"}, Weight: 5, ErrRate: 0.03},
	{ID: 501, Priority: 0, ManualOff: true, Name: "misc relay pool with a very long channel name to test truncation", Groups: "default,vip", Models: []string{"model-3-mini", "model-4-pro"}, Weight: 6, ErrRate: 0.08, ZeroRate: 0.02, StreamErr: 0.02},
}

// ParseMockDSN builds a Mock from "mock://?rpm=600&days=15".
func ParseMockDSN(dsn string) (*Mock, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return nil, err
	}
	rpm, days := 600.0, 15
	if v := u.Query().Get("rpm"); v != "" {
		if rpm, err = strconv.ParseFloat(v, 64); err != nil || rpm <= 0 {
			return nil, fmt.Errorf("mock rpm 无效")
		}
	}
	if v := u.Query().Get("days"); v != "" {
		if days, err = strconv.Atoi(v); err != nil || days <= 0 {
			return nil, fmt.Errorf("mock days 无效")
		}
	}
	return NewMock(rpm, days, time.Now), nil
}

// IsMockDSN reports whether dsn selects the mock source.
func IsMockDSN(dsn string) bool { return strings.HasPrefix(dsn, "mock://") }

// NewMock creates a mock whose history starts `days` days before today 00:00 UTC.
// The anchor is stable within a day so restarts keep id ↔ time mapping.
func NewMock(rpm float64, days int, now func() time.Time) *Mock {
	day := now().Unix() / 86400 * 86400
	return &Mock{rpm: rpm, start: day - int64(days)*86400, now: now}
}

func (m *Mock) interval() float64 { return 60 / m.rpm }

// CreatedAt returns the created_at of id.
func (m *Mock) CreatedAt(id int64) int64 {
	return m.start + int64(float64(id-1)*m.interval())
}

// idAt returns the largest id whose created_at <= ts.
func (m *Mock) idAt(ts int64) int64 {
	if ts < m.start {
		return 0
	}
	id := int64(float64(ts-m.start)/m.interval()) + 1
	for id > 0 && m.CreatedAt(id) > ts {
		id--
	}
	for m.CreatedAt(id+1) <= ts {
		id++
	}
	return id
}

// Visible reports whether id is committed at unix time now.
func (m *Mock) Visible(id, now int64) bool { return m.visible(id, now) }

// IDAt returns the largest id whose created_at <= ts.
func (m *Mock) IDAt(ts int64) int64 { return m.idAt(ts) }

// visible simulates commit timing: most rows are visible 1s after creation,
// every 113th row commits late (8s) and every 1009th row is rolled back.
func (m *Mock) visible(id, now int64) bool {
	if id <= 0 || id%1009 == 0 {
		return false
	}
	ts := m.CreatedAt(id)
	if id%113 == 0 {
		return ts <= now-8
	}
	return ts <= now-1
}

// MaxID implements Source.
func (m *Mock) MaxID(context.Context) (int64, error) {
	now := m.now().Unix()
	id := m.idAt(now - 1)
	for id > 0 && !m.visible(id, now) {
		id--
	}
	return id, nil
}

// FirstIDSince implements Source.
func (m *Mock) FirstIDSince(_ context.Context, ts int64) (int64, bool, error) {
	id := m.idAt(ts-1) + 1
	return id, m.CreatedAt(id) <= m.now().Unix(), nil
}

// FetchAfter implements Source.
func (m *Mock) FetchAfter(_ context.Context, after int64, limit int) ([]Row, error) {
	now := m.now().Unix()
	last := m.idAt(now)
	var out []Row
	for id := after + 1; id <= last && len(out) < limit; id++ {
		if m.visible(id, now) {
			out = append(out, m.Row(id))
		}
	}
	return out, nil
}

// FetchBefore implements Source.
func (m *Mock) FetchBefore(_ context.Context, before int64, limit int) ([]Row, error) {
	now := m.now().Unix()
	var out []Row
	for id := min(before-1, m.idAt(now)); id >= 1 && len(out) < limit; id-- {
		if m.visible(id, now) {
			out = append(out, m.Row(id))
		}
	}
	return out, nil
}

// FetchIDs implements Source.
func (m *Mock) FetchIDs(_ context.Context, ids []int64) ([]Row, error) {
	now := m.now().Unix()
	var out []Row
	for _, id := range ids {
		if m.visible(id, now) {
			out = append(out, m.Row(id))
		}
	}
	return out, nil
}

// Channels implements Source.
func (m *Mock) Channels(context.Context) ([]Channel, error) {
	now := m.now().Unix()
	out := make([]Channel, 0, len(MockChannels))
	for _, c := range MockChannels {
		ch := Channel{ID: c.ID, Name: c.Name, Type: 1, Status: 1, Groups: c.Groups, Models: strings.Join(c.Models, ","), Weight: int64(c.Weight), Priority: c.Priority}
		if c.ManualOff && manualDown(now) {
			ch.Status = 2
		}
		if c.Flapping && flapDown(now) {
			ch.Status = 3
			info, _ := json.Marshal(map[string]any{"status_reason": "status_code=401, invalid api key", "status_time": now - now%3600 + 40*60})
			ch.OtherInfo = string(info)
		}
		out = append(out, ch)
	}
	return out, nil
}

// HasOtherInfo implements the optional interface used for status reporting.
func (m *Mock) HasOtherInfo() bool { return true }

// Ping implements Source.
func (m *Mock) Ping(context.Context) error { return nil }

// Close implements Source.
func (m *Mock) Close() error { return nil }

func flapDown(ts int64) bool {
	min := (ts % 3600) / 60
	return min >= 40 && min < 45
}

func manualDown(ts int64) bool { return (ts%3600)/60 >= 45 }

func down(c MockChannel, ts int64) bool {
	return (c.Flapping && flapDown(ts)) || (c.ManualOff && manualDown(ts))
}

func burst(ts int64) bool {
	min := (ts % 3600) / 60
	return min >= 20 && min < 30
}

var mockErrors = []struct {
	status int
	code   string
	msg    string
}{
	{429, "", "The request rate limit has been reached. Please try again later."},
	{503, "", "upstream service overloaded, please retry"},
	{500, "model_not_found", "No available channel for model %s under group upstream-pool (distributor)"},
	{524, "", "upstream timeout after 120s"},
	{401, "invalid_api_key", "Incorrect API key provided: sk-****"},
	{400, "", "This model's maximum context length is 128000 tokens"},
}

// Row generates log id deterministically.
func (m *Mock) Row(id int64) Row {
	r := rand.New(rand.NewPCG(uint64(id), 0x9e3779b97f4a7c15))
	ts := m.CreatedAt(id)
	row := Row{ID: id, CreatedAt: ts}

	// 0.3% non-relay log types (manage / system / topup)
	if r.Float64() < 0.003 {
		row.Type = []int{1, 3, 4}[r.IntN(3)]
		return row
	}
	// pick a channel by weight (skip auto-disabled ones)
	total := 0
	for _, c := range MockChannels {
		if !down(c, ts) {
			total += c.Weight
		}
	}
	pick := r.IntN(total)
	var ch MockChannel
	for _, c := range MockChannels {
		if down(c, ts) {
			continue
		}
		if pick < c.Weight {
			ch = c
			break
		}
		pick -= c.Weight
	}
	groups := strings.Split(ch.Groups, ",")
	row.Group = groups[r.IntN(len(groups))]
	row.ChannelID = ch.ID
	row.Model = ch.Models[r.IntN(len(ch.Models))]
	row.IsStream = row.Model != "embed-small" && row.Model != "image-gen" && r.Float64() < 0.75
	upstream := row.Model
	if ch.Mapped {
		upstream = row.Model + "-up"
	}
	other := map[string]any{}

	// request_policy (new-api rc.51): ~2% of logs are a retry's 2nd attempt
	// after a failure on another channel; failed attempts are retried ~70%
	// of the time (never for 400)
	var policy []map[string]any
	attempt := 1
	if row.ChannelID != 0 && r.Float64() < 0.02 {
		prev := MockChannels[r.IntN(len(MockChannels))].ID
		st := []int{429, 503}[r.IntN(2)]
		policy = append(policy,
			map[string]any{"attempt": 1, "channel_id": prev, "group": row.Group, "decision": map[string]string{"action": "attempt", "reason": "channel_selected"}},
			map[string]any{"attempt": 1, "channel_id": prev, "group": row.Group, "status": st, "decision": map[string]string{"action": "failure", "reason": "upstream_failure"}},
			map[string]any{"attempt": 1, "channel_id": prev, "group": row.Group, "status": st, "decision": map[string]string{"action": "retry", "reason": "retry_status_matched"}})
		attempt = 2
	}
	policy = append(policy, map[string]any{"attempt": attempt, "channel_id": ch.ID, "group": row.Group, "decision": map[string]string{"action": "attempt", "reason": "channel_selected"}})
	finish := func(action, reason string, status int) {
		e := map[string]any{"attempt": attempt, "channel_id": ch.ID, "group": row.Group, "decision": map[string]string{"action": action, "reason": reason}}
		if status != 0 {
			e["status"] = status
		}
		policy = append(policy, e)
		uc := []string{}
		for _, p := range policy {
			if id := strconv.FormatInt(p["channel_id"].(int64), 10); len(uc) == 0 || uc[len(uc)-1] != id {
				uc = append(uc, id)
			}
		}
		other["admin_info"] = map[string]any{"request_policy": policy, "use_channel": uc}
	}

	errRate := ch.ErrRate
	if ch.Burst && burst(ts) {
		errRate = 0.45
	}
	// ~0.2% of errors never reach a channel (rc.51 request-plugin rejections)
	if r.Float64() < 0.002 {
		row.ChannelID = 0
		errRate = 1
	}
	if r.Float64() < errRate {
		e := mockErrors[r.IntN(len(mockErrors))]
		if ch.Burst && burst(ts) {
			e = mockErrors[1+r.IntN(2)*2] // 503 / 524
		}
		msg := e.msg
		if strings.Contains(msg, "%s") {
			msg = fmt.Sprintf(msg, row.Model)
		}
		row.Type = TypeError
		row.Content = fmt.Sprintf("status_code=%d, %s (request id: %d%08X%s)", e.status, msg, ts, r.Uint32(), randID(r, 8))
		other["status_code"] = e.status
		other["error_code"] = e.code
		other["error_type"] = "openai_error"
		if row.ChannelID != 0 {
			finish("failure", "upstream_failure", e.status)
			if e.status != 400 && r.Float64() < 0.7 {
				finish("retry", "retry_status_matched", e.status)
			}
		}
		if ch.Mapped {
			other["response_model"] = map[string]string{"requested_model": row.Model, "upstream_model": upstream}
		}
		row.UseTime = int64(r.IntN(10))
		row.Other = mustJSON(other)
		return row
	}

	// 0.1% refunds (async task failures)
	if row.Model == "image-gen" && r.Float64() < 0.05 {
		row.Type = TypeRefund
		row.Quota = 20000
		row.Other = mustJSON(map[string]any{"task_id": randID(r, 12), "reason": "task failed"})
		return row
	}

	row.Type = TypeConsume
	row.PromptTokens = int64(200 + r.IntN(6000))
	switch {
	case row.Model == "embed-small" || row.Model == "image-gen":
		row.CompletionTokens = 0
	case r.Float64() < ch.ZeroRate:
		row.CompletionTokens = 0
	default:
		row.CompletionTokens = int64(math.Exp(r.NormFloat64()*0.9 + 7.0)) // median ~1100
	}
	price := map[string]float64{"model-4-pro": 6, "model-4-pro-1": 6, "model-4-flash": 3, "model-4-flash-2": 3, "model-3-mini": 0.8, "embed-small": 0.05}[row.Model]
	row.Quota = int64(float64(row.PromptTokens)*price*0.25 + float64(row.CompletionTokens)*price)
	if row.Model == "image-gen" {
		row.Quota = 20000
	}
	if r.Float64() < 0.01 {
		row.Quota = 0 // free retries / zero-priced
	}
	frt := math.Exp(r.NormFloat64()*0.5 + 7.2) // median ~1.3s
	if ch.SlowFrt {
		frt = math.Exp(r.NormFloat64()*0.4 + 9.3) // median ~11s
	}
	tps := 40 + r.Float64()*60
	if ch.SlowGen {
		tps = 12 + r.Float64()*13
	}
	gen := float64(row.CompletionTokens) / tps
	if row.IsStream {
		other["frt"] = math.Round(frt)
		row.UseTime = int64((frt/1000 + gen))
		status := map[string]any{"status": "ok", "end_reason": "eof"}
		if r.Float64() < ch.StreamErr {
			reasons := []string{"timeout", "scanner_error", "ping_fail", "client_gone"}
			reason := reasons[r.IntN(len(reasons))]
			status = map[string]any{"status": "error", "end_reason": reason, "end_error": "stream " + reason + " after " + strconv.Itoa(r.IntN(90)) + "s"}
			row.CompletionTokens = row.CompletionTokens * int64(r.IntN(60)) / 100 // output cut short
		}
		other["stream_status"] = status
	} else {
		other["frt"] = -1000
		row.UseTime = int64(frt/1000 + gen + 0.5)
	}
	if ch.Mapped {
		other["is_model_mapped"] = true
		other["upstream_model_name"] = upstream
		returned := upstream
		if ch.Substitut != "" && r.Float64() < 0.08 {
			returned = ch.Substitut
		}
		other["response_model"] = map[string]string{"requested_model": row.Model, "upstream_model": upstream, "returned_model": returned}
	}
	finish("success", "request_completed", 0)
	other["model_ratio"] = price
	row.Other = mustJSON(other)
	return row
}

func randID(r *rand.Rand, n int) string {
	const a = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	for i := range b {
		b[i] = a[r.IntN(len(a))]
	}
	return string(b)
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
