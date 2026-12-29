// Package metrics defines the additive aggregate (Agg) stored per time bucket,
// the fixed histogram buckets, and the derived metrics shown in the UI.
package metrics

import (
	"fmt"
	"sort"
)

// Histogram sizes.
const (
	TokBuckets  = 25 // =0, [1,100), [100,200) ... [1900,2000), [2000,4000), [4000,8000), [8000,16000), 16000+
	FrtBuckets  = 14 // first-response-time buckets (ms), see FrtEdgesMs
	UTBuckets   = 14 // total use-time buckets (seconds), see UTEdgesSec
	FlowBuckets = 15 // per-request flow speed buckets (tokens/s), see FlowEdges
)

// UErrStatuses have their own bucket in the final-error histogram (Agg.UErr);
// three more buckets hold other 4xx, other 5xx and anything else / unknown.
var UErrStatuses = []int{400, 401, 403, 404, 408, 413, 422, 429, 500, 502, 503, 504}

// UErrBuckets is the size of the final-error histogram.
const UErrBuckets = 15

// UErrBucket maps an HTTP status to its final-error bucket.
func UErrBucket(status int) int {
	for i, s := range UErrStatuses {
		if s == status {
			return i
		}
	}
	switch {
	case status >= 400 && status < 500:
		return len(UErrStatuses)
	case status >= 500 && status < 600:
		return len(UErrStatuses) + 1
	}
	return len(UErrStatuses) + 2
}

// UserErrStatusOptions are the statuses that can be configured as
// "caused by the request itself" (not counted against the success rate).
var UserErrStatusOptions = []int{400, 401, 403, 404, 408, 413, 422, 429}

// FrtEdgesMs are the upper (exclusive) bounds of the first N-1 FRT buckets.
var FrtEdgesMs = []int64{1000, 2000, 3000, 5000, 8000, 10000, 15000, 20000, 30000, 45000, 60000, 90000, 120000}

// UTEdgesSec are the upper (exclusive) bounds of the first N-1 use-time buckets.
var UTEdgesSec = []int64{2, 5, 10, 15, 20, 30, 45, 60, 90, 120, 180, 300, 600}

// FlowEdges are the upper (exclusive) bounds of the flow-speed buckets (tokens/s).
var FlowEdges = []int64{5, 10, 15, 20, 30, 40, 50, 60, 80, 100, 150, 200, 300, 500}

// TokLower returns the inclusive lower bound of token bucket i.
func TokLower(i int) int64 {
	switch {
	case i <= 0:
		return 0
	case i == 1:
		return 1
	case i <= 20:
		return int64(i-1) * 100
	case i == 21:
		return 2000
	case i == 22:
		return 4000
	case i == 23:
		return 8000
	default:
		return 16000
	}
}

// TokBucket maps a completion token count to its bucket.
func TokBucket(t int64) int {
	switch {
	case t <= 0:
		return 0
	case t < 2000:
		return int(t/100) + 1
	case t < 4000:
		return 21
	case t < 8000:
		return 22
	case t < 16000:
		return 23
	default:
		return 24
	}
}

// EdgeBucket maps v to a bucket given ascending exclusive upper edges.
func EdgeBucket(v int64, edges []int64) int {
	return sort.Search(len(edges), func(i int) bool { return v < edges[i] })
}

// ValidTokThreshold reports whether t can be used as the small/large threshold.
func ValidTokThreshold(t int64) bool { return t >= 100 && t <= 2000 && t%100 == 0 }

// ValidEdge reports whether v is one of edges.
func ValidEdge(v int64, edges []int64) bool {
	for _, e := range edges {
		if e == v {
			return true
		}
	}
	return false
}

