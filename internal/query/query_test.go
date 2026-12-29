package query

import (
	"context"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

func TestResolve(t *testing.T) {
	timeutil.Loc = time.UTC
	now := time.Date(2026, 3, 10, 15, 30, 20, 0, time.UTC)
	cur, prev, err := Resolve("1h", now)
	if err != nil {
		t.Fatal(err)
	}
	if cur.To != time.Date(2026, 3, 10, 15, 31, 0, 0, time.UTC).Unix() || cur.To-cur.From != 3600 || prev.To != cur.From {
		t.Fatalf("%+v %+v", cur, prev)
	}
	cur, prev, _ = Resolve("today", now)
	if cur.From != time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC).Unix() || prev.From != cur.From-86400 || prev.To-prev.From != cur.To-cur.From {
		t.Fatalf("today %+v %+v", cur, prev)
	}
	cur, prev, _ = Resolve("yesterday", now)
	if cur.To-cur.From != 86400 || prev.To != cur.From {
		t.Fatalf("yesterday %+v %+v", cur, prev)
	}
	if _, _, err := Resolve("bogus", now); err == nil {
		t.Fatal("expected error")
	}
}

func TestClassifier(t *testing.T) {
	c := NewClassifier([]settings.VendorRule{
		{Vendor: "A", Type: "name_contains", Keywords: []string{"vendora", "vendor a"}},
		{Vendor: "T", Type: "tag_equals", Value: "tagged"},
		{Vendor: "B", Type: "name_contains", Keywords: []string{"vb"}},
	})
	cases := []struct {
		name, tag, want string
	}{
		{"VendorA pro", "", "A"}, {"x vendor a", "", "A"}, {"something", "Tagged", "T"}, {"vb-1", "", "B"}, {"zzz", "", VendorUnmatched},
	}
	for _, cs := range cases {
		if got := c.Vendor(1, &store.Channel{Name: cs.name, Tag: cs.tag}); got != cs.want {
			t.Errorf("%q: got %q want %q", cs.name, got, cs.want)
		}
	}
	if c.Vendor(0, nil) != VendorNoChannel {
		t.Fatal("channel 0")
	}
	g := NewGlobSet([]string{"*embedding*", "dall-e*"})
	if !g.Match("BAAI/bge-Embedding-v2") || !g.Match("dall-e-3") || g.Match("gpt-4o") {
		t.Fatal("glob")
	}
}

// TestTree runs at fixed clock times across an hour so every combination of
// minute / 10-minute / hour tiers is exercised deterministically.
func TestTree(t *testing.T) {
	for _, m := range []int{0, 1, 2, 5, 9, 10, 11, 31, 59} {
		now := time.Date(2026, 5, 1, 10, m, 30, 0, time.UTC)
		t.Run(now.Format("15:04"), func(t *testing.T) { treeCase(t, now) })
	}
}

