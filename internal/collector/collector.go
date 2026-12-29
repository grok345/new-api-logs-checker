// Package collector incrementally reads new-api logs by primary key, turns
// them into additive aggregates and writes them to the local store.
//
// Three loops run concurrently:
//   - live:     id > cursor, every PollIntervalSec (catches up with throttling)
//   - backfill: id < floor, newest first, phase 1 any time / phase 2 off-peak only
//   - channels: every 60s, detects status changes
package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/parse"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/source"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// State keys.
const (
	kCursor    = "cursor"
	kGaps      = "gaps"
	kInstallTs = "install_ts"
	kBfFloor   = "bf_floor"
	kBfLowTs   = "bf_low_ts"
	kBfDone    = "bf_done"
)

const (
	gapTTL          = 120 * time.Second // how long a missing id is re-checked
	gapRecentWindow = 300               // only track gaps among rows newer than this (s)
	maxGapSpan      = 1000              // ignore larger id jumps
	maxGaps         = 5000
	channelInterval = 60 * time.Second
)

// ChannelEvent reports a channel status transition.
type ChannelEvent struct {
	Prev, Cur store.Channel
}

// Collector wires a Source to a Store.
type Collector struct {
	src      source.Source
	st       *store.Store
	settings func() *settings.Settings
	log      *slog.Logger
	now      func() time.Time

	// OnChannelEvent is called (synchronously) for every status transition.
	OnChannelEvent func(ChannelEvent)

	mu     sync.Mutex
	status Status
	health *healthRing
	gaps   []gap
}

type gap struct {
	ID    int64 `json:"id"`
	First int64 `json:"t"`
}

// New creates a collector.
func New(src source.Source, st *store.Store, cfg func() *settings.Settings, log *slog.Logger) *Collector {
	return &Collector{
		src: src, st: st, settings: cfg, log: log, now: time.Now,
		health: newHealthRing(),
		status: Status{Started: time.Now().Unix()},
	}
}

// Run blocks until ctx is cancelled.
func (c *Collector) Run(ctx context.Context) error {
	if err := c.init(ctx); err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, f := range []func(context.Context){c.liveLoop, c.backfillLoop, c.channelLoop} {
		wg.Add(1)
		go func(f func(context.Context)) { defer wg.Done(); f(ctx) }(f)
	}
	wg.Wait()
	return nil
}

// getInts reads integer state values; missing keys read as 0.
func (c *Collector) getInts(ctx context.Context, keys ...string) ([]int64, error) {
	out := make([]int64, len(keys))
	for i, k := range keys {
		v, ok, err := c.st.GetState(ctx, k)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if out[i], err = strconv.ParseInt(v, 10, 64); err != nil {
			return nil, fmt.Errorf("state %s: %w", k, err)
		}
	}
	return out, nil
}

