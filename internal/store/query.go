package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Resolution of a span.
const (
	ResMinute = 60
	ResTen    = 600
	ResHour   = 3600
)

// Span is a half-open [From, To) interval served by one table resolution.
type Span struct {
	Res      int64 // ResMinute | ResTen | ResHour
	From, To int64
}

// Hourly reports whether the span is served by hour tables.
func (s Span) Hourly() bool { return s.Res == ResHour }

// Spans decomposes [from, to) for tables available at minute and hour
// resolution only (errors, returned models).
func Spans(from, to, minuteFloor int64) []Span { return spans(from, to, minuteFloor, false) }

// AggSpans also uses the 10-minute tier (aggregates), which cuts the number of
// rows scanned for multi-hour ranges several times.
func AggSpans(from, to, minuteFloor int64) []Span { return spans(from, to, minuteFloor, true) }

func spans(from, to, minuteFloor int64, useTen bool) []Span {
	if to <= from {
		return nil
	}
	if from < minuteFloor {
		// minute data no longer kept: widen to whole hours
		return []Span{{ResHour, timeutil.FloorHour(from), timeutil.CeilHour(to)}}
	}
	var out []Span
	add := func(res, f, t int64) {
		if t > f {
			out = append(out, Span{res, f, t})
		}
	}
	fine := func(f, t int64) { // minute (+ 10-minute) pieces of [f, t)
		if !useTen {
			add(ResMinute, f, t)
			return
		}
		ts, te := timeutil.Ceil10(f), timeutil.Floor10(t)
		if ts >= te {
			add(ResMinute, f, t)
			return
		}
		add(ResMinute, f, ts)
		add(ResTen, ts, te)
		add(ResMinute, te, t)
	}
	hs, he := timeutil.CeilHour(from), timeutil.FloorHour(to)
	if hs >= he {
		fine(from, to)
		return out
	}
	fine(from, hs)
	add(ResHour, hs, he)
	fine(he, to)
	return out
}

func tableFor(base string, sp Span) string {
	switch sp.Res {
	case ResHour:
		return base + "_1h"
	case ResTen:
		return base + "_10m"
	}
	return base + "_1m"
}

func groupFilter(groups []string, args *[]any) string {
	if len(groups) == 0 {
		return ""
	}
	for _, g := range groups {
		*args = append(*args, g)
	}
	return " AND grp IN (" + strings.TrimSuffix(strings.Repeat("?,", len(groups)), ",") + ")"
}

var aggSelect = func() string {
	var b strings.Builder
	for _, c := range metrics.Columns() {
		fmt.Fprintf(&b, ", SUM(%s)", c)
	}
	return b.String()
}()

