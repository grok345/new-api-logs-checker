package metrics

import (
	"math"
	"testing"
)

func TestTokBucket(t *testing.T) {
	cases := map[int64]int{0: 0, -5: 0, 1: 1, 99: 1, 100: 2, 799: 8, 800: 9, 1999: 20, 2000: 21, 3999: 21, 4000: 22, 8000: 23, 16000: 24, 99999: 24}
	for v, want := range cases {
		if got := TokBucket(v); got != want {
			t.Errorf("TokBucket(%d)=%d want %d", v, got, want)
		}
		if b := TokBucket(v); v > 0 && v < 100000 && TokLower(b) > v {
			t.Errorf("TokLower(%d)=%d > %d", b, TokLower(b), v)
		}
	}
}

func TestEdgeBucket(t *testing.T) {
	if EdgeBucket(0, FrtEdgesMs) != 0 || EdgeBucket(999, FrtEdgesMs) != 0 || EdgeBucket(1000, FrtEdgesMs) != 1 {
		t.Fatal("frt edges")
	}
	if EdgeBucket(500000, FrtEdgesMs) != FrtBuckets-1 {
		t.Fatal("frt open bucket")
	}
	if EdgeBucket(60, UTEdgesSec) != 8 || EdgeBucket(59, UTEdgesSec) != 7 {
		t.Fatal("ut edges")
	}
}

func TestColumnsMatchFields(t *testing.T) {
	var a Agg
	if len(Columns()) != len(a.Fields()) {
		t.Fatalf("columns %d fields %d", len(Columns()), len(a.Fields()))
	}
}

func TestComputeTokens(t *testing.T) {
	var a Agg
	add := func(tok int64) { a.Ok++; a.Tok[TokBucket(tok)]++ }
	add(0)
	add(0)
	add(50)
	add(799)
	add(800)
	add(5000)
	a.Err = 2
	m := Compute(&a, Thresholds{SmallTok: 800, QuotaPerUnit: 500000})
	if m.Zero != 2 || m.Small != 2 || m.Large != 2 {
		t.Fatalf("zero/small/large = %d/%d/%d", m.Zero, m.Small, m.Large)
	}
	if math.Abs(m.ErrRate-0.25) > 1e-9 {
		t.Fatalf("err rate %v", m.ErrRate)
	}
}

func TestComputeSuccess(t *testing.T) {
	var a Agg
	ok := func(tok int64, stream, interrupted bool) {
		a.Ok++
		a.Tok[TokBucket(tok)]++
		if stream {
			a.Stream++
		}
		if interrupted {
			a.StreamErr++
			a.StopTok[TokBucket(tok)]++
		}
	}
	ok(0, true, true)      // interrupted with no output: counted once, as interruption
	ok(300, true, true)    // interrupted small: interruption
	ok(3000, true, true)   // interrupted large: interruption
	ok(0, false, false)    // zero
	ok(500, true, false)   // small
	ok(500, false, false)  // small
	ok(1200, true, false)  // success
	ok(5000, false, false) // success
	ok(900, true, false)   // success
	a.Err = 1              // channel error
	m := Compute(&a, Thresholds{SmallTok: 800})
	if m.Req != 10 || m.Succ != 3 || m.BadZero != 1 || m.BadSmall != 2 || m.StreamErr != 3 || m.Err != 1 {
		t.Fatalf("req %d succ %d zero %d small %d serr %d err %d", m.Req, m.Succ, m.BadZero, m.BadSmall, m.StreamErr, m.Err)
	}
	if m.Succ+m.Err+m.StreamErr+m.BadZero+m.BadSmall != m.Req {
		t.Fatal("breakdown does not add up")
	}
	if math.Abs(m.SuccRate-0.3) > 1e-9 {
		t.Fatalf("succ rate %v", m.SuccRate)
	}

	// a higher small-token threshold moves the 900-token request to "small"
	if m := Compute(&a, Thresholds{SmallTok: 1000}); m.Succ != 2 || m.BadSmall != 3 {
		t.Fatalf("threshold 1000: succ %d small %d", m.Succ, m.BadSmall)
	}

	// models without token stats (Tok zeroed): only errors and interruptions count
	b := Agg{Ok: 10, Stream: 4, StreamErr: 1, Err: 2}
	if m := Compute(&b, Thresholds{SmallTok: 800}); m.Succ != 9 || m.BadZero != 0 || m.BadSmall != 0 {
		t.Fatalf("excluded: succ %d", m.Succ)
	}

	// no requests
	if m := Compute(&Agg{}, Thresholds{SmallTok: 800}); m.SuccRate != -1 {
		t.Fatalf("empty succ rate %v", m.SuccRate)
	}
}