// init loads (or creates) the cursor. On the very first start the live cursor
// begins at the current MAX(id) and backfill walks backwards from there.
func (c *Collector) init(ctx context.Context) error {
	// A read error must never be mistaken for "no cursor yet": re-initialising
	// would reset backfill state and double count history.
	var v string
	var found bool
	for {
		var err error
		v, found, err = c.st.GetState(ctx, kCursor)
		if err == nil {
			break
		}
		c.log.Warn("read cursor failed, retrying", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	if found {
		cur, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("本地游标损坏 %q: %w", v, err)
		}
		c.mu.Lock()
		c.status.Cursor = cur
		c.mu.Unlock()
		if v, ok, _ := c.st.GetState(ctx, kGaps); ok {
			_ = json.Unmarshal([]byte(v), &c.gaps)
		}
		return nil
	}
	var maxID int64
	for {
		id, err := c.src.MaxID(ctx)
		if err == nil {
			maxID = id
			break
		}
		c.setError("读取 MAX(id) 失败: " + err.Error())
		c.log.Warn("source not ready, retrying", "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Second):
		}
	}
	now := c.now().Unix()
	c.log.Info("first start: initialising cursor", "max_id", maxID)
	c.mu.Lock()
	c.status.Cursor = maxID
	c.mu.Unlock()
	return c.st.SetStates(ctx, map[string]string{
		kCursor:    strconv.FormatInt(maxID, 10),
		kInstallTs: strconv.FormatInt(now, 10),
		kBfFloor:   strconv.FormatInt(maxID+1, 10),
		kBfLowTs:   strconv.FormatInt(now, 10),
		kGaps:      "[]",
	})
}

// ---------- row -> batch ----------

type rowCtx struct {
	minuteFloor int64
	groups      map[string]bool // nil = all
}

func (c *Collector) newRowCtx(s *settings.Settings) rowCtx {
	rc := rowCtx{minuteFloor: c.now().Unix() - int64(s.Retention.MinuteDays)*86400}
	if len(s.Collect.Groups) > 0 {
		rc.groups = map[string]bool{}
		for _, g := range s.Collect.Groups {
			rc.groups[g] = true
		}
	}
	return rc
}

// addRow adds one log row to batch b. It returns false if the row was skipped.
func (c *Collector) addRow(b *store.Batch, r *source.Row, rc rowCtx) bool {
	switch r.Type {
	case source.TypeConsume, source.TypeError, source.TypeRefund:
	default:
		if r.Type < 0 || r.Type > 10 {
			c.health.add(r.CreatedAt, func(h *healthCounters) { h.Unknown++ })
		}
		return false
	}
	if rc.groups != nil && !rc.groups[r.Group] {
		return false
	}
	o := parse.ParseOther(r.Other)
	upstream := o.Upstream
	if upstream == "" {
		upstream = r.Model
	}
	key := store.Key{Grp: r.Group, Channel: r.ChannelID, Model: r.Model, Upstream: upstream}
	minTs, hourTs := timeutil.FloorMinute(r.CreatedAt), timeutil.FloorHour(r.CreatedAt)
	writeMin := r.CreatedAt >= rc.minuteFloor

	var d metrics.Agg
	var errKind, errCode, errText string
	errStatus := 0

	switch r.Type {
	case source.TypeConsume:
		d.Ok = 1
		d.Quota = r.Quota
		if r.Quota > 0 {
			d.Paid = 1
		}
		d.PromptTok, d.ComplTok = r.PromptTokens, r.CompletionTokens
		d.Tok[metrics.TokBucket(r.CompletionTokens)] = 1
		if o.Attempt >= 2 {
			d.ContOk = 1 // rescued by a retry
		}
		d.AddFlow(r.IsStream, r.CompletionTokens, r.UseTime)
		if r.IsStream && o.HasFrt {
			d.AddGenSpeed(r.CompletionTokens, r.UseTime, o.Frt)
		}
		frtOK := false
		if r.IsStream {
			d.Stream = 1
			if o.HasFrt && o.Frt > 0 {
				frtOK = true
				d.FrtSum, d.FrtCnt = o.Frt, 1
				d.Frt[metrics.EdgeBucket(o.Frt, metrics.FrtEdgesMs)] = 1
			}
			ut := max(r.UseTime, 0)
			d.UtsSum, d.UtsCnt = ut, 1
			d.Uts[metrics.EdgeBucket(ut, metrics.UTEdgesSec)] = 1
			if o.StreamStatus == "error" {
				// the client hanging up is not a failure of the channel
				if o.EndReason == "client_gone" {
					d.Cancel = 1
					errKind = "cancel"
				} else {
					d.StreamErr = 1
					errKind = "stream"
				}
				d.StopTok[metrics.TokBucket(r.CompletionTokens)] = 1
				errCode, errText = o.EndReason, o.EndError
				if errText == "" {
					errText = o.EndReason
				}
			}
		} else {
			ut := max(r.UseTime, 0)
			d.UtnSum, d.UtnCnt = ut, 1
			d.Utn[metrics.EdgeBucket(ut, metrics.UTEdgesSec)] = 1
		}
		c.health.add(r.CreatedAt, func(h *healthCounters) {
			h.Rows++
			if !o.JSONOK {
				h.JSONFail++
			}
			if r.IsStream {
				h.Stream++
				if frtOK {
					h.FrtOK++
				}
			}
		})
		if o.Returned != "" {
			if writeMin {
				b.RetMin[store.RetKey{Ts: minTs, Key: key, Returned: o.Returned}]++
			}
			b.RetHour[store.RetKey{Ts: hourTs, Key: key, Returned: o.Returned}]++
		}
	case source.TypeError:
		d.Err = 1
		st, ok := o.StatusCode, o.HasStatus
		if !ok {
			st, ok = parse.StatusFromContent(r.Content)
		}
		errKind, errStatus, errCode, errText = "relay", st, o.ErrorCode, r.Content
		if o.Attempt >= 2 {
			d.ContErr = 1
		}
		if o.Retried() {
			d.ErrRetried = 1 // new-api retried: the user never saw this error
		} else {
			d.UErr[metrics.UErrBucket(st)] = 1
		}
		c.health.add(r.CreatedAt, func(h *healthCounters) {
			h.Rows++
			h.Errors++
			if ok {
				h.StatusOK++
			}
			if !o.JSONOK {
				h.JSONFail++
			}
		})
	case source.TypeRefund:
		d.Refund = r.Quota
		c.health.add(r.CreatedAt, func(h *healthCounters) { h.Rows++ })
	}

	if writeMin {
		store.Agg(b.Min, store.TKey{Ts: minTs, Key: key}).Add(&d)
		store.Agg(b.Ten, store.TKey{Ts: timeutil.Floor10(r.CreatedAt), Key: key}).Add(&d)
	}
	store.Agg(b.Hour, store.TKey{Ts: hourTs, Key: key}).Add(&d)
	if errKind != "" {
		msg := parse.NormalizeMsg(errText)
		fp := parse.Fingerprint(errKind, msg)
		if m, ok := b.Msgs[fp]; !ok || m.Ts < r.CreatedAt {
			b.Msgs[fp] = store.Msg{Kind: errKind, Text: msg, Ts: r.CreatedAt}
		}
		if writeMin {
			b.ErrMin[store.ErrKey{Ts: minTs, Key: key, Kind: errKind, Status: errStatus, Code: errCode, FP: fp}]++
		}
		b.ErrHour[store.ErrKey{Ts: hourTs, Key: key, Kind: errKind, Status: errStatus, Code: errCode, FP: fp}]++
	}
	if r.Group != "" {
		if b.Groups[r.Group] < r.CreatedAt {
			b.Groups[r.Group] = r.CreatedAt
		}
	}
	return true
}

// ---------- live loop ----------

func (c *Collector) liveLoop(ctx context.Context) {
	thr := newThrottle(300*time.Millisecond, 5*time.Second)
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		s := c.settings()
		full, err := c.pollOnce(ctx, s, thr)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.setError("增量拉取失败: " + err.Error())
			c.log.Warn("live poll failed", "err", err)
			sleep(ctx, backoff)
			backoff = min(backoff*2, 60*time.Second)
			continue
		}
		backoff = 5 * time.Second
		if full {
			sleep(ctx, thr.cur)
		} else {
			sleep(ctx, time.Duration(s.Collect.PollIntervalSec)*time.Second)
		}
	}
}

