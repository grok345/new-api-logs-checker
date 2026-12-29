package alert

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/collector"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

func TestEvaluateErrRate(t *testing.T) {
	timeutil.Loc = time.UTC
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 10, 30, 25, 0, time.UTC)
	k := store.Key{Grp: "vip", Channel: 9, Model: "m", Upstream: "m"}
	b := store.NewBatch()
	for i := int64(1); i <= 5; i++ {
		ts := timeutil.FloorMinute(now.Unix()) - i*60
		a := store.Agg(b.Min, store.TKey{Ts: ts, Key: k})
		a.Ok, a.Err = 4, 6
		a.Tok[5] = 4
		b.Msgs["fp"] = store.Msg{Kind: "relay", Text: "upstream overloaded", Ts: ts}
		b.ErrMin[store.ErrKey{Ts: ts, Key: k, Kind: "relay", Status: 503, FP: "fp"}] = 6
	}
	if err := st.Apply(ctx, b); err != nil {
		t.Fatal(err)
	}
	st.SaveChannels(ctx, []store.Channel{{ID: 9, Name: "chan-nine", Status: 1}})

	s := settings.Default()
	s.Telegram.Enabled = true
	var sent []string
	e := New(Deps{
		Store: st, Settings: func() *settings.Settings { return s },
		Status:       func() collector.Status { return collector.Status{} },
		Channels:     st.LoadChannels,
		SendTelegram: func(h string) error { sent = append(sent, h); return nil },
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:          func() time.Time { return now },
	})
	_ = e.load(ctx)
	items, err := e.Evaluate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var fired *item
	for i := range items {
		if items[i].Kind == RuleErrRate {
			fired = &items[i]
		}
	}
	if fired == nil || !strings.Contains(fired.Detail, "60.0%") || !strings.Contains(fired.Detail, "503") || !strings.Contains(fired.Subject, "chan-nine") {
		t.Fatalf("items: %+v", items)
	}
	e.deliver(ctx, items)
	if len(sent) != 1 || !strings.Contains(sent[0], "报错率过高") {
		t.Fatalf("sent %v", sent)
	}
	// second evaluation within cooldown: no repeat
	items, _ = e.Evaluate(ctx)
	for _, it := range items {
		if it.Kind == RuleErrRate {
			t.Fatalf("unexpected repeat %+v", it)
		}
	}
	logs, _ := st.ListAlertLogs(ctx, 10)
	if len(logs) == 0 || !logs[0].Sent {
		t.Fatalf("logs %+v", logs)
	}
}

func TestChannelEvent(t *testing.T) {
	s := settings.Default()
	s.Alerts.Groups = []string{"vip"}
	e := New(Deps{Settings: func() *settings.Settings { return s }})
	e.OnChannelEvent(collector.ChannelEvent{Prev: store.Channel{ID: 1, Status: 1, Groups: []string{"default"}}, Cur: store.Channel{ID: 1, Status: 3, Groups: []string{"default"}}})
	if len(e.pending) != 0 {
		t.Fatal("group filter")
	}
	e.OnChannelEvent(collector.ChannelEvent{Prev: store.Channel{ID: 2, Status: 1, Groups: []string{"vip"}}, Cur: store.Channel{ID: 2, Name: "x", Status: 3, StatusReason: "boom", Groups: []string{"vip"}}})
	if len(e.pending) != 1 || !strings.Contains(e.pending[0].Detail, "boom") {
		t.Fatalf("%+v", e.pending)
	}
}
