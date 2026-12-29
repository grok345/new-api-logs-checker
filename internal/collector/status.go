package collector

import (
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// BackfillStatus describes backfill progress.
type BackfillStatus struct {
	Phase     string  `json:"phase"` // phase1 | phase2 | waiting_offpeak | done
	InstallTs int64   `json:"install_ts"`
	FloorID   int64   `json:"floor_id"`
	LowTs     int64   `json:"low_ts"`    // oldest log time covered
	Phase1Ts  int64   `json:"phase1_ts"` // phase 1 lower bound
	TargetTs  int64   `json:"target_ts"` // overall lower bound
	Progress  float64 `json:"progress"`  // 0..1
}

// Status is a snapshot for the UI and the alert engine.
type Status struct {
	Started           int64          `json:"started"`
	Cursor            int64          `json:"cursor"`
	Gaps              int            `json:"gaps"`
	GapRecovered      int64          `json:"gap_recovered"`
	LastPollAt        int64          `json:"last_poll_at"`
	LastPollOKAt      int64          `json:"last_poll_ok_at"`
	CatchingUp        bool           `json:"catching_up"`
	NewestLogTs       int64          `json:"newest_log_ts"`
	DataAsOf          int64          `json:"data_as_of"`
	LagSec            int64          `json:"lag_sec"`
	RowsLive          int64          `json:"rows_live"`
	RowsBackfill      int64          `json:"rows_backfill"`
	LastError         string         `json:"last_error"`
	LastErrorAt       int64          `json:"last_error_at"`
	Channels          int            `json:"channels"`
	ChannelsSyncAt    int64          `json:"channels_sync_at"`
	OtherInfoReadable bool           `json:"other_info_readable"`
	Backfill          BackfillStatus `json:"backfill"`
	Health            Health         `json:"health"`
}

// Status returns a snapshot of the collector state.
func (c *Collector) Status() Status {
	c.mu.Lock()
	s := c.status
	c.mu.Unlock()
	now := c.now().Unix()
	if s.CatchingUp || s.LastPollOKAt == 0 {
		s.DataAsOf = s.NewestLogTs
	} else {
		s.DataAsOf = s.LastPollOKAt
	}
	if s.DataAsOf > 0 {
		s.LagSec = now - s.DataAsOf
	} else {
		s.LagSec = now - s.Started
	}
	b := &s.Backfill
	if b.Phase == "done" {
		b.Progress = 1
	} else if span := b.InstallTs - b.TargetTs; span > 0 {
		b.Progress = float64(b.InstallTs-b.LowTs) / float64(span)
		if b.Progress < 0 {
			b.Progress = 0
		}
		if b.Progress > 1 {
			b.Progress = 1
		}
	}
	s.Health = c.health.snapshot(now)
	return s
}

// ---------- parse health ----------

type healthCounters struct {
	Rows     int64 `json:"rows"`
	JSONFail int64 `json:"json_fail"`
	Stream   int64 `json:"stream"`
	FrtOK    int64 `json:"frt_ok"`
	Errors   int64 `json:"errors"`
	StatusOK int64 `json:"status_ok"`
	Unknown  int64 `json:"unknown"`
}

// Health summarises parsing success over the last hour of processed logs.
type Health struct {
	healthCounters
	FrtRate    float64 `json:"frt_rate"`    // share of streaming rows with a valid frt (-1 = no data)
	StatusRate float64 `json:"status_rate"` // share of error rows with a status code (-1 = no data)
	JSONRate   float64 `json:"json_rate"`   // share of rows with parseable other (-1 = no data)
}

// healthRing keeps per-minute counters for the last 60 minutes (by log time).
type healthRing struct {
	mu    sync.Mutex
	slots [60]struct {
		ts int64
		c  healthCounters
	}
}

func newHealthRing() *healthRing { return &healthRing{} }

func (h *healthRing) add(ts int64, f func(*healthCounters)) {
	m := timeutil.FloorMinute(ts)
	if m < timeutil.FloorMinute(time.Now().Unix())-3600 {
		return // backfill rows don't count towards current health
	}
	i := (m / 60) % 60
	h.mu.Lock()
	if h.slots[i].ts != m {
		h.slots[i].ts = m
		h.slots[i].c = healthCounters{}
	}
	f(&h.slots[i].c)
	h.mu.Unlock()
}

func (h *healthRing) snapshot(now int64) Health {
	var out Health
	cut := timeutil.FloorMinute(now) - 3600
	h.mu.Lock()
	for _, s := range h.slots {
		if s.ts <= cut {
			continue
		}
		c := s.c
		out.Rows += c.Rows
		out.JSONFail += c.JSONFail
		out.Stream += c.Stream
		out.FrtOK += c.FrtOK
		out.Errors += c.Errors
		out.StatusOK += c.StatusOK
		out.Unknown += c.Unknown
	}
	h.mu.Unlock()
	r := func(n, d int64) float64 {
		if d <= 0 {
			return -1
		}
		return float64(n) / float64(d)
	}
	out.FrtRate = r(out.FrtOK, out.Stream)
	out.StatusRate = r(out.StatusOK, out.Errors)
	out.JSONRate = r(out.Rows-out.JSONFail, out.Rows)
	return out
}
