// Package store is the local SQLite database holding pre-aggregated metrics,
// error samples, channel snapshots, settings and runtime state.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
)

// Store wraps a single-writer / multi-reader SQLite database.
type Store struct {
	path string
	w    *sql.DB // writer: exactly one connection
	r    *sql.DB // readers

	aggUpsert [3]string // agg_1m, agg_10m, agg_1h
}

// Open opens (and migrates) the database at path.
func Open(path string) (*Store, error) {
	common := "_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-4000)&_pragma=temp_store(MEMORY)"
	w, err := sql.Open("sqlite", "file:"+path+"?"+common+"&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	w.SetMaxOpenConns(1)
	w.SetMaxIdleConns(1)
	w.SetConnMaxLifetime(0)

	// auto_vacuum must be set before the first table is created.
	if _, err := w.Exec("PRAGMA auto_vacuum=INCREMENTAL"); err != nil {
		w.Close()
		return nil, err
	}
	r, err := sql.Open("sqlite", "file:"+path+"?"+common+"&_pragma=query_only(1)")
	if err != nil {
		w.Close()
		return nil, err
	}
	r.SetMaxOpenConns(4)
	r.SetMaxIdleConns(2)

	s := &Store{path: path, w: w, r: r}
	if err := s.migrate(); err != nil {
		s.Close()
		return nil, fmt.Errorf("初始化本地数据库失败: %w", err)
	}
	s.aggUpsert[0] = aggUpsertSQL("agg_1m")
	s.aggUpsert[1] = aggUpsertSQL("agg_10m")
	s.aggUpsert[2] = aggUpsertSQL("agg_1h")
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error {
	e1 := s.r.Close()
	e2 := s.w.Close()
	return errors.Join(e1, e2)
}

func aggTableSQL(name string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE IF NOT EXISTS %s (\n ts INTEGER NOT NULL, grp TEXT NOT NULL, channel_id INTEGER NOT NULL, model TEXT NOT NULL, upstream TEXT NOT NULL", name)
	for _, c := range metrics.Columns() {
		fmt.Fprintf(&b, ",\n %s INTEGER NOT NULL DEFAULT 0", c)
	}
	b.WriteString(",\n PRIMARY KEY (ts, grp, channel_id, model, upstream)\n) WITHOUT ROWID")
	return b.String()
}

func aggUpsertSQL(table string) string {
	cols := metrics.Columns()
	var b strings.Builder
	fmt.Fprintf(&b, "INSERT INTO %s (ts, grp, channel_id, model, upstream, %s) VALUES (?,?,?,?,?%s) ON CONFLICT(ts, grp, channel_id, model, upstream) DO UPDATE SET ",
		table, strings.Join(cols, ", "), strings.Repeat(",?", len(cols)))
	for i, c := range cols {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s = %s + excluded.%s", c, c, c)
	}
	return b.String()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS state (k TEXT PRIMARY KEY, v TEXT NOT NULL) WITHOUT ROWID`,
		aggTableSQL("agg_1m"),
		aggTableSQL("agg_10m"),
		aggTableSQL("agg_1h"),
	}
	for _, t := range []string{"err_1m", "err_1h"} {
		stmts = append(stmts, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
 ts INTEGER NOT NULL, grp TEXT NOT NULL, channel_id INTEGER NOT NULL, model TEXT NOT NULL, upstream TEXT NOT NULL,
 kind TEXT NOT NULL, status INTEGER NOT NULL, code TEXT NOT NULL, msg_id INTEGER NOT NULL, cnt INTEGER NOT NULL,
 PRIMARY KEY (ts, grp, channel_id, model, upstream, kind, status, code, msg_id)) WITHOUT ROWID`, t))
	}
	for _, t := range []string{"ret_1m", "ret_1h"} {
		stmts = append(stmts, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
 ts INTEGER NOT NULL, grp TEXT NOT NULL, channel_id INTEGER NOT NULL, model TEXT NOT NULL, upstream TEXT NOT NULL,
 returned TEXT NOT NULL, cnt INTEGER NOT NULL,
 PRIMARY KEY (ts, grp, channel_id, model, upstream, returned)) WITHOUT ROWID`, t))
	}
	stmts = append(stmts,
		`CREATE TABLE IF NOT EXISTS err_msg (id INTEGER PRIMARY KEY AUTOINCREMENT, fp TEXT NOT NULL UNIQUE, kind TEXT NOT NULL,
 text TEXT NOT NULL, first_seen INTEGER NOT NULL, last_seen INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS channels (id INTEGER PRIMARY KEY, name TEXT NOT NULL, type INTEGER NOT NULL, status INTEGER NOT NULL,
 groups TEXT NOT NULL, models TEXT NOT NULL, tag TEXT NOT NULL, priority INTEGER NOT NULL, weight INTEGER NOT NULL,
 status_reason TEXT NOT NULL DEFAULT '', status_time INTEGER NOT NULL DEFAULT 0, deleted INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS groups_seen (grp TEXT PRIMARY KEY, last_seen INTEGER NOT NULL) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS alert_state (k TEXT PRIMARY KEY, firing INTEGER NOT NULL, since INTEGER NOT NULL,
 last_sent INTEGER NOT NULL, last_value REAL NOT NULL, info TEXT NOT NULL) WITHOUT ROWID`,
		`CREATE TABLE IF NOT EXISTS alert_log (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, kind TEXT NOT NULL,
 title TEXT NOT NULL, body TEXT NOT NULL, sent INTEGER NOT NULL, error TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_log_ts ON alert_log(ts)`,
		`CREATE TABLE IF NOT EXISTS report_log (id INTEGER PRIMARY KEY AUTOINCREMENT, ts INTEGER NOT NULL, report_id TEXT NOT NULL,
 name TEXT NOT NULL, slot TEXT NOT NULL, ok INTEGER NOT NULL, error TEXT NOT NULL, recipients TEXT NOT NULL)`,
		`CREATE INDEX IF NOT EXISTS idx_report_log_ts ON report_log(ts)`,
	)
	for _, q := range stmts {
		if _, err := s.w.Exec(q); err != nil {
			return fmt.Errorf("%w: %s", err, firstLine(q))
		}
	}
	// databases created by older versions: add metric columns introduced later
	for _, t := range []string{"agg_1m", "agg_10m", "agg_1h"} {
		if err := s.addMissingColumns(t); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) addMissingColumns(table string) error {
	rs, err := s.w.Query("SELECT name FROM pragma_table_info(?)", table)
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for rs.Next() {
		var n string
		if err := rs.Scan(&n); err != nil {
			rs.Close()
			return err
		}
		have[n] = true
	}
	rs.Close()
	for _, c := range metrics.Columns() {
		if !have[c] {
			if _, err := s.w.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s INTEGER NOT NULL DEFAULT 0", table, c)); err != nil {
				return fmt.Errorf("migrate %s.%s: %w", table, c, err)
			}
		}
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	return s
}

// ---------- state ----------

// GetState returns a state value.
func (s *Store) GetState(ctx context.Context, k string) (string, bool, error) {
	var v string
	err := s.r.QueryRowContext(ctx, "SELECT v FROM state WHERE k = ?", k).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

// SetState stores a state value.
func (s *Store) SetState(ctx context.Context, k, v string) error {
	_, err := s.w.ExecContext(ctx, "INSERT INTO state (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v", k, v)
	return err
}

// DeleteState removes state values.
func (s *Store) DeleteState(ctx context.Context, keys ...string) error {
	for _, k := range keys {
		if _, err := s.w.ExecContext(ctx, "DELETE FROM state WHERE k = ?", k); err != nil {
			return err
		}
	}
	return nil
}

// SetStates stores several values atomically.
func (s *Store) SetStates(ctx context.Context, kv map[string]string) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for k, v := range kv {
		if _, err := tx.ExecContext(ctx, "INSERT INTO state (k, v) VALUES (?, ?) ON CONFLICT(k) DO UPDATE SET v = excluded.v", k, v); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- size / maintenance ----------

// SizeBytes returns the database file size including WAL.
func (s *Store) SizeBytes() int64 {
	var n int64
	for _, p := range []string{s.path, s.path + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			n += st.Size()
		}
	}
	return n
}

// Retention describes cleanup cut-offs (unix seconds; rows with ts < cut-off are removed).
type Retention struct {
	MinuteBefore int64
	HourBefore   int64
	ErrorBefore  int64
	LogsBefore   int64
}

// Cleanup removes expired rows and reclaims some free pages.
func (s *Store) Cleanup(ctx context.Context, r Retention) (int64, error) {
	var total int64
	del := func(q string, arg int64) error {
		res, err := s.w.ExecContext(ctx, q, arg)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		total += n
		return nil
	}
	steps := []struct {
		q   string
		arg int64
	}{
		{"DELETE FROM agg_1m WHERE ts < ?", r.MinuteBefore},
		{"DELETE FROM agg_10m WHERE ts < ?", r.MinuteBefore},
		{"DELETE FROM err_1m WHERE ts < ?", r.MinuteBefore},
		{"DELETE FROM ret_1m WHERE ts < ?", r.MinuteBefore},
		{"DELETE FROM agg_1h WHERE ts < ?", r.HourBefore},
		{"DELETE FROM ret_1h WHERE ts < ?", r.HourBefore},
		{"DELETE FROM err_1h WHERE ts < ?", r.ErrorBefore},
		{"DELETE FROM alert_log WHERE ts < ?", r.LogsBefore},
		{"DELETE FROM report_log WHERE ts < ?", r.LogsBefore},
	}
	for _, st := range steps {
		if err := del(st.q, st.arg); err != nil {
			return total, err
		}
	}
	// messages no longer referenced by any retained error row
	if err := del(`DELETE FROM err_msg WHERE last_seen < ? AND id NOT IN (SELECT msg_id FROM err_1h) AND id NOT IN (SELECT msg_id FROM err_1m)`, r.ErrorBefore); err != nil {
		return total, err
	}
	_, _ = s.w.ExecContext(ctx, "PRAGMA incremental_vacuum(2000)")
	_, _ = s.w.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
	return total, nil
}