// Agg is the additive aggregate kept for one (time bucket, group, channel,
// model, upstream model) key. Every field is summed when merging.
type Agg struct {
	Ok        int64 // successful requests (type=2)
	Err       int64 // error logs (type=5)
	Stream    int64 // successful streaming requests
	StreamErr int64 // successful streaming requests whose stream ended abnormally (not by the client)
	Cancel    int64 // successful streaming requests the client disconnected from (client_gone)
	Quota     int64 // sum of quota of successful requests
	Paid      int64 // successful requests with quota > 0
	Refund    int64 // sum of refunded quota (type=6)
	PromptTok int64
	ComplTok  int64
	FrtSum    int64 // ms, streaming only, frt > 0
	FrtCnt    int64
	UtsSum    int64 // seconds, streaming
	UtsCnt    int64
	UtnSum    int64 // seconds, non-streaming
	UtnCnt    int64
	// generation speed (streaming): tokens / (use_time - frt), only when the
	// generation phase lasted >= MinGenMs (weighted average)
	SpdSTok int64
	SpdSMs  int64
	SpdSCnt int64
	// flow speed, identical to new-api's log page: completion_tokens / use_time
	// per request (includes the first-token wait); sums are milli-tokens/s
	FlowSSum int64
	FlowSCnt int64
	FlowNSum int64
	FlowNCnt int64
	Tok      [TokBuckets]int64
	Frt      [FrtBuckets]int64
	Uts      [UTBuckets]int64
	Utn      [UTBuckets]int64
	Flow     [FlowBuckets]int64 // streaming flow-speed histogram
	// StopTok is the completion-token histogram of streams that were
	// interrupted or cancelled by the client (a subset of Tok): it tells how
	// many 0 / small-token requests already have another outcome, so the
	// success rate counts each request once.
	StopTok [TokBuckets]int64

	// Retries (from logs.other.admin_info.request_policy). new-api logs every
	// failed channel attempt; an attempt followed by a retry is invisible to
	// the user.
	ErrRetried int64 // error logs after which new-api retried
	ContOk     int64 // successful logs of a 2nd+ attempt ("rescued" by a retry)
	ContErr    int64 // error logs of a 2nd+ attempt
	// UErr: error logs NOT followed by a retry (the user received the error),
	// by HTTP status (see UErrBucket).
	UErr [UErrBuckets]int64
}

var scalarCols = []string{
	"ok_cnt", "err_cnt", "stream_cnt", "stream_err_cnt", "cancel_cnt", "quota_sum", "paid_cnt", "refund_sum",
	"prompt_tok", "compl_tok", "frt_sum", "frt_cnt", "uts_sum", "uts_cnt", "utn_sum", "utn_cnt",
	"spd_s_tok", "spd_s_ms", "spd_s_cnt",
	"flow_s_sum", "flow_s_cnt", "flow_n_sum", "flow_n_cnt",
	"err_retried", "cont_ok", "cont_err",
}

var columns = func() []string {
	cols := append([]string{}, scalarCols...)
	for i := 0; i < TokBuckets; i++ {
		cols = append(cols, fmt.Sprintf("tok_h%02d", i))
	}
	for i := 0; i < FrtBuckets; i++ {
		cols = append(cols, fmt.Sprintf("frt_h%02d", i))
	}
	for i := 0; i < UTBuckets; i++ {
		cols = append(cols, fmt.Sprintf("uts_h%02d", i))
	}
	for i := 0; i < UTBuckets; i++ {
		cols = append(cols, fmt.Sprintf("utn_h%02d", i))
	}
	for i := 0; i < FlowBuckets; i++ {
		cols = append(cols, fmt.Sprintf("flow_h%02d", i))
	}
	for i := 0; i < TokBuckets; i++ {
		cols = append(cols, fmt.Sprintf("stop_tok_h%02d", i))
	}
	for i := 0; i < UErrBuckets; i++ {
		cols = append(cols, fmt.Sprintf("uerr_h%02d", i))
	}
	return cols
}()

// Columns returns the storage column names, in the same order as Fields.
func Columns() []string { return columns }