func treeCase(t *testing.T, now time.Time) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "q.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	ts := timeutil.FloorMinute(now.Unix() - 120)
	b := store.NewBatch()
	put := func(k store.Key, ok, errs, tok0, quota int64) {
		a := store.Agg(b.Min, store.TKey{Ts: ts, Key: k})
		a.Ok += ok
		a.Err += errs
		a.Tok[0] += tok0
		a.Tok[10] += ok - tok0
		a.Quota += quota
		a.Paid += ok
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(a)
	}
	put(store.Key{Grp: "vip", Channel: 1, Model: "m1", Upstream: "m1"}, 10, 2, 1, 5_000_000)
	put(store.Key{Grp: "vip", Channel: 1, Model: "m2", Upstream: "m2-up"}, 5, 0, 0, 500_000)
	put(store.Key{Grp: "vip", Channel: 2, Model: "m1", Upstream: "m1"}, 4, 4, 0, 0)
	put(store.Key{Grp: "vip", Channel: 0, Model: "m1", Upstream: "m1"}, 0, 7, 0, 0)
	put(store.Key{Grp: "default", Channel: 3, Model: "text-embedding-3", Upstream: "text-embedding-3"}, 3, 0, 3, 300)
	b.Msgs["fp"] = store.Msg{Kind: "relay", Text: "boom", Ts: ts}
	// like the collector, write both resolutions (a range may align to whole hours)
	for _, e := range []struct {
		ch     int64
		status int
		n      int64
	}{{1, 503, 2}, {2, 429, 4}} {
		k := store.Key{Grp: "vip", Channel: e.ch, Model: "m1", Upstream: "m1"}
		b.ErrMin[store.ErrKey{Ts: ts, Key: k, Kind: "relay", Status: e.status, FP: "fp"}] = e.n
		b.ErrHour[store.ErrKey{Ts: timeutil.FloorHour(ts), Key: k, Kind: "relay", Status: e.status, FP: "fp"}] = e.n
	}
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveChannels(ctx, []store.Channel{{ID: 1, Name: "VendorA pro", Status: 1}, {ID: 2, Name: "other", Status: 3, StatusReason: "auto"}, {ID: 3, Name: "emb", Status: 1}}); err != nil {
		t.Fatal(err)
	}
	s := settings.Default()
	s.Vendors = []settings.VendorRule{{Vendor: "A", Type: "name_contains", Keywords: []string{"vendora"}}}
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	res, err := e.Tree(ctx, "1h", nil, true, TreeOptions{Mode: ModeChannel})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Groups) != 2 || res.Groups[0].Name != "vip" {
		t.Fatalf("groups: %+v", res.Groups)
	}
	vip := res.Groups[0]
	if vip.M.Ok != 19 || vip.M.Err != 6 { // channel-0 errors excluded from group totals
		t.Fatalf("vip totals %+v", vip.M)
	}
	if len(vip.Children) != 3 || vip.Children[0].Name != "A" || vip.Children[2].Name != VendorNoChannel {
		names := []string{}
		for _, c := range vip.Children {
			names = append(names, c.Name)
		}
		t.Fatalf("vendors %v", names)
	}
	a := vip.Children[0]
	ch := a.Children[0]
	if ch.ChannelID != 1 || len(ch.Children) != 2 {
		t.Fatalf("channel %+v", ch)
	}
	var m2 *Node
	for _, m := range ch.Children {
		if m.Model == "m2" {
			m2 = m
		}
	}
	if m2 == nil || len(m2.Children) != 0 || m2.Upstream != "m2-up" {
		t.Fatalf("single upstream should be folded into the model row: %+v", m2)
	}
	if m2.Returned[0].Name != "m2-up" || m2.Returned[0].Cnt != 5 {
		t.Fatalf("returned %+v", m2.Returned)
	}
	if a.M.Cost != 11 {
		t.Fatalf("vendor cost %v", a.M.Cost)
	}
	def := res.Groups[1]
	emb := def.Children[0].Children[0].Children[0]
	if !emb.TokExcluded || emb.M.ZeroRate != -1 {
		t.Fatalf("embedding should be excluded from token stats: %+v", emb.M)
	}
	if vip.P == nil {
		t.Fatal("prev missing")
	}

	er, err := e.Errors(ctx, ErrFilter{Range: "1h", Groups: []string{"vip"}, Vendor: "A"}, 5, 3)
	if err != nil {
		t.Fatal(err)
	}
	if er.RelayTotal != 2 || len(er.Relay) != 1 || er.Relay[0].Key != "503" {
		t.Fatalf("errors %+v", er)
	}
	er, _ = e.Errors(ctx, ErrFilter{Range: "1h", Groups: []string{"vip"}}, 5, 3)
	if er.RelayTotal != 6 || er.Relay[0].Key != "429" {
		t.Fatalf("errors all %+v", er)
	}
}

