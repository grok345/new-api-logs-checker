package report

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

func TestRenderAndSchedule(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Now()
	ts := timeutil.FloorMinute(now.Unix() - 300)
	b := store.NewBatch()
	k := store.Key{Grp: "vip", Channel: 1, Model: "model-x", Upstream: "model-x"}
	a := store.Agg(b.Min, store.TKey{Ts: ts, Key: k})
	a.Ok, a.Err, a.Quota, a.Paid, a.Tok[0], a.Tok[12] = 10, 5, 1_000_000, 10, 4, 6
	a.AddFlow(true, 4200, 12) // 350 t/s (new-api formula)
	store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(ts), Key: k}).Add(a)
	store.Agg(b.Hour, store.TKey{Ts: timeutil.FloorHour(ts), Key: k}).Add(a)
	b.Msgs["fp"] = store.Msg{Kind: "relay", Text: "<script>x</script> overloaded", Ts: ts}
	b.ErrMin[store.ErrKey{Ts: ts, Key: k, Kind: "relay", Status: 503, FP: "fp"}] = 5
	b.ErrHour[store.ErrKey{Ts: timeutil.FloorHour(ts), Key: k, Kind: "relay", Status: 503, FP: "fp"}] = 5
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{{ID: 1, Name: "vendor-a pro", Status: 3, StatusReason: "quota"}})

	s := settings.Default()
	s.Vendors = []settings.VendorRule{{Vendor: "vendor-a", Type: "name_contains", Keywords: []string{"vendor-a"}}}
	var sentTo []string
	var sentHTML string
	var sentChats []string
	var sentPages int
	var sentText string
	sch := New(Deps{
		Store: st, Engine: query.NewEngine(st, func() *settings.Settings { return s }),
		Settings:  func() *settings.Settings { return s },
		SendEmail: func(to []string, subj, html string) error { sentTo, sentHTML = to, html; return nil },
		SendPhotos: func(chats []string, photos [][]byte, caption string) error {
			sentChats, sentPages = chats, len(photos)
			return nil
		},
		SendText: func(chats []string, html string) error {
			sentChats, sentText = chats, html
			return nil
		},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return now },
	})
	for _, detail := range []string{"model", "channel", "anomaly"} {
		subj, html, err := sch.Render(ctx, settings.Report{Name: "日报", Range: "1h", Detail: detail})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(subj, "日报") || !strings.Contains(html, "分组 vip") {
			t.Fatalf("%s: %s", detail, html)
		}
		if strings.Contains(html, "<script>") {
			t.Fatal("message not escaped")
		}
		if detail == "model" && !strings.Contains(html, "350 / —") {
			t.Fatal("flow speed missing from report")
		}
		if detail == "model" && (!strings.Contains(html, "model-x") || !strings.Contains(html, "自动禁用：quota") || !strings.Contains(html, "503")) {
			t.Fatal("model detail missing content")
		}
		if detail == "anomaly" && !strings.Contains(html, "vendor-a › vendor-a pro › model-x") {
			t.Fatal("anomaly row missing")
		}
	}

	// schedule: slot at the current minute is sent once
	hm := now.In(timeutil.Loc).Format("15:04")
	s.Reports = []settings.Report{{ID: "r1", Name: "日报", Enabled: true, Times: []string{hm}, Range: "1h", Detail: "model", Recipients: []string{"a@example.com"}}}
	sch.tick(ctx)
	if len(sentTo) != 1 || sentHTML == "" {
		t.Fatal("not sent")
	}
	sentTo = nil
	sch.tick(ctx)
	if sentTo != nil {
		t.Fatal("sent twice")
	}

	// Telegram snapshot: by-model image, same slot logic, separate log id
	s.Snapshots = []settings.Snapshot{{ID: "r1", Name: "截图", Enabled: true, Times: []string{hm}, Range: "1h", ChatIDs: []string{"-100"}, MaxModels: 30}}
	sch.tick(ctx)
	if sentPages != 1 || len(sentChats) != 1 {
		t.Fatalf("snapshot not sent: %d pages", sentPages)
	}
	sentPages = 0
	sch.tick(ctx)
	if sentPages != 0 {
		t.Fatal("snapshot sent twice")
	}
	// the same schedule as a text message
	s.Snapshots = []settings.Snapshot{{ID: "r2", Name: "文本", Enabled: true, Times: []string{hm}, Range: "1h", Format: settings.SnapshotText, MaxModels: 30}}
	sentPages = 0
	sch.tick(ctx)
	if !strings.Contains(sentText, "<b>文本</b>") || !strings.Contains(sentText, "model-x") || sentPages != 0 {
		t.Fatalf("text snapshot: %q", sentText)
	}
	res, err := sch.RenderSnapshot(ctx, s.Snapshots[0])
	if err != nil || !strings.Contains(res.Caption, "vip") || strings.Contains(res.Caption, "vendor-a") {
		t.Fatalf("caption %q %v", res.Caption, err)
	}
}

func TestReportHealthyGreen(t *testing.T) {
	var buf strings.Builder
	h := settings.Default().Metrics.Highlight
	noData := metrics.Metrics{ErrRate: -1, ZeroRate: -1, StreamErrRate: -1, LargeRate: -1, SuccRate: -1, USuccRate: -1} // group summary: no data, no colour
	v := view{Highlight: h, Detail: "model", Groups: []groupView{{Name: "g", M: noData, Rows: []row{
		{Level: "model", Name: "healthy", M: metrics.Metrics{SuccRate: 0.9, ErrRate: 0.01, LargeRate: 0.9, StreamErrRate: 0.0, ZeroRate: 0.001}},
		{Level: "model", Name: "sick", M: metrics.Metrics{SuccRate: 0.5, ErrRate: 0.2, LargeRate: 0.5, StreamErrRate: 0.3, SmallRate: 0.4}},
	}}}}
	if err := tpl.Execute(&buf, v); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	if strings.Count(html, "color:#18a058") != 4 { // success 90% + err 1% + large 90% + stream 0% of the healthy row
		t.Fatalf("expected 4 green cells, got %d", strings.Count(html, "color:#18a058"))
	}
	if strings.Contains(html, `style="color:#c0392b;font-weight:bold">50.0%`) {
		t.Fatal("success rates are never red")
	}
	if !strings.Contains(html, `style="color:#c0392b;font-weight:bold">20.0%`) {
		t.Fatal("error rate above threshold must be red")
	}
	if !strings.Contains(html, `style="color:#c0392b;font-weight:bold">40.0%`) {
		t.Fatal("small-token rate above threshold must be red")
	}
}