// pollOnce runs one live iteration. full reports that the batch was full
// (i.e. we are behind and should continue right away, throttled).
func (c *Collector) pollOnce(ctx context.Context, s *settings.Settings, thr *throttle) (full bool, err error) {
	c.mu.Lock()
	cursor := c.status.Cursor
	gaps := append([]gap(nil), c.gaps...)
	c.mu.Unlock()

	t0 := time.Now()
	rows, err := c.src.FetchAfter(ctx, cursor, s.Collect.BatchSize)
	if err != nil {
		return false, err
	}
	thr.observe(time.Since(t0))
	now := c.now().Unix()

	// detect new gaps among recent rows
	prev := cursor
	for i := range rows {
		r := &rows[i]
		if r.ID > prev+1 && r.ID-prev-1 <= maxGapSpan && r.CreatedAt >= now-gapRecentWindow {
			for id := prev + 1; id < r.ID; id++ {
				gaps = append(gaps, gap{ID: id, First: now})
			}
		}
		if r.ID > prev {
			prev = r.ID
		}
	}
	newCursor := prev

	// re-check pending gaps (excluding ones just found in this batch)
	var gapRows []source.Row
	var pending []int64
	for _, g := range gaps {
		if g.First < now {
			pending = append(pending, g.ID)
		}
	}
	if len(pending) > 0 {
		if len(pending) > 500 {
			pending = pending[:500]
		}
		gapRows, err = c.src.FetchIDs(ctx, pending)
		if err != nil {
			return false, err
		}
	}
	found := map[int64]bool{}
	for _, r := range gapRows {
		found[r.ID] = true
	}
	kept := gaps[:0]
	for _, g := range gaps {
		if found[g.ID] || now-g.First > int64(gapTTL/time.Second) {
			continue
		}
		kept = append(kept, g)
	}
	if len(kept) > maxGaps {
		kept = kept[len(kept)-maxGaps:]
	}

	b := store.NewBatch()
	rc := c.newRowCtx(s)
	var newest int64
	for i := range rows {
		c.addRow(b, &rows[i], rc)
		newest = max(newest, rows[i].CreatedAt)
	}
	for i := range gapRows {
		c.addRow(b, &gapRows[i], rc)
	}
	gj, _ := json.Marshal(kept)
	b.State[kCursor] = strconv.FormatInt(newCursor, 10)
	b.State[kGaps] = string(gj)
	if err := c.st.Apply(ctx, b); err != nil {
		return false, err
	}

	full = len(rows) >= s.Collect.BatchSize
	c.mu.Lock()
	c.status.Cursor = newCursor
	c.gaps = append([]gap(nil), kept...)
	c.status.Gaps = len(kept)
	c.status.LastPollAt = now
	c.status.LastPollOKAt = now
	c.status.CatchingUp = full
	c.status.RowsLive += int64(len(rows) + len(gapRows))
	c.status.GapRecovered += int64(len(gapRows))
	if newest > c.status.NewestLogTs {
		c.status.NewestLogTs = newest
	}
	c.status.LastError = ""
	c.mu.Unlock()
	return full, nil
}

