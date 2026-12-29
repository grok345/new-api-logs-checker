package collector

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/source"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// fakeSource is an in-memory Source; rows with hidden=true are "uncommitted".
type fakeSource struct {
	mu     sync.Mutex
	rows   map[int64]source.Row
	hidden map[int64]bool
	chans  []source.Channel
}

func newFake() *fakeSource {
	return &fakeSource{rows: map[int64]source.Row{}, hidden: map[int64]bool{}}
}

func (f *fakeSource) add(r source.Row, hidden bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[r.ID] = r
	if hidden {
		f.hidden[r.ID] = true
	}
}

func (f *fakeSource) reveal(id int64) {
	f.mu.Lock()
	delete(f.hidden, id)
	f.mu.Unlock()
}

func (f *fakeSource) visible() []source.Row {
	var out []source.Row
	for id, r := range f.rows {
		if !f.hidden[id] {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (f *fakeSource) MaxID(context.Context) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var m int64
	for _, r := range f.visible() {
		m = max(m, r.ID)
	}
	return m, nil
}
func (f *fakeSource) FirstIDSince(context.Context, int64) (int64, bool, error) { return 0, false, nil }
func (f *fakeSource) FetchAfter(_ context.Context, after int64, limit int) ([]source.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []source.Row
	for _, r := range f.visible() {
		if r.ID > after && len(out) < limit {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeSource) FetchBefore(_ context.Context, before int64, limit int) ([]source.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.visible()
	var out []source.Row
	for i := len(v) - 1; i >= 0 && len(out) < limit; i-- {
		if v[i].ID < before {
			out = append(out, v[i])
		}
	}
	return out, nil
}
func (f *fakeSource) FetchIDs(_ context.Context, ids []int64) ([]source.Row, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []source.Row
	for _, id := range ids {
		if r, ok := f.rows[id]; ok && !f.hidden[id] {
			out = append(out, r)
		}
	}
	return out, nil
}
func (f *fakeSource) Channels(context.Context) ([]source.Channel, error) { return f.chans, nil }
func (f *fakeSource) Ping(context.Context) error                         { return nil }
func (f *fakeSource) Close() error                                       { return nil }

func setup(t *testing.T) (*Collector, *fakeSource, *store.Store, *time.Time) {
	t.Helper()
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	src := newFake()
	s := settings.Default()
	c := New(src, st, func() *settings.Settings { return s }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now()
	c.now = func() time.Time { return now }
	return c, src, st, &now
}

func consume(id, ts int64, ch int64, model string, tokens int64, stream bool, other string) source.Row {
	return source.Row{ID: id, Type: 2, CreatedAt: ts, Group: "vip", ChannelID: ch, Model: model,
		CompletionTokens: tokens, Quota: 1000, UseTime: 12, IsStream: stream, Other: other}
}

func TestLivePollWithGaps(t *testing.T) {
	c, src, st, now := setup(t)
	ctx := context.Background()
	ts := now.Unix() - 30
	src.add(consume(1, ts, 7, "m", 0, true, `{"frt":2500,"stream_status":{"status":"ok"}}`), false)
	if err := c.init(ctx); err != nil {
		t.Fatal(err)
	}
	if c.Status().Cursor != 1 {
		t.Fatal("cursor should start at MAX(id)")
	}
	// id 2 commits late, id 3 visible; id 4 is an error log
	src.add(consume(2, ts, 7, "m", 900, true, `{"frt":12000,"upstream_model_name":"m-up","stream_status":{"status":"error","end_reason":"timeout"}}`), true)
	src.add(consume(3, ts, 7, "m", 300, false, `{"frt":-1000}`), false)
	src.add(source.Row{ID: 4, Type: 5, CreatedAt: ts, Group: "vip", ChannelID: 7, Model: "m",
		Content: "status_code=429, rate limited (request id: abc123def456ghi789jkl)", Other: `{"status_code":429}`}, false)
	src.add(source.Row{ID: 5, Type: 3, CreatedAt: ts}, false) // manage log: ignored

	thr := newThrottle(time.Millisecond, time.Millisecond)
	if _, err := c.pollOnce(ctx, settings.Default(), thr); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.Cursor != 5 || st.Gaps != 1 {
		t.Fatalf("cursor=%d gaps=%d", st.Cursor, st.Gaps)
	}
	src.reveal(2)
	*now = now.Add(10 * time.Second)
	if _, err := c.pollOnce(ctx, settings.Default(), thr); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.Gaps != 0 || st.GapRecovered != 1 {
		t.Fatalf("gaps=%d recovered=%d", st.Gaps, st.GapRecovered)
	}
	// row 1 was before the cursor (initial MAX) -> backfill's job, not live
	from := timeutil.FloorHour(ts) - 3600
	aggs, err := st.QueryAgg(ctx, from, now.Unix()+3600, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	m := aggs[store.Key{Grp: "vip", Channel: 7, Model: "m", Upstream: "m"}]
	up := aggs[store.Key{Grp: "vip", Channel: 7, Model: "m", Upstream: "m-up"}]
	if m == nil || up == nil {
		t.Fatalf("missing series: %+v", aggs)
	}
	if m.Ok != 1 || m.Err != 1 || m.UtnCnt != 1 || m.FrtCnt != 0 {
		t.Fatalf("m: %+v", m)
	}
	if up.Ok != 1 || up.Stream != 1 || up.StreamErr != 1 || up.FrtCnt != 1 || up.FrtSum != 12000 || up.StopTok[metrics.TokBucket(900)] != 1 {
		t.Fatalf("up: %+v", up)
	}
	// flow (new-api formula): non-stream 300 tok / 12 s = 25 t/s; stream 900 / 12 = 75 t/s.
	// The streaming row's generation phase is 12s-12s = 0: excluded from generation speed.
	if m.FlowNSum != 25000 || m.FlowNCnt != 1 || up.FlowSSum != 75000 || up.FlowSCnt != 1 || up.SpdSCnt != 0 {
		t.Fatalf("speed: m=%+v up=%+v", m, up)
	}
	errs, _ := st.QueryErrors(ctx, from, now.Unix()+3600, 0, store.ErrFilter{})
	if len(errs) != 2 {
		t.Fatalf("errors: %+v", errs)
	}
	for _, e := range errs {
		if e.Kind == "relay" && (e.Status != 429 || e.Text != "rate limited") {
			t.Fatalf("relay err: %+v", e)
		}
		if e.Kind == "stream" && e.Code != "timeout" {
			t.Fatalf("stream err: %+v", e)
		}
	}

	// restart: cursor and gaps are restored from the store
	c2 := New(src, st, c.settings, c.log)
	if err := c2.init(ctx); err != nil {
		t.Fatal(err)
	}
	if c2.Status().Cursor != 5 {
		t.Fatal("cursor not persisted")
	}
}

func TestRetriesAndCancel(t *testing.T) {
	c, src, st, now := setup(t)
	ctx := context.Background()
	if err := c.init(ctx); err != nil {
		t.Fatal(err)
	}
	ts := now.Unix() - 30
	pol := func(attempts int, last string) string {
		return fmt.Sprintf(`"admin_info":{"request_policy":[{"attempt":%d,"decision":{"action":"attempt"}},{"attempt":%d,"decision":{"action":%q}}]}`, attempts, attempts, last)
	}
	errRow := func(id, ch int64, status int, other string) source.Row {
		return source.Row{ID: id, Type: 5, CreatedAt: ts, Group: "vip", ChannelID: ch, Model: "m",
			Content: fmt.Sprintf("status_code=%d, x", status), Other: other}
	}
	// 429 on channel 7, retried, success on channel 8
	src.add(errRow(1, 7, 429, `{"status_code":429,`+pol(1, "retry")+`}`), false)
	src.add(consume(2, ts, 8, "m", 1500, true, `{"frt":900,"stream_status":{"status":"ok"},`+pol(2, "success")+`}`), false)
	// final 400 (no retry)
	src.add(errRow(3, 7, 400, `{"status_code":400,`+pol(1, "failure")+`}`), false)
	// client hung up mid-stream
	src.add(consume(4, ts, 8, "m", 30, true, `{"frt":900,"stream_status":{"status":"error","end_reason":"client_gone"}}`), false)
	thr := newThrottle(time.Millisecond, time.Millisecond)
	if _, err := c.pollOnce(ctx, settings.Default(), thr); err != nil {
		t.Fatal(err)
	}
	aggs, err := st.QueryAgg(ctx, timeutil.FloorHour(ts)-3600, now.Unix()+3600, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	a7 := aggs[store.Key{Grp: "vip", Channel: 7, Model: "m", Upstream: "m"}]
	a8 := aggs[store.Key{Grp: "vip", Channel: 8, Model: "m", Upstream: "m"}]
	if a7 == nil || a8 == nil {
		t.Fatalf("%+v", aggs)
	}
	if a7.Err != 2 || a7.ErrRetried != 1 || a7.UErr[metrics.UErrBucket(400)] != 1 || a7.UErr[metrics.UErrBucket(429)] != 0 {
		t.Fatalf("channel 7: %+v", a7)
	}
	if a8.Ok != 2 || a8.ContOk != 1 || a8.Cancel != 1 || a8.StreamErr != 0 || a8.StopTok[metrics.TokBucket(30)] != 1 {
		t.Fatalf("channel 8: %+v", a8)
	}
	// client_gone is not listed as a stream interruption
	errs, _ := st.QueryErrors(ctx, timeutil.FloorHour(ts)-3600, now.Unix()+3600, 0, store.ErrFilter{Kind: "stream"})
	if len(errs) != 0 {
		t.Fatalf("stream errors: %+v", errs)
	}
}

func TestGapExpires(t *testing.T) {
	c, src, _, now := setup(t)
	ctx := context.Background()
	if err := c.init(ctx); err != nil {
		t.Fatal(err)
	}
	ts := now.Unix()
	src.add(consume(2, ts, 1, "m", 10, false, `{}`), false) // id 1 never appears
	thr := newThrottle(time.Millisecond, time.Millisecond)
	c.pollOnce(ctx, settings.Default(), thr)
	if c.Status().Gaps != 1 {
		t.Fatal("expected gap")
	}
	*now = now.Add(gapTTL + time.Second)
	c.pollOnce(ctx, settings.Default(), thr)
	if c.Status().Gaps != 0 {
		t.Fatal("gap should expire")
	}
}

func TestBackfill(t *testing.T) {
	c, src, st, now := setup(t)
	ctx := context.Background()
	base := now.Unix()
	// 10 rows spread over the last 5 days, one row per 12h
	for i := int64(1); i <= 10; i++ {
		src.add(consume(i, base-(10-i)*12*3600, 3, "m", 1000, false, `{}`), false)
	}
	if err := c.init(ctx); err != nil {
		t.Fatal(err)
	}
	s := settings.Default()
	s.Collect.BackfillHours = 48
	s.Collect.BackfillDays = 3
	s.Collect.BatchSize = 3
	// make "now" outside the off-peak window
	*now = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return *now }
	base = now.Unix()
	src.rows = map[int64]source.Row{}
	for i := int64(1); i <= 10; i++ {
		src.add(consume(i, base-(10-i)*12*3600, 3, "m", 1000, false, `{}`), false)
	}
	st.SetStates(ctx, map[string]string{kInstallTs: itoa(base), kBfFloor: "11", kBfLowTs: itoa(base), kBfDone: "0"})

	thr := newThrottle(time.Millisecond, time.Millisecond)
	for i := 0; i < 10; i++ {
		if _, err := c.backfillOnce(ctx, s, thr); err != nil {
			t.Fatal(err)
		}
	}
	if ph := c.Status().Backfill.Phase; ph != "waiting_offpeak" {
		t.Fatalf("phase=%s", ph)
	}
	count := func() int64 {
		aggs, _ := st.QueryAgg(ctx, base-30*86400, base+3600, base-30*86400, nil)
		var n int64
		for _, a := range aggs {
			n += a.Ok
		}
		return n
	}
	// phase 1 covers rows within 48h: ages 0,12,24,36,48h -> 5 rows (48h boundary inclusive)
	if n := count(); n < 4 || n > 6 {
		t.Fatalf("phase1 rows = %d", n)
	}
	// off-peak: phase 2 continues to 3 days
	*now = time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	for i := 0; i < 10; i++ {
		if _, err := c.backfillOnce(ctx, s, thr); err != nil {
			t.Fatal(err)
		}
	}
	if ph := c.Status().Backfill.Phase; ph != "done" {
		t.Fatalf("phase=%s", ph)
	}
	if n := count(); n != 7 { // ages 0..72h -> 7 rows
		t.Fatalf("total rows = %d", n)
	}
}

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

func TestChannelEvents(t *testing.T) {
	c, src, _, _ := setup(t)
	ctx := context.Background()
	var events []ChannelEvent
	c.OnChannelEvent = func(e ChannelEvent) { events = append(events, e) }
	src.chans = []source.Channel{{ID: 1, Name: "a", Status: 1, Groups: "default,vip"}}
	prev, err := c.syncChannels(ctx, map[int64]*store.Channel{})
	if err != nil {
		t.Fatal(err)
	}
	src.chans = []source.Channel{{ID: 1, Name: "a", Status: 3, Groups: "default,vip", OtherInfo: `{"status_reason":"quota exceeded"}`}}
	if _, err := c.syncChannels(ctx, prev); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].Cur.Status != 3 || events[0].Cur.StatusReason != "quota exceeded" {
		t.Fatalf("%+v", events)
	}
}