func TestComputeUserView(t *testing.T) {
	var a Agg
	ok := func(tok int64, attempt int) {
		a.Ok++
		a.Stream++
		a.Tok[TokBucket(tok)]++
		if attempt > 1 {
			a.ContOk++
		}
	}
	errLog := func(status, attempt int, retried bool) {
		a.Err++
		if attempt > 1 {
			a.ContErr++
		}
		if retried {
			a.ErrRetried++
		} else {
			a.UErr[UErrBucket(status)]++
		}
	}
	// request 1: 429 on channel A, retried, success on channel B
	errLog(429, 1, true)
	ok(1500, 2)
	// request 2: 503, retried, 500 again, retried, final 502
	errLog(503, 1, true)
	errLog(500, 2, true)
	errLog(502, 3, false)
	// request 3: user error 400 (no retry)
	errLog(400, 1, false)
	// request 4: success first try, request 5: small output
	ok(3000, 1)
	ok(100, 1)
	// request 6: client disconnected mid-stream
	a.Ok++
	a.Stream++
	a.Cancel++
	a.Tok[TokBucket(50)]++
	a.StopTok[TokBucket(50)]++
	// request 7: retried, but the retry never logged anything (orphan)
	errLog(503, 1, true)

	m := Compute(&a, Thresholds{SmallTok: 800, UserErrStatus: []int{400, 413}})
	// channel view: 10 attempts, 1 cancelled -> 9 counted, 2 successes
	if m.Req != 10 || m.Succ != 2 || m.Err != 6 || m.BadSmall != 1 || m.Cancel != 1 {
		t.Fatalf("channel: req %d succ %d err %d small %d cancel %d", m.Req, m.Succ, m.Err, m.BadSmall, m.Cancel)
	}
	if math.Abs(m.SuccRate-2.0/9) > 1e-9 {
		t.Fatalf("channel succ rate %v", m.SuccRate)
	}
	// user view: 7 requests; 400 and the cancel are excluded -> 5 counted:
	// 2 successes, 2 final errors (502 + orphan), 1 small
	if m.UReq != 7 || m.UUserErr != 1 || m.UErr != 2 || m.UBase != 5 || m.Rescued != 1 || m.ErrRetried != 4 {
		t.Fatalf("user: req %d usererr %d err %d base %d rescued %d retried %d", m.UReq, m.UUserErr, m.UErr, m.UBase, m.Rescued, m.ErrRetried)
	}
	if m.Succ+m.UErr+m.StreamErr+m.BadZero+m.BadSmall != m.UBase {
		t.Fatal("user breakdown does not add up")
	}
	if math.Abs(m.USuccRate-0.4) > 1e-9 || math.Abs(m.UErrRate-0.4) > 1e-9 {
		t.Fatalf("user rates %v %v", m.USuccRate, m.UErrRate)
	}
	if m.UErrByStatus["400"] != 1 || m.UErrByStatus["502"] != 1 || m.UErrByStatus["other"] != 1 {
		t.Fatalf("by status %v", m.UErrByStatus)
	}

	// rows from before the retry counters: every error is final
	old := Agg{Ok: 8, Err: 2}
	old.Tok[TokBucket(1000)] = 8
	if m := Compute(&old, Thresholds{SmallTok: 800}); m.UReq != 10 || m.UErr != 2 || math.Abs(m.USuccRate-0.8) > 1e-9 {
		t.Fatalf("legacy: %+v", m)
	}
}