// ---------- backfill loop ----------

func (c *Collector) backfillLoop(ctx context.Context) {
	sleep(ctx, 5*time.Second) // let in-flight inserts below the initial MAX(id) commit
	thr := newThrottle(500*time.Millisecond, 5*time.Second)
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		s := c.settings()
		wait, err := c.backfillOnce(ctx, s, thr)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			c.setError("回填失败: " + err.Error())
			c.log.Warn("backfill failed", "err", err)
			sleep(ctx, backoff)
			backoff = min(backoff*2, 60*time.Second)
			continue
		}
		backoff = 5 * time.Second
		sleep(ctx, wait)
	}
}

func (c *Collector) backfillOnce(ctx context.Context, s *settings.Settings, thr *throttle) (time.Duration, error) {
	v, err := c.getInts(ctx, kInstallTs, kBfFloor, kBfLowTs, kBfDone)
	if err != nil {
		return 0, err
	}
	install, floor, low, done := v[0], v[1], v[2], v[3]

	phase1 := install - int64(s.Collect.BackfillHours)*3600
	target := min(phase1, install-int64(s.Collect.BackfillDays)*86400)

	bs := BackfillStatus{InstallTs: install, FloorID: floor, LowTs: low, Phase1Ts: phase1, TargetTs: target}
	if done == 1 || low <= target || floor <= 1 {
		bs.Phase = "done"
		c.setBackfill(bs)
		return time.Minute, nil
	}
	inPhase1 := low > phase1
	base := 500 * time.Millisecond
	if inPhase1 {
		bs.Phase = "phase1"
	} else {
		bs.Phase = "phase2"
		base = time.Second
		now := timeutil.MinutesOfDay(c.now())
		if !timeutil.InWindow(now, timeutil.ParseHHMM(s.Collect.OffpeakStart), timeutil.ParseHHMM(s.Collect.OffpeakEnd)) {
			bs.Phase = "waiting_offpeak"
			c.setBackfill(bs)
			return time.Minute, nil
		}
	}
	thr.base = base
	if thr.cur < base {
		thr.cur = base
	}

	t0 := time.Now()
	rows, err := c.src.FetchBefore(ctx, floor, s.Collect.BatchSize)
	if err != nil {
		return 0, err
	}
	thr.observe(time.Since(t0))

	b := store.NewBatch()
	if len(rows) == 0 {
		b.State[kBfDone] = "1"
		bs.Phase = "done"
		if err := c.st.Apply(ctx, b); err != nil {
			return 0, err
		}
		c.setBackfill(bs)
		return time.Minute, nil
	}
	rc := c.newRowCtx(s)
	newFloor, newLow := floor, low
	reached := false
	for i := range rows {
		r := &rows[i]
		newFloor = min(newFloor, r.ID)
		if r.CreatedAt < target {
			reached = true
			continue
		}
		newLow = min(newLow, r.CreatedAt)
		c.addRow(b, r, rc)
	}
	if reached {
		newLow = target
	}
	b.State[kBfFloor] = strconv.FormatInt(newFloor, 10)
	b.State[kBfLowTs] = strconv.FormatInt(newLow, 10)
	if err := c.st.Apply(ctx, b); err != nil {
		return 0, err
	}
	bs.FloorID, bs.LowTs = newFloor, newLow
	c.mu.Lock()
	c.status.RowsBackfill += int64(len(rows))
	c.mu.Unlock()
	c.setBackfill(bs)
	return thr.cur, nil
}

