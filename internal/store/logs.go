package store

import (
	"context"
	"database/sql"
	"errors"
)

// AlertState is the persisted state of one alert subject.
type AlertState struct {
	Key       string
	Firing    bool
	Since     int64
	LastSent  int64
	LastValue float64
	Info      string
}

// LoadAlertStates returns all alert states.
func (s *Store) LoadAlertStates(ctx context.Context) (map[string]*AlertState, error) {
	rs, err := s.r.QueryContext(ctx, "SELECT k, firing, since, last_sent, last_value, info FROM alert_state")
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[string]*AlertState{}
	for rs.Next() {
		a := &AlertState{}
		var firing int
		if err := rs.Scan(&a.Key, &firing, &a.Since, &a.LastSent, &a.LastValue, &a.Info); err != nil {
			return nil, err
		}
		a.Firing = firing != 0
		out[a.Key] = a
	}
	return out, rs.Err()
}

// SaveAlertState upserts (or deletes when del) an alert state.
func (s *Store) SaveAlertState(ctx context.Context, a *AlertState, del bool) error {
	if del {
		_, err := s.w.ExecContext(ctx, "DELETE FROM alert_state WHERE k = ?", a.Key)
		return err
	}
	firing := 0
	if a.Firing {
		firing = 1
	}
	_, err := s.w.ExecContext(ctx, `INSERT INTO alert_state (k, firing, since, last_sent, last_value, info) VALUES (?,?,?,?,?,?)
 ON CONFLICT(k) DO UPDATE SET firing=excluded.firing, since=excluded.since, last_sent=excluded.last_sent, last_value=excluded.last_value, info=excluded.info`,
		a.Key, firing, a.Since, a.LastSent, a.LastValue, a.Info)
	return err
}

// AlertLog is one sent (or failed) notification.
type AlertLog struct {
	ID    int64  `json:"id"`
	Ts    int64  `json:"ts"`
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Sent  bool   `json:"sent"`
	Error string `json:"error"`
}

// AddAlertLog records a notification.
func (s *Store) AddAlertLog(ctx context.Context, l AlertLog) error {
	sent := 0
	if l.Sent {
		sent = 1
	}
	_, err := s.w.ExecContext(ctx, "INSERT INTO alert_log (ts, kind, title, body, sent, error) VALUES (?,?,?,?,?,?)",
		l.Ts, l.Kind, l.Title, l.Body, sent, l.Error)
	return err
}

// ListAlertLogs returns the most recent notifications.
func (s *Store) ListAlertLogs(ctx context.Context, limit int) ([]AlertLog, error) {
	rs, err := s.r.QueryContext(ctx, "SELECT id, ts, kind, title, body, sent, error FROM alert_log ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []AlertLog
	for rs.Next() {
		var l AlertLog
		var sent int
		if err := rs.Scan(&l.ID, &l.Ts, &l.Kind, &l.Title, &l.Body, &sent, &l.Error); err != nil {
			return nil, err
		}
		l.Sent = sent != 0
		out = append(out, l)
	}
	return out, rs.Err()
}

// ReportLog is one report delivery attempt.
type ReportLog struct {
	ID         int64  `json:"id"`
	Ts         int64  `json:"ts"`
	ReportID   string `json:"report_id"`
	Name       string `json:"name"`
	Slot       string `json:"slot"`
	OK         bool   `json:"ok"`
	Error      string `json:"error"`
	Recipients string `json:"recipients"`
}

// AddReportLog records a delivery.
func (s *Store) AddReportLog(ctx context.Context, l ReportLog) error {
	ok := 0
	if l.OK {
		ok = 1
	}
	_, err := s.w.ExecContext(ctx, "INSERT INTO report_log (ts, report_id, name, slot, ok, error, recipients) VALUES (?,?,?,?,?,?,?)",
		l.Ts, l.ReportID, l.Name, l.Slot, ok, l.Error, l.Recipients)
	return err
}

// ReportSlotDone reports whether a scheduled slot was already delivered successfully.
func (s *Store) ReportSlotDone(ctx context.Context, reportID, slot string) (bool, error) {
	var one int
	err := s.r.QueryRowContext(ctx, "SELECT 1 FROM report_log WHERE report_id = ? AND slot = ? AND ok = 1 LIMIT 1", reportID, slot).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ListReportLogs returns the most recent deliveries.
func (s *Store) ListReportLogs(ctx context.Context, limit int) ([]ReportLog, error) {
	rs, err := s.r.QueryContext(ctx, "SELECT id, ts, report_id, name, slot, ok, error, recipients FROM report_log ORDER BY id DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []ReportLog
	for rs.Next() {
		var l ReportLog
		var ok int
		if err := rs.Scan(&l.ID, &l.Ts, &l.ReportID, &l.Name, &l.Slot, &ok, &l.Error, &l.Recipients); err != nil {
			return nil, err
		}
		l.OK = ok != 0
		out = append(out, l)
	}
	return out, rs.Err()
}