func TestTreeModelModePriorityAndBaseline(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "m.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 30, 0, time.UTC)
	ts := timeutil.FloorMinute(now.Unix() - 120)
	b := store.NewBatch()
	put := func(ch int64, model string, n int, tokens, useTime int64) {
		k := store.Key{Grp: "vip", Channel: ch, Model: model, Upstream: model}
		var a metrics.Agg
		for i := 0; i < n; i++ {
			a.Ok++
			a.Stream++
			a.Tok[metrics.TokBucket(tokens)]++
			a.AddFlow(true, tokens, useTime)
		}
		store.Agg(b.Min, store.TKey{Ts: ts, Key: k}).Add(&a)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(&a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(&a)
	}
	put(1, "model-x", 30, 1000, 10) // 100 t/s
	put(2, "model-x", 30, 1000, 40) // 25 t/s  -> too slow
	put(3, "model-x", 5, 1000, 4)   // 250 t/s but too few samples
	put(1, "model-y", 30, 600, 10)  // 60 t/s, no baseline
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{
		{ID: 1, Name: "a-low", Status: 1, Priority: 1},
		{ID: 2, Name: "b-high", Status: 1, Priority: 10},
		{ID: 3, Name: "c-mid", Status: 1, Priority: 5},
	})
	s := settings.Default()
	s.Metrics.SpeedBaselines = []settings.SpeedBaseline{{Pattern: "model-x*", Baseline: 100, Deviation: 30}}
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	res, err := e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel})
	if err != nil {
		t.Fatal(err)
	}
	g := res.Groups[0]
	if g.Children[0].Level != LevelModel || g.Children[0].Model != "model-x" {
		t.Fatalf("model mode: first child %+v", g.Children[0])
	}
	mx := g.Children[0]
	var order []int64
	for _, c := range mx.Children {
		order = append(order, c.ChannelID)
	}
	if len(order) != 3 || order[0] != 2 || order[1] != 3 || order[2] != 1 {
		t.Fatalf("channels must be sorted by priority desc, got %v", order)
	}
	high := mx.Children[0]
	if high.Priority != 10 || high.SpeedFlag != "slow" || high.SpeedRef == nil || high.Filter.Channel != 2 || len(high.Filter.Models) != 1 || high.Filter.Models[0] != "model-x" {
		t.Fatalf("slow channel: %+v", high)
	}
	if mx.Children[1].SpeedFlag != "" {
		t.Fatal("too few samples must not be flagged")
	}
	if mx.Children[2].SpeedFlag != "" || math.Abs(mx.Children[2].M.FlowStream-100) > 0.01 {
		t.Fatalf("baseline channel: %+v", mx.Children[2].M)
	}
	if mx.Filter.Channel != 0 || mx.Filter.NoChannel || len(mx.Filter.Models) != 1 || mx.Filter.Models[0] != "model-x" {
		t.Fatalf("model-mode model filter %+v", mx.Filter)
	}
	if mx.H == nil || len(mx.H.Flow) != metrics.FlowBuckets {
		t.Fatal("histograms on every level")
	}

	// channel mode: channels inside a vendor are sorted by priority as well
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeChannel})
	v := res.Groups[0].Children[0]
	if v.Children[0].ChannelID != 2 || v.Children[len(v.Children)-1].ChannelID != 1 {
		t.Fatalf("channel mode priority order wrong")
	}
	if v.Children[0].Children[0].SpeedFlag != "slow" {
		t.Fatal("model row under slow channel must be flagged")
	}
}

func TestTreeModelModeMergesSuffixes(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "merge.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 30, 0, time.UTC)
	ts := timeutil.FloorMinute(now.Unix() - 120)
	b := store.NewBatch()
	put := func(ch int64, model string, ok int64) {
		k := store.Key{Grp: "vip", Channel: ch, Model: model, Upstream: model}
		a := metrics.Agg{Ok: ok}
		a.Tok[5] = ok
		store.Agg(b.Min, store.TKey{Ts: ts, Key: k}).Add(&a)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(&a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(&a)
		b.RetHour[store.RetKey{Ts: timeutil.FloorHour(ts), Key: k, Returned: model + "-ret"}] = 1
		b.RetMin[store.RetKey{Ts: ts, Key: k, Returned: model + "-ret"}] = 1
	}
	put(1, "gemini-3.8-flash", 10)
	put(1, "gemini-3.8-flash-1", 5) // same channel serves both names
	put(2, "gemini-3.8-flash-1", 7)
	put(2, "gpt-4", 3)
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{{ID: 1, Name: "a", Status: 1, Priority: 5}, {ID: 2, Name: "b", Status: 1, Priority: 9}})
	s := settings.Default()
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	res, err := e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel})
	if err != nil {
		t.Fatal(err)
	}
	models := map[string]*Node{}
	for _, m := range res.Groups[0].Children {
		models[m.Name] = m
	}
	if len(models) != 2 || models["gpt-4"] == nil {
		t.Fatalf("expected 2 models after merging, got %v", len(models))
	}
	g := models["gemini-3.8-flash"]
	if g == nil || g.M.Ok != 22 || len(g.Merged) != 2 || len(g.Filter.Models) != 2 {
		t.Fatalf("merged model: %+v", g)
	}
	ch1 := g.Children[1] // priority 5 sorts after channel 2 (priority 9)
	if ch1.ChannelID != 1 || ch1.M.Ok != 15 || len(ch1.Filter.Models) != 2 {
		t.Fatalf("channel serving both names must aggregate both: %+v", ch1)
	}
	// channel mode keeps the real names
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeChannel})
	n := 0
	for _, v := range res.Groups[0].Children {
		for _, c := range v.Children {
			n += len(c.Children)
		}
	}
	if n != 4 {
		t.Fatalf("channel mode must not merge, got %d model rows", n)
	}
	// errors for the merged row cover every original name
	b2 := store.NewBatch()
	for _, m := range []string{"gemini-3.8-flash", "gemini-3.8-flash-1"} {
		k := store.Key{Grp: "vip", Channel: 2, Model: m, Upstream: m}
		b2.Msgs["fp"] = store.Msg{Kind: "relay", Text: "boom", Ts: ts}
		b2.ErrMin[store.ErrKey{Ts: ts, Key: k, Kind: "relay", Status: 503, FP: "fp"}] = 2
		b2.ErrHour[store.ErrKey{Ts: timeutil.FloorHour(ts), Key: k, Kind: "relay", Status: 503, FP: "fp"}] = 2
	}
	st.Apply(ctx, b2)
	er, err := e.Errors(ctx, ErrFilter{Range: "1h", Groups: []string{"vip"}, Models: g.Filter.Models}, 5, 3)
	if err != nil || er.RelayTotal != 4 {
		t.Fatalf("merged errors: %v %+v", err, er)
	}
}