// ---------- channels ----------

func (c *Collector) channelLoop(ctx context.Context) {
	prev, err := c.st.LoadChannels(ctx)
	if err != nil {
		c.log.Warn("load channels", "err", err)
		prev = map[int64]*store.Channel{}
	}
	for ctx.Err() == nil {
		if cur, err := c.syncChannels(ctx, prev); err != nil {
			if ctx.Err() != nil {
				return
			}
			c.setError("同步渠道失败: " + err.Error())
			c.log.Warn("channel sync failed", "err", err)
		} else {
			prev = cur
		}
		sleep(ctx, channelInterval)
	}
}

func (c *Collector) syncChannels(ctx context.Context, prev map[int64]*store.Channel) (map[int64]*store.Channel, error) {
	list, err := c.src.Channels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]store.Channel, 0, len(list))
	cur := map[int64]*store.Channel{}
	hasInfo := false
	for _, sc := range list {
		ch := store.Channel{
			ID: sc.ID, Name: sc.Name, Type: sc.Type, Status: sc.Status, Groups: store.SplitGroups(sc.Groups),
			Models: sc.Models, Tag: sc.Tag, Priority: sc.Priority, Weight: sc.Weight,
		}
		if sc.OtherInfo != "" {
			hasInfo = true
			ci := parse.ParseChannelOtherInfo(sc.OtherInfo)
			ch.StatusReason, ch.StatusTime = ci.StatusReason, ci.StatusTime
		}
		out = append(out, ch)
		cc := ch
		cur[ch.ID] = &cc
	}
	if err := c.st.SaveChannels(ctx, out); err != nil {
		return nil, err
	}
	if c.OnChannelEvent != nil {
		for id, ch := range cur {
			if p, ok := prev[id]; ok && !p.Deleted && p.Status != ch.Status {
				c.OnChannelEvent(ChannelEvent{Prev: *p, Cur: *ch})
			}
		}
	}
	if m, ok := c.src.(interface{ HasOtherInfo() bool }); ok {
		hasInfo = m.HasOtherInfo()
	}
	c.mu.Lock()
	c.status.Channels = len(list)
	c.status.ChannelsSyncAt = c.now().Unix()
	c.status.OtherInfoReadable = hasInfo
	c.mu.Unlock()
	return cur, nil
}

// ---------- helpers ----------

func (c *Collector) setError(msg string) {
	c.mu.Lock()
	c.status.LastError = msg
	c.status.LastErrorAt = c.now().Unix()
	c.mu.Unlock()
}

func (c *Collector) setBackfill(b BackfillStatus) {
	c.mu.Lock()
	c.status.Backfill = b
	c.mu.Unlock()
}

func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// throttle adapts the pause between catch-up batches to source latency.
type throttle struct{ base, cur, max time.Duration }

func newThrottle(base, maxD time.Duration) *throttle {
	return &throttle{base: base, cur: base, max: maxD}
}

func (t *throttle) observe(q time.Duration) {
	switch {
	case q > 200*time.Millisecond:
		t.cur = min(t.cur*2, t.max)
	case q < 100*time.Millisecond:
		t.cur = max(t.base, t.cur*4/5)
	}
}