// Fields returns pointers to every counter, in the same order as Columns.
func (a *Agg) Fields() []*int64 {
	f := []*int64{
		&a.Ok, &a.Err, &a.Stream, &a.StreamErr, &a.Cancel, &a.Quota, &a.Paid, &a.Refund,
		&a.PromptTok, &a.ComplTok, &a.FrtSum, &a.FrtCnt, &a.UtsSum, &a.UtsCnt, &a.UtnSum, &a.UtnCnt,
		&a.SpdSTok, &a.SpdSMs, &a.SpdSCnt,
		&a.FlowSSum, &a.FlowSCnt, &a.FlowNSum, &a.FlowNCnt,
		&a.ErrRetried, &a.ContOk, &a.ContErr,
	}
	for i := range a.Tok {
		f = append(f, &a.Tok[i])
	}
	for i := range a.Frt {
		f = append(f, &a.Frt[i])
	}
	for i := range a.Uts {
		f = append(f, &a.Uts[i])
	}
	for i := range a.Utn {
		f = append(f, &a.Utn[i])
	}
	for i := range a.Flow {
		f = append(f, &a.Flow[i])
	}
	for i := range a.StopTok {
		f = append(f, &a.StopTok[i])
	}
	for i := range a.UErr {
		f = append(f, &a.UErr[i])
	}
	return f
}

// Add merges b into a.
func (a *Agg) Add(b *Agg) {
	if b == nil {
		return
	}
	af, bf := a.Fields(), b.Fields()
	for i := range af {
		*af[i] += *bf[i]
	}
}

// IsZero reports whether a has no data.
func (a *Agg) IsZero() bool {
	for _, p := range a.Fields() {
		if *p != 0 {
			return false
		}
	}
	return true
}

// MinGenMs is the minimum generation phase (use_time - frt) for a streaming
// request to count towards output speed. use_time has 1 s resolution, and a
// near-zero generation phase usually means the whole answer arrived at once
// ("fake streaming"), which would otherwise inflate the average.
const MinGenMs = 1000

// AddGenSpeed records a streaming request's generation speed sample
// (tokens over use_time - frt). useTimeSec is new-api's use_time, frtMs other.frt.
func (a *Agg) AddGenSpeed(tokens, useTimeSec, frtMs int64) {
	if tokens <= 0 || frtMs <= 0 {
		return
	}
	gen := useTimeSec*1000 - frtMs
	if gen < MinGenMs {
		return
	}
	a.SpdSTok += tokens
	a.SpdSMs += gen
	a.SpdSCnt++
}

// AddFlow records one request's flow speed exactly like new-api's log page:
// completion_tokens / use_time, skipped when either is 0.
func (a *Agg) AddFlow(stream bool, tokens, useTimeSec int64) {
	if tokens <= 0 || useTimeSec <= 0 {
		return
	}
	milli := tokens * 1000 / useTimeSec
	if stream {
		a.FlowSSum += milli
		a.FlowSCnt++
		a.Flow[EdgeBucket(milli/1000, FlowEdges)]++
		return
	}
	a.FlowNSum += milli
	a.FlowNCnt++
}

// Thresholds parameterise derived metrics.
type Thresholds struct {
	SmallTok       int64   // completion tokens < SmallTok (and > 0) count as "small"
	FrtSlowMs      int64   // FRT >= FrtSlowMs counts as slow
	StreamSlowSec  int64   // streaming use_time >= StreamSlowSec counts as slow
	NonStreamSlowS int64   // non-streaming use_time >= NonStreamSlowS counts as slow
	QuotaPerUnit   float64 // quota per 1 USD
	// UserErrStatus: final errors with these statuses were caused by the
	// request itself; they are listed but not counted against the user
	// success rate (see UserErrStatusOptions).
	UserErrStatus []int
}

// Stat summarises one latency histogram.
type Stat struct {
	Cnt      int64   `json:"cnt"`
	Avg      float64 `json:"avg"`
	P50      float64 `json:"p50"`
	P90      float64 `json:"p90"`
	P99      float64 `json:"p99"`
	Slow     int64   `json:"slow"`
	SlowRate float64 `json:"slow_rate"`
}