// QueryAgg sums aggregates over [from, to), keyed by series.
func (s *Store) QueryAgg(ctx context.Context, from, to, minuteFloor int64, groups []string) (map[Key]*metrics.Agg, error) {
	out := map[Key]*metrics.Agg{}
	for _, sp := range AggSpans(from, to, minuteFloor) {
		if err := s.queryAggSpan(ctx, tableFor("agg", sp), sp.From, sp.To, groups, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// QueryAggMinutes sums only minute aggregates over [from, to) (used by alerts).
func (s *Store) QueryAggMinutes(ctx context.Context, from, to int64, groups []string) (map[Key]*metrics.Agg, error) {
	out := map[Key]*metrics.Agg{}
	return out, s.queryAggSpan(ctx, "agg_1m", from, to, groups, out)
}

func (s *Store) queryAggSpan(ctx context.Context, table string, from, to int64, groups []string, out map[Key]*metrics.Agg) error {
	args := []any{from, to}
	q := "SELECT grp, channel_id, model, upstream" + aggSelect + " FROM " + table +
		" WHERE ts >= ? AND ts < ?" + groupFilter(groups, &args) + " GROUP BY grp, channel_id, model, upstream"
	rs, err := s.r.QueryContext(ctx, q, args...)
	if err != nil {
		return err
	}
	defer rs.Close()
	var tmp metrics.Agg
	fields := tmp.Fields()
	dest := make([]any, 0, 4+len(fields))
	for rs.Next() {
		var k Key
		tmp = metrics.Agg{}
		dest = dest[:0]
		dest = append(dest, &k.Grp, &k.Channel, &k.Model, &k.Upstream)
		for _, f := range fields {
			dest = append(dest, f)
		}
		if err := rs.Scan(dest...); err != nil {
			return err
		}
		a := out[k]
		if a == nil {
			a = &metrics.Agg{}
			out[k] = a
		}
		a.Add(&tmp)
	}
	return rs.Err()
}

// ErrFilter narrows error queries. Zero values mean "any".
type ErrFilter struct {
	Groups   []string
	Channels []int64  // empty = any
	Models   []string // empty = any
	Upstream string
	Kind     string // "relay" | "stream" | "" (any)
}

// ErrCount is one aggregated error line.
type ErrCount struct {
	Kind   string `json:"kind"`
	Status int    `json:"status"`
	Code   string `json:"code"`
	MsgID  int64  `json:"msg_id"`
	Text   string `json:"text"`
	Cnt    int64  `json:"cnt"`
}

// QueryErrors returns error counts over [from, to) grouped by kind/status/code/message.
func (s *Store) QueryErrors(ctx context.Context, from, to, minuteFloor int64, f ErrFilter) ([]ErrCount, error) {
	acc := map[[4]string]*ErrCount{}
	for _, sp := range Spans(from, to, minuteFloor) {
		args := []any{sp.From, sp.To}
		where := " WHERE e.ts >= ? AND e.ts < ?"
		if len(f.Groups) > 0 {
			where += " AND e.grp IN (" + strings.TrimSuffix(strings.Repeat("?,", len(f.Groups)), ",") + ")"
			for _, g := range f.Groups {
				args = append(args, g)
			}
		}
		if len(f.Channels) > 0 {
			where += " AND e.channel_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(f.Channels)), ",") + ")"
			for _, c := range f.Channels {
				args = append(args, c)
			}
		}
		if len(f.Models) > 0 {
			where += " AND e.model IN (" + strings.TrimSuffix(strings.Repeat("?,", len(f.Models)), ",") + ")"
			for _, m := range f.Models {
				args = append(args, m)
			}
		}
		if f.Upstream != "" {
			where += " AND e.upstream = ?"
			args = append(args, f.Upstream)
		}
		if f.Kind != "" {
			where += " AND e.kind = ?"
			args = append(args, f.Kind)
		}
		q := "SELECT e.kind, e.status, e.code, e.msg_id, COALESCE(m.text,''), SUM(e.cnt) FROM " + tableFor("err", sp) +
			" e LEFT JOIN err_msg m ON m.id = e.msg_id" + where + " GROUP BY e.kind, e.status, e.code, e.msg_id"
		rs, err := s.r.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			var c ErrCount
			if err := rs.Scan(&c.Kind, &c.Status, &c.Code, &c.MsgID, &c.Text, &c.Cnt); err != nil {
				rs.Close()
				return nil, err
			}
			k := [4]string{c.Kind, fmt.Sprint(c.Status), c.Code, fmt.Sprint(c.MsgID)}
			if e := acc[k]; e != nil {
				e.Cnt += c.Cnt
			} else {
				cc := c
				acc[k] = &cc
			}
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]ErrCount, 0, len(acc))
	for _, e := range acc {
		out = append(out, *e)
	}
	return out, nil
}

// QueryReturned returns returned-model counts over [from, to).
func (s *Store) QueryReturned(ctx context.Context, from, to, minuteFloor int64, groups []string) (map[Key]map[string]int64, error) {
	out := map[Key]map[string]int64{}
	for _, sp := range Spans(from, to, minuteFloor) {
		args := []any{sp.From, sp.To}
		q := "SELECT grp, channel_id, model, upstream, returned, SUM(cnt) FROM " + tableFor("ret", sp) +
			" WHERE ts >= ? AND ts < ?" + groupFilter(groups, &args) + " GROUP BY grp, channel_id, model, upstream, returned"
		rs, err := s.r.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			var k Key
			var ret string
			var n int64
			if err := rs.Scan(&k.Grp, &k.Channel, &k.Model, &k.Upstream, &ret, &n); err != nil {
				rs.Close()
				return nil, err
			}
			m := out[k]
			if m == nil {
				m = map[string]int64{}
				out[k] = m
			}
			m[ret] += n
		}
		rs.Close()
		if err := rs.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Groups returns all groups seen in logs, most recent first.
func (s *Store) Groups(ctx context.Context) ([]string, error) {
	rs, err := s.r.QueryContext(ctx, "SELECT grp FROM groups_seen ORDER BY last_seen DESC, grp")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var g string
		if err := rs.Scan(&g); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rs.Err()
}

// DistinctModels returns the requested model names seen since ts.
func (s *Store) DistinctModels(ctx context.Context, since int64) ([]string, error) {
	rs, err := s.r.QueryContext(ctx, "SELECT DISTINCT model FROM agg_1h WHERE ts >= ? ORDER BY model", since)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var m string
		if err := rs.Scan(&m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rs.Err()
}

// OldestHour returns the oldest hour bucket stored (0 if none).
func (s *Store) OldestHour(ctx context.Context) (int64, error) {
	var ts *int64
	if err := s.r.QueryRowContext(ctx, "SELECT MIN(ts) FROM agg_1h").Scan(&ts); err != nil || ts == nil {
		return 0, err
	}
	return *ts, nil
}