func TestTreeIdleChannels(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "idle.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 30, 0, time.UTC)
	ts := timeutil.FloorMinute(now.Unix() - 120)
	prevTs := ts - 3600 // inside the comparison window of "1h"
	b := store.NewBatch()
	put := func(at int64, ch int64, model string, ok int64) {
		k := store.Key{Grp: "vip", Channel: ch, Model: model, Upstream: model}
		a := metrics.Agg{Ok: ok}
		store.Agg(b.Min, store.TKey{Ts: at, Key: k}).Add(&a)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(at), Key: k}).Add(&a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(at), Key: k}).Add(&a)
	}
	put(ts, 1, "m-4", 10)
	put(prevTs, 3, "m-4", 4) // channel 3 had traffic last period only
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{
		{ID: 1, Name: "busy", Status: 1, Priority: 10, Groups: []string{"vip"}, Models: "m-4"},
		{ID: 2, Name: "standby", Status: 1, Priority: 5, Groups: []string{"vip", "default"}, Models: "m-4, m-4-1"},
		{ID: 3, Name: "dropped", Status: 1, Priority: 7, Groups: []string{"vip"}, Models: "m-4"},
		{ID: 4, Name: "off", Status: 2, Priority: 9, Groups: []string{"vip"}, Models: "m-4"},
		{ID: 5, Name: "other-group", Status: 1, Priority: 99, Groups: []string{"default"}, Models: "m-4"},
		{ID: 6, Name: "other-model", Status: 1, Priority: 99, Groups: []string{"vip"}, Models: "x-9"},
	})
	s := settings.Default()
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	ids := func(nodes []*Node) (out []int64) {
		for _, n := range nodes {
			out = append(out, n.ChannelID)
		}
		return
	}
	// channel mode, enabled idle channels: sorted by priority among the busy one
	res, err := e.Tree(ctx, "1h", nil, true, TreeOptions{Mode: ModeChannel, Idle: IdleEnabled})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Groups) != 1 {
		t.Fatalf("groups without traffic must not appear: %d", len(res.Groups))
	}
	chs := res.Groups[0].Children[0].Children
	got := ids(chs)
	// channel mode lists every channel of the group (any model), by priority:
	// 6 (99, idle) · 1 (10, busy) · 3 (7, idle) · 2 (5, idle); 4 is disabled, 5 is in another group
	if len(got) != 4 || got[0] != 6 || got[1] != 1 || got[2] != 3 || got[3] != 2 {
		t.Fatalf("channel mode idle order: %v", got)
	}
	var dropped *Node
	for _, c := range chs {
		if c.ChannelID == 3 {
			dropped = c
		}
		if c.ChannelID == 4 || c.ChannelID == 5 {
			t.Fatalf("disabled / other-group channel must not be listed: %d", c.ChannelID)
		}
	}
	if dropped == nil || !dropped.Idle || dropped.M.Req != 0 || dropped.P == nil || dropped.P.Ok != 4 {
		t.Fatalf("idle channel with previous traffic: %+v", dropped)
	}
	if chs[1].Idle || !chs[0].Idle {
		t.Fatal("idle flags wrong")
	}

	// all: disabled channel 4 appears too
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeChannel, Idle: IdleAll})
	if got := ids(res.Groups[0].Children[0].Children); len(got) != 5 {
		t.Fatalf("idle=all: %v", got)
	}

	// model mode: only channels supporting the model (via merge: "m-4-1" → "m-4")
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel, Idle: IdleEnabled})
	m := res.Groups[0].Children[0]
	got = ids(m.Children)
	if m.Model != "m-4" || len(got) != 3 || got[0] != 1 || got[1] != 3 || got[2] != 2 {
		t.Fatalf("model mode idle channels: model=%s %v", m.Model, got)
	}

	// none: only channels with data
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel})
	if got := ids(res.Groups[0].Children[0].Children); len(got) != 1 {
		t.Fatalf("idle=none: %v", got)
	}
}