// Metrics are the derived values shown in the UI. Rates are 0..1; -1 means
// "no data" for the rate's denominator.
type Metrics struct {
	Req           int64   `json:"req"`
	Ok            int64   `json:"ok"`
	Err           int64   `json:"err"`
	ErrRate       float64 `json:"err_rate"`
	TokN          int64   `json:"tok_n"`
	Zero          int64   `json:"zero"`
	Small         int64   `json:"small"`
	Large         int64   `json:"large"`
	ZeroRate      float64 `json:"zero_rate"`
	SmallRate     float64 `json:"small_rate"`
	LargeRate     float64 `json:"large_rate"`
	Cost          float64 `json:"cost"`
	Paid          int64   `json:"paid"`
	AvgCost       float64 `json:"avg_cost"`
	Refund        float64 `json:"refund"`
	Stream        int64   `json:"stream"`
	StreamErr     int64   `json:"stream_err"`
	StreamErrRate float64 `json:"stream_err_rate"`
	Cancel        int64   `json:"cancel"` // client disconnected mid-stream: neither success nor failure
	// Channel view, every attempt counted once:
	//   Req - Cancel = Succ + Err + StreamErr + BadZero + BadSmall
	// BadZero / BadSmall are 0 / small-token outputs whose stream was neither
	// interrupted nor cancelled (those outcomes take precedence).
	// Models excluded from token stats only lose errors and interruptions.
	Succ     int64   `json:"succ"`
	SuccRate float64 `json:"succ_rate"` // Succ / (Req - Cancel)
	BadZero  int64   `json:"bad_zero"`
	BadSmall int64   `json:"bad_small"`
	// User view: every user request counted once, by its last attempt
	// (attempts followed by a retry are invisible to the user):
	//   UReq = Ok + final errors;  UBase = UReq - UUserErr - Cancel
	//   UBase = Succ + UErr + StreamErr + BadZero + BadSmall
	UReq       int64   `json:"u_req"`
	UUserErr   int64   `json:"u_user_err"` // final errors caused by the request (UserErrStatus)
	UErr       int64   `json:"u_err"`      // other final errors
	UBase      int64   `json:"u_base"`
	USuccRate  float64 `json:"u_succ_rate"` // Succ / UBase
	UErrRate   float64 `json:"u_err_rate"`  // UErr / UBase
	ErrRetried int64   `json:"err_retried"` // errors hidden by a retry
	Rescued    int64   `json:"rescued"`     // successes of a 2nd+ attempt
	// UErrByStatus: final errors by status ("400", …, "4xx", "5xx", "other").
	UErrByStatus map[string]int64 `json:"u_err_status,omitempty"`
	PromptTok    int64            `json:"prompt_tok"`
	ComplTok     int64            `json:"compl_tok"`
	// Flow speed (tokens/s, -1 = no data): mean of per-request
	// completion_tokens / use_time — the same number new-api shows per log row.
	FlowStream     float64 `json:"flow_stream"`
	FlowStreamN    int64   `json:"flow_stream_n"`
	FlowNonStream  float64 `json:"flow_nonstream"`
	FlowNonStreamN int64   `json:"flow_nonstream_n"`
	FlowP50        float64 `json:"flow_p50"` // streaming, from histogram
	FlowP90        float64 `json:"flow_p90"`
	// Generation speed (streaming, excludes the first-token wait, weighted).
	GenSpeed  float64 `json:"gen_speed"`
	GenSpeedN int64   `json:"gen_speed_n"`
	Frt       Stat    `json:"frt"` // milliseconds
	Uts       Stat    `json:"uts"` // seconds, streaming
	Utn       Stat    `json:"utn"` // seconds, non-streaming
}

func rate(n, d int64) float64 {
	if d <= 0 {
		return -1
	}
	return float64(n) / float64(d)
}

