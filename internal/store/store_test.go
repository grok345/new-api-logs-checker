package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestSpans(t *testing.T) {
	timeutil.Loc = time.UTC
	h := int64(1_800_000_000) - int64(1_800_000_000)%3600
	// inside a single 10-minute bucket: minutes only
	sp := Spans(h+60, h+300, 0)
	if len(sp) != 1 || sp[0].Res != ResMinute {
		t.Fatalf("%+v", sp)
	}
	// crossing hours: minute edge + hours + minute edge
	sp = Spans(h+600, h+3*3600+120, 0)
	if len(sp) != 3 || sp[0].Hourly() || !sp[1].Hourly() || sp[2].Hourly() || sp[1].From != h+3600 || sp[1].To != h+3*3600 {
		t.Fatalf("%+v", sp)
	}
	// aggregates use the 10-minute tier for the hour remainders
	sp = AggSpans(h+60*7, h+3*3600+60*25, 0)
	want := []Span{{ResMinute, h + 420, h + 600}, {ResTen, h + 600, h + 3600}, {ResHour, h + 3600, h + 3*3600}, {ResTen, h + 3*3600, h + 3*3600 + 1200}, {ResMinute, h + 3*3600 + 1200, h + 3*3600 + 1500}}
	if len(sp) != len(want) {
		t.Fatalf("%+v", sp)
	}
	for i := range want {
		if sp[i] != want[i] {
			t.Fatalf("span %d: %+v want %+v", i, sp[i], want[i])
		}
	}
	// contiguous and complete
	for i := 1; i < len(sp); i++ {
		if sp[i].From != sp[i-1].To {
			t.Fatal("gap between spans")
		}
	}
	// older than minute retention: widened to whole hours
	sp = Spans(h+600, h+3*3600+120, h+7200)
	if !sp[0].Hourly() || sp[0].From != h {
		t.Fatalf("%+v", sp)
	}
}

func TestApplyAndQuery(t *testing.T) {
	timeutil.Loc = time.UTC
	s := openTest(t)
	ctx := context.Background()
	h := int64(1_800_000_000) - int64(1_800_000_000)%3600
	k := Key{Grp: "vip", Channel: 7, Model: "m", Upstream: "m-up"}

	for i := 0; i < 2; i++ { // apply twice -> additive
		b := NewBatch()
		a := Agg(b.Min, TKey{h + 60, k})
		a.Ok, a.Quota, a.Tok[3] = 2, 100, 2
		Agg(b.Ten, TKey{h, k}).Add(a)
		Agg(b.Hour, TKey{h, k}).Add(a)
		fp := "fp1"
		b.Msgs[fp] = Msg{Kind: "relay", Text: "rate limited", Ts: h + 60}
		b.ErrMin[ErrKey{h + 60, k, "relay", 429, "", fp}] = 3
		b.ErrHour[ErrKey{h, k, "relay", 429, "", fp}] = 3
		b.RetMin[RetKey{h + 60, k, "m-ret"}] = 2
		b.RetHour[RetKey{h, k, "m-ret"}] = 2
		b.Groups["vip"] = h + 60
		b.State["cursor"] = "42"
		if err := s.Apply(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.QueryAgg(ctx, h, h+3600, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if a := got[k]; a == nil || a.Ok != 4 || a.Quota != 200 || a.Tok[3] != 4 {
		t.Fatalf("%+v", got[k])
	}
	got, _ = s.QueryAgg(ctx, h, h+120, 0, []string{"other"})
	if len(got) != 0 {
		t.Fatal("group filter")
	}
	errs, err := s.QueryErrors(ctx, h, h+3600, 0, ErrFilter{Groups: []string{"vip"}, Channels: []int64{7}})
	if err != nil || len(errs) != 1 || errs[0].Cnt != 6 || errs[0].Text != "rate limited" || errs[0].Status != 429 {
		t.Fatalf("%v %+v", err, errs)
	}
	ret, err := s.QueryReturned(ctx, h, h+3600, 0, nil)
	if err != nil || ret[k]["m-ret"] != 4 {
		t.Fatalf("%v %+v", err, ret)
	}
	v, ok, _ := s.GetState(ctx, "cursor")
	if !ok || v != "42" {
		t.Fatal("state")
	}
	groups, _ := s.Groups(ctx)
	if len(groups) != 1 || groups[0] != "vip" {
		t.Fatal(groups)
	}
	n, err := s.Cleanup(ctx, Retention{MinuteBefore: h + 3600, HourBefore: 0, ErrorBefore: 0, LogsBefore: 0})
	if err != nil || n != 4 {
		t.Fatalf("cleanup n=%d err=%v", n, err)
	}
	_ = metrics.Agg{}
}

func TestChannels(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.SaveChannels(ctx, []Channel{{ID: 1, Name: "a", Status: 1, Groups: []string{"default", "vip"}}, {ID: 2, Name: "b", Status: 3}}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveChannels(ctx, []Channel{{ID: 1, Name: "a2", Status: 1}}); err != nil {
		t.Fatal(err)
	}
	m, err := s.LoadChannels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if m[1].Name != "a2" || m[1].Deleted || !m[2].Deleted || m[2].Name != "b" {
		t.Fatalf("%+v %+v", m[1], m[2])
	}
}

func TestMigrateAddsColumns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// simulate a database created before the speed columns existed
	if _, err := s.w.Exec("DROP TABLE agg_10m"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.w.Exec(`CREATE TABLE agg_10m (ts INTEGER NOT NULL, grp TEXT NOT NULL, channel_id INTEGER NOT NULL, model TEXT NOT NULL, upstream TEXT NOT NULL,
 ok_cnt INTEGER NOT NULL DEFAULT 0, PRIMARY KEY (ts, grp, channel_id, model, upstream)) WITHOUT ROWID`); err != nil {
		t.Fatal(err)
	}
	s.w.Exec("INSERT INTO agg_10m (ts, grp, channel_id, model, upstream, ok_cnt) VALUES (600, 'g', 1, 'm', 'm', 5)")
	s.Close()
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	b := NewBatch()
	k := Key{Grp: "g", Channel: 1, Model: "m", Upstream: "m"}
	a := Agg(b.Ten, TKey{600, k})
	a.Ok, a.SpdSTok, a.SpdSMs, a.Flow[3] = 1, 100, 1000, 2
	if err := s.Apply(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	var ok, tok, flow int64
	if err := s.r.QueryRow("SELECT ok_cnt, spd_s_tok, flow_h03 FROM agg_10m WHERE ts = 600").Scan(&ok, &tok, &flow); err != nil || ok != 6 || tok != 100 || flow != 2 {
		t.Fatalf("ok=%d tok=%d flow=%d err=%v", ok, tok, flow, err)
	}
}
