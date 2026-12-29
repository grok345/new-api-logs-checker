package store

import (
	"context"
	"fmt"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
)

// Key identifies an aggregation series.
type Key struct {
	Grp      string
	Channel  int64
	Model    string
	Upstream string
}

// TKey is a Key at a bucket timestamp.
type TKey struct {
	Ts int64
	Key
}

// ErrKey is an error-count series at a bucket timestamp.
type ErrKey struct {
	Ts int64
	Key
	Kind   string // "relay" | "stream"
	Status int
	Code   string
	FP     string // message fingerprint
}

// RetKey counts returned model names.
type RetKey struct {
	Ts int64
	Key
	Returned string
}

// Msg is a normalised error message.
type Msg struct {
	Kind string
	Text string
	Ts   int64
}

// Batch is a set of additive deltas plus state updates applied atomically.
type Batch struct {
	Min     map[TKey]*metrics.Agg
	Ten     map[TKey]*metrics.Agg // 10-minute buckets
	Hour    map[TKey]*metrics.Agg
	ErrMin  map[ErrKey]int64
	ErrHour map[ErrKey]int64
	RetMin  map[RetKey]int64
	RetHour map[RetKey]int64
	Msgs    map[string]Msg
	Groups  map[string]int64
	State   map[string]string
}

// NewBatch returns an empty batch.
func NewBatch() *Batch {
	return &Batch{
		Min: map[TKey]*metrics.Agg{}, Ten: map[TKey]*metrics.Agg{}, Hour: map[TKey]*metrics.Agg{},
		ErrMin: map[ErrKey]int64{}, ErrHour: map[ErrKey]int64{},
		RetMin: map[RetKey]int64{}, RetHour: map[RetKey]int64{},
		Msgs: map[string]Msg{}, Groups: map[string]int64{}, State: map[string]string{},
	}
}

// Agg returns (creating if needed) the aggregate for k in m.
func Agg(m map[TKey]*metrics.Agg, k TKey) *metrics.Agg {
	a := m[k]
	if a == nil {
		a = &metrics.Agg{}
		m[k] = a
	}
	return a
}

// Empty reports whether the batch carries no data or state.
func (b *Batch) Empty() bool {
	return len(b.Min) == 0 && len(b.Ten) == 0 && len(b.Hour) == 0 && len(b.ErrMin) == 0 && len(b.ErrHour) == 0 &&
		len(b.RetMin) == 0 && len(b.RetHour) == 0 && len(b.State) == 0 && len(b.Groups) == 0
}

// Apply writes the batch in a single transaction.
func (s *Store) Apply(ctx context.Context, b *Batch) error {
	if b.Empty() {
		return nil
	}
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. resolve message ids (upsert also bumps last_seen; few distinct messages per batch)
	ids := map[string]int64{}
	if len(b.Msgs) > 0 {
		stmt, err := tx.PrepareContext(ctx, `INSERT INTO err_msg (fp, kind, text, first_seen, last_seen) VALUES (?,?,?,?,?)
 ON CONFLICT(fp) DO UPDATE SET last_seen = MAX(last_seen, excluded.last_seen) RETURNING id`)
		if err != nil {
			return err
		}
		defer stmt.Close()
		for fp, m := range b.Msgs {
			var id int64
			if err := stmt.QueryRowContext(ctx, fp, m.Kind, m.Text, m.Ts, m.Ts).Scan(&id); err != nil {
				return fmt.Errorf("err_msg: %w", err)
			}
			ids[fp] = id
		}
	}

	// 2. aggregates
	for i, m := range []map[TKey]*metrics.Agg{b.Min, b.Ten, b.Hour} {
		if len(m) == 0 {
			continue
		}
		stmt, err := tx.PrepareContext(ctx, s.aggUpsert[i])
		if err != nil {
			return err
		}
		args := make([]any, 0, 5+len(metrics.Columns()))
		for k, a := range m {
			args = args[:0]
			args = append(args, k.Ts, k.Grp, k.Channel, k.Model, k.Upstream)
			for _, f := range a.Fields() {
				args = append(args, *f)
			}
			if _, err := stmt.ExecContext(ctx, args...); err != nil {
				stmt.Close()
				return fmt.Errorf("agg upsert: %w", err)
			}
		}
		stmt.Close()
	}

	// 3. error counts
	for table, m := range map[string]map[ErrKey]int64{"err_1m": b.ErrMin, "err_1h": b.ErrHour} {
		if len(m) == 0 {
			continue
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+table+` (ts, grp, channel_id, model, upstream, kind, status, code, msg_id, cnt)
 VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(ts, grp, channel_id, model, upstream, kind, status, code, msg_id) DO UPDATE SET cnt = cnt + excluded.cnt`)
		if err != nil {
			return err
		}
		for k, n := range m {
			id, ok := ids[k.FP]
			if !ok {
				stmt.Close()
				return fmt.Errorf("missing message for fingerprint %s", k.FP)
			}
			if _, err := stmt.ExecContext(ctx, k.Ts, k.Grp, k.Channel, k.Model, k.Upstream, k.Kind, k.Status, k.Code, id, n); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	// 4. returned model counts
	for table, m := range map[string]map[RetKey]int64{"ret_1m": b.RetMin, "ret_1h": b.RetHour} {
		if len(m) == 0 {
			continue
		}
		stmt, err := tx.PrepareContext(ctx, "INSERT INTO "+table+` (ts, grp, channel_id, model, upstream, returned, cnt)
 VALUES (?,?,?,?,?,?,?) ON CONFLICT(ts, grp, channel_id, model, upstream, returned) DO UPDATE SET cnt = cnt + excluded.cnt`)
		if err != nil {
			return err
		}
		for k, n := range m {
			if _, err := stmt.ExecContext(ctx, k.Ts, k.Grp, k.Channel, k.Model, k.Upstream, k.Returned, n); err != nil {
				stmt.Close()
				return err
			}
		}
		stmt.Close()
	}

	// 5. groups + state
	for g, ts := range b.Groups {
		if _, err := tx.ExecContext(ctx, `INSERT INTO groups_seen (grp, last_seen) VALUES (?, ?)
 ON CONFLICT(grp) DO UPDATE SET last_seen = MAX(last_seen, excluded.last_seen)`, g, ts); err != nil {
			return err
		}
	}
	for k, v := range b.State {
		if _, err := tx.ExecContext(ctx, "INSERT INTO state (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v", k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}