// Compute derives Metrics from a.
func Compute(a *Agg, th Thresholds) Metrics {
	m := Metrics{
		Req: a.Ok + a.Err, Ok: a.Ok, Err: a.Err,
		Stream: a.Stream, StreamErr: a.StreamErr, Cancel: a.Cancel,
		PromptTok: a.PromptTok, ComplTok: a.ComplTok, Paid: a.Paid,
	}
	m.ErrRate = rate(a.Err, a.Ok+a.Err)
	m.StreamErrRate = rate(a.StreamErr, a.Stream)

	var tokN int64
	for _, c := range a.Tok {
		tokN += c
	}
	m.TokN = tokN
	m.Zero = a.Tok[0]
	cut := int(th.SmallTok / 100) // small = buckets 1..cut
	if cut < 1 {
		cut = 1
	}
	if cut > 20 {
		cut = 20
	}
	for i := 1; i < TokBuckets; i++ {
		if i <= cut {
			m.Small += a.Tok[i]
		} else {
			m.Large += a.Tok[i]
		}
	}
	m.ZeroRate, m.SmallRate, m.LargeRate = rate(m.Zero, tokN), rate(m.Small, tokN), rate(m.Large, tokN)

	// success: interrupted / cancelled streams are removed from the 0 / small
	// counts via StopTok. Rows stored before StopTok existed have no
	// breakdown; their interruptions are then assumed not to overlap
	// (conservative).
	var sZero, sSmall int64
	sZero = a.StopTok[0]
	for i := 1; i <= cut; i++ {
		sSmall += a.StopTok[i]
	}
	m.BadZero = max(m.Zero-sZero, 0)
	m.BadSmall = max(m.Small-sSmall, 0)
	m.Succ = max(a.Ok-a.StreamErr-a.Cancel-m.BadZero-m.BadSmall, 0)
	m.SuccRate = rate(m.Succ, m.Req-a.Cancel)
	computeUser(&m, a, th)

	qpu := th.QuotaPerUnit
	if qpu <= 0 {
		qpu = 500000
	}
	m.Cost = float64(a.Quota-a.Refund) / qpu
	m.Refund = float64(a.Refund) / qpu
	if a.Paid > 0 {
		m.AvgCost = float64(a.Quota) / qpu / float64(a.Paid)
	}

	m.GenSpeed, m.GenSpeedN = speed(a.SpdSTok, a.SpdSMs), a.SpdSCnt
	m.FlowStream, m.FlowStreamN = mean(a.FlowSSum, a.FlowSCnt), a.FlowSCnt
	m.FlowNonStream, m.FlowNonStreamN = mean(a.FlowNSum, a.FlowNCnt), a.FlowNCnt
	if a.FlowSCnt > 0 {
		m.FlowP50 = Percentile(a.Flow[:], FlowEdges, 0.5)
		m.FlowP90 = Percentile(a.Flow[:], FlowEdges, 0.9)
	}

	m.Frt = histStat(a.Frt[:], FrtEdgesMs, a.FrtSum, a.FrtCnt, th.FrtSlowMs)
	m.Uts = histStat(a.Uts[:], UTEdgesSec, a.UtsSum, a.UtsCnt, th.StreamSlowSec)
	m.Utn = histStat(a.Utn[:], UTEdgesSec, a.UtnSum, a.UtnCnt, th.NonStreamSlowS)
	return m
}