func TestTreeUserView(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "user.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 30, 0, time.UTC)
	ts := timeutil.FloorMinute(now.Unix() - 120)
	b := store.NewBatch()
	put := func(ch int64, a metrics.Agg) {
		k := store.Key{Grp: "vip", Channel: ch, Model: "m", Upstream: "m"}
		store.Agg(b.Min, store.TKey{Ts: ts, Key: k}).Add(&a)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(&a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(&a)
	}
	// channel 1: 4 errors, all retried; channel 2: 6 successes, 4 of them after a retry
	put(1, metrics.Agg{Err: 4, ErrRetried: 4})
	ok := metrics.Agg{Ok: 6, ContOk: 4}
	ok.Tok[12] = 6
	put(2, ok)
	// never reached a channel: final 503
	noch := metrics.Agg{Err: 2}
	noch.UErr[metrics.UErrBucket(503)] = 2
	put(0, noch)
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{{ID: 1, Name: "a", Status: 1}, {ID: 2, Name: "b", Status: 1}})
	s := settings.Default()
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	res, err := e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel})
	if err != nil {
		t.Fatal(err)
	}
	g := res.Groups[0]
	// channel view of the group excludes the no-channel errors: 6 ok / 10 attempts
	if !g.UserView || g.M.Req != 10 || math.Abs(g.M.SuccRate-0.6) > 1e-9 {
		t.Fatalf("group channel view: uv=%v req=%d succ=%v", g.UserView, g.M.Req, g.M.SuccRate)
	}
	// user view includes them: 6 ok + 2 final errors
	if g.M.UReq != 8 || math.Abs(g.M.USuccRate-0.75) > 1e-9 || g.M.Rescued != 4 {
		t.Fatalf("group user view: %+v", g.M)
	}
	m := g.Children[0]
	if !m.UserView || m.M.UReq != 8 || m.Children[0].UserView {
		t.Fatalf("model row: uv=%v ureq=%d", m.UserView, m.M.UReq)
	}
	// channel mode: only the group has a user view
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeChannel})
	if !res.Groups[0].UserView || res.Groups[0].Children[0].UserView {
		t.Fatal("channel mode user view")
	}
}

func TestTreeModelModeSortsModelsByCost(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "cost.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 30, 0, time.UTC)
	ts := timeutil.FloorMinute(now.Unix() - 120)
	b := store.NewBatch()
	put := func(ch int64, model string, n, quota int64) {
		k := store.Key{Grp: "vip", Channel: ch, Model: model, Upstream: model}
		a := metrics.Agg{Ok: n, Quota: n * quota, Paid: n}
		a.Tok[12] = n
		store.Agg(b.Min, store.TKey{Ts: ts, Key: k}).Add(&a)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(&a)
		store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(&a)
	}
	put(1, "cheap-busy", 100, 1_000)   // $0.2
	put(1, "pricey-rare", 10, 500_000) // $10
	put(2, "pricey-rare", 5, 500_000)  // $5
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{{ID: 1, Name: "low", Status: 1, Priority: 1}, {ID: 2, Name: "high", Status: 1, Priority: 9}})
	s := settings.Default()
	e := NewEngine(st, func() *settings.Settings { return s })
	e.now = func() time.Time { return now }

	res, _ := e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeModel})
	models := res.Groups[0].Children
	if models[0].Name != "pricey-rare" || models[1].Name != "cheap-busy" {
		t.Fatalf("by model: most expensive first, got %s, %s", models[0].Name, models[1].Name)
	}
	if chs := models[0].Children; chs[0].ChannelID != 2 || chs[1].ChannelID != 1 {
		t.Fatal("channels under a model: by priority, high first")
	}
	// by channel: models under a channel keep the request-count order
	res, _ = e.Tree(ctx, "1h", nil, false, TreeOptions{Mode: ModeChannel})
	var low *Node
	for _, c := range res.Groups[0].Children[0].Children {
		if c.ChannelID == 1 {
			low = c
		}
	}
	if low == nil || low.Children[0].Name != "cheap-busy" {
		t.Fatal("by channel: models by requests")
	}
}
