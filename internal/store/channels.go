package store

import (
	"context"
	"strings"
	"time"
)

// Channel is the local snapshot of a new-api channel.
type Channel struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Type         int64    `json:"type"`
	Status       int64    `json:"status"`
	Groups       []string `json:"groups"`
	Models       string   `json:"-"`
	Tag          string   `json:"tag"`
	Priority     int64    `json:"priority"`
	Weight       int64    `json:"weight"`
	StatusReason string   `json:"status_reason"`
	StatusTime   int64    `json:"status_time"`
	Deleted      bool     `json:"deleted"`
}

// SplitGroups splits new-api's comma separated group list.
func SplitGroups(s string) []string {
	var out []string
	for _, g := range strings.Split(s, ",") {
		if g = strings.TrimSpace(g); g != "" {
			out = append(out, g)
		}
	}
	return out
}

// SaveChannels replaces the channel snapshot; channels missing from list are
// marked deleted (their names are kept for history).
func (s *Store) SaveChannels(ctx context.Context, list []Channel) error {
	tx, err := s.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if _, err := tx.ExecContext(ctx, "UPDATE channels SET deleted = 1"); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO channels (id, name, type, status, groups, models, tag, priority, weight, status_reason, status_time, deleted, updated_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?,0,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, type=excluded.type, status=excluded.status,
 groups=excluded.groups, models=excluded.models, tag=excluded.tag, priority=excluded.priority, weight=excluded.weight,
 status_reason=excluded.status_reason, status_time=excluded.status_time, deleted=0, updated_at=excluded.updated_at`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range list {
		if _, err := stmt.ExecContext(ctx, c.ID, c.Name, c.Type, c.Status, strings.Join(c.Groups, ","), c.Models, c.Tag,
			c.Priority, c.Weight, c.StatusReason, c.StatusTime, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadChannels returns all known channels (including deleted ones).
func (s *Store) LoadChannels(ctx context.Context) (map[int64]*Channel, error) {
	rs, err := s.r.QueryContext(ctx, `SELECT id, name, type, status, groups, models, tag, priority, weight, status_reason, status_time, deleted FROM channels`)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := map[int64]*Channel{}
	for rs.Next() {
		c := &Channel{}
		var groups string
		var deleted int
		if err := rs.Scan(&c.ID, &c.Name, &c.Type, &c.Status, &groups, &c.Models, &c.Tag, &c.Priority, &c.Weight,
			&c.StatusReason, &c.StatusTime, &deleted); err != nil {
			return nil, err
		}
		c.Groups = SplitGroups(groups)
		c.Deleted = deleted != 0
		out[c.ID] = c
	}
	return out, rs.Err()
}