// computeUser derives the user view. Every retry decision should be followed
// by one log of a 2nd+ attempt; decisions without one (the retry never ran)
// mean the user got the error: they are counted as final errors of unknown
// status. Counting the whole range at once makes requests that straddle its
// edges cancel out.
func computeUser(m *Metrics, a *Agg, th Thresholds) {
	userErr := map[int]bool{}
	for _, st := range th.UserErrStatus {
		if b := UErrBucket(st); b < len(UErrStatuses) {
			userErr[b] = true
		}
	}
	byStatus := map[string]int64{}
	var final, user int64
	for i, c := range a.UErr {
		if c == 0 {
			continue
		}
		final += c
		if userErr[i] {
			user += c
		}
		byStatus[uerrLabel(i)] += c
	}
	if orphan := a.ErrRetried - a.ContOk - a.ContErr; orphan > 0 {
		final += orphan
		byStatus["other"] += orphan
	}
	// rows stored before the retry counters existed: every error is final
	if legacy := a.Err - a.ErrRetried - sum(a.UErr[:]); legacy > 0 {
		final += legacy
		byStatus["other"] += legacy
	}
	if len(byStatus) > 0 {
		m.UErrByStatus = byStatus
	}
	m.UReq = a.Ok + final
	m.UUserErr = user
	m.UErr = final - user
	m.UBase = m.UReq - user - a.Cancel
	m.USuccRate = rate(m.Succ, m.UBase)
	m.UErrRate = rate(m.UErr, m.UBase)
	m.ErrRetried = a.ErrRetried
	m.Rescued = a.ContOk
}

// SetUser copies the user-view fields of u into m.
func (m *Metrics) SetUser(u Metrics) {
	m.UReq, m.UUserErr, m.UErr, m.UBase = u.UReq, u.UUserErr, u.UErr, u.UBase
	m.USuccRate, m.UErrRate, m.ErrRetried, m.Rescued, m.UErrByStatus = u.USuccRate, u.UErrRate, u.ErrRetried, u.Rescued, u.UErrByStatus
}

func uerrLabel(i int) string {
	switch {
	case i < len(UErrStatuses):
		return fmt.Sprint(UErrStatuses[i])
	case i == len(UErrStatuses):
		return "4xx"
	case i == len(UErrStatuses)+1:
		return "5xx"
	}
	return "other"
}

func sum(v []int64) int64 {
	var n int64
	for _, x := range v {
		n += x
	}
	return n
}

func mean(milliSum, cnt int64) float64 {
	if cnt <= 0 {
		return -1
	}
	return float64(milliSum) / 1000 / float64(cnt)
}

func speed(tokens, ms int64) float64 {
	if ms <= 0 {
		return -1
	}
	return float64(tokens) * 1000 / float64(ms)
}

func histStat(h []int64, edges []int64, sum, cnt, slowAt int64) Stat {
	s := Stat{Cnt: cnt}
	if cnt <= 0 {
		s.SlowRate = -1
		return s
	}
	s.Avg = float64(sum) / float64(cnt)
	s.P50 = Percentile(h, edges, 0.50)
	s.P90 = Percentile(h, edges, 0.90)
	s.P99 = Percentile(h, edges, 0.99)
	for i, c := range h {
		lo := int64(0)
		if i > 0 {
			lo = edges[i-1]
		}
		if i > 0 && lo >= slowAt {
			s.Slow += c
		}
	}
	s.SlowRate = rate(s.Slow, cnt)
	return s
}

// Percentile estimates the p-quantile (0..1) of a histogram by linear
// interpolation inside the bucket. The open last bucket returns its lower bound.
func Percentile(h []int64, edges []int64, p float64) float64 {
	var n int64
	for _, c := range h {
		n += c
	}
	if n == 0 {
		return 0
	}
	target := p * float64(n)
	var cum float64
	for i, c := range h {
		if c == 0 {
			continue
		}
		lo := 0.0
		if i > 0 {
			lo = float64(edges[i-1])
		}
		if cum+float64(c) >= target {
			if i >= len(edges) { // open-ended bucket
				return lo
			}
			hi := float64(edges[i])
			frac := (target - cum) / float64(c)
			if frac < 0 {
				frac = 0
			}
			return lo + (hi-lo)*frac
		}
		cum += float64(c)
	}
	if len(edges) > 0 {
		return float64(edges[len(edges)-1])
	}
	return 0
}