func TestUErrBucket(t *testing.T) {
	if UErrBucket(400) != 0 || UErrBucket(504) != 11 || UErrBucket(418) != 12 || UErrBucket(524) != 13 || UErrBucket(0) != 14 || UErrBucket(302) != 14 {
		t.Fatal("buckets")
	}
	for i := 0; i < UErrBuckets; i++ {
		if uerrLabel(i) == "" {
			t.Fatal(i)
		}
	}
}

func TestComputeCost(t *testing.T) {
	a := Agg{Ok: 4, Quota: 1500000, Paid: 3, Refund: 500000}
	m := Compute(&a, Thresholds{QuotaPerUnit: 500000, SmallTok: 800})
	if m.Cost != 2 || m.AvgCost != 1 || m.Refund != 1 {
		t.Fatalf("cost=%v avg=%v refund=%v", m.Cost, m.AvgCost, m.Refund)
	}
}

func TestSlowAndPercentile(t *testing.T) {
	var a Agg
	for _, ms := range []int64{500, 1500, 2500, 9000, 10000, 12000, 200000} {
		a.Frt[EdgeBucket(ms, FrtEdgesMs)]++
		a.FrtSum += ms
		a.FrtCnt++
	}
	m := Compute(&a, Thresholds{FrtSlowMs: 10000, SmallTok: 800})
	if m.Frt.Slow != 3 {
		t.Fatalf("slow=%d", m.Frt.Slow)
	}
	if m.Frt.P99 != 120000 {
		t.Fatalf("p99 open bucket = %v", m.Frt.P99)
	}
	if m.Frt.P50 < 8000 || m.Frt.P50 > 10000 {
		t.Fatalf("p50=%v", m.Frt.P50)
	}
}

func TestNoDataRates(t *testing.T) {
	m := Compute(&Agg{}, Thresholds{SmallTok: 800})
	if m.ErrRate != -1 || m.ZeroRate != -1 || m.Frt.SlowRate != -1 {
		t.Fatalf("%+v", m)
	}
}

func TestSpeed(t *testing.T) {
	var a Agg
	a.AddGenSpeed(1000, 12, 2000)  // 1000 tok over 10 s
	a.AddGenSpeed(3000, 22, 2000)  // 3000 tok over 20 s
	a.AddGenSpeed(4000, 30, 29600) // fake streaming (0.4 s generation): ignored
	a.AddGenSpeed(0, 30, 2000)     // no output: ignored
	a.AddGenSpeed(500, 10, -1000)  // no valid frt: ignored
	m := Compute(&a, Thresholds{SmallTok: 800})
	if math.Abs(m.GenSpeed-4000.0/30) > 1e-9 || m.GenSpeedN != 2 {
		t.Fatalf("gen speed %v n=%d", m.GenSpeed, m.GenSpeedN)
	}
	if e := Compute(&Agg{}, Thresholds{SmallTok: 800}); e.GenSpeed != -1 || e.FlowStream != -1 || e.FlowNonStream != -1 {
		t.Fatal("no data should be -1")
	}
}

// Flow speed must match new-api's log page: completion_tokens / use_time.
func TestFlowLikeNewAPI(t *testing.T) {
	var a Agg
	a.AddFlow(true, 4096, 28) // 146.3 t/s
	a.AddFlow(true, 900, 30)  // 30 t/s
	a.AddFlow(true, 0, 29)    // 0 tokens: skipped (new-api shows "—")
	a.AddFlow(true, 100, 0)   // use_time 0: skipped
	a.AddFlow(false, 600, 20) // non-stream 30 t/s
	m := Compute(&a, Thresholds{SmallTok: 800})
	if m.FlowStreamN != 2 || math.Abs(m.FlowStream-(4096.0/28+30)/2) > 0.01 {
		t.Fatalf("flow stream %v n=%d", m.FlowStream, m.FlowStreamN)
	}
	if m.FlowNonStream != 30 || m.FlowNonStreamN != 1 {
		t.Fatalf("flow non-stream %v", m.FlowNonStream)
	}
	if a.Flow[EdgeBucket(146, FlowEdges)] != 1 || a.Flow[EdgeBucket(30, FlowEdges)] != 1 {
		t.Fatalf("histogram %v", a.Flow)
	}
}
