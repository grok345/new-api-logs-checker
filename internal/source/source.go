// Package source reads new-api's MySQL database with a read-only account.
// Every query is a cheap primary-key range scan or a tiny table read.
package source

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

// Log types used by new-api.
const (
	TypeConsume = 2
	TypeError   = 5
	TypeRefund  = 6
)

// Row is one row of new-api's `logs` table (only the columns we need).
type Row struct {
	ID               int64
	Type             int
	CreatedAt        int64
	Group            string
	ChannelID        int64
	Model            string
	PromptTokens     int64
	CompletionTokens int64
	Quota            int64
	UseTime          int64
	IsStream         bool
	Other            string // only for types 2/5/6
	Content          string // only for type 5, truncated
}

// Channel is one row of new-api's `channels` table (no secrets).
type Channel struct {
	ID        int64
	Name      string
	Type      int64
	Status    int64
	Groups    string // comma separated
	Models    string
	Tag       string
	Priority  int64
	Weight    int64
	OtherInfo string // only when the account has SELECT on other_info
}

// Source is the read interface used by the collector (mockable in tests).
type Source interface {
	MaxID(ctx context.Context) (int64, error)
	FirstIDSince(ctx context.Context, ts int64) (int64, bool, error)
	FetchAfter(ctx context.Context, afterID int64, limit int) ([]Row, error)
	FetchBefore(ctx context.Context, beforeID int64, limit int) ([]Row, error)
	FetchIDs(ctx context.Context, ids []int64) ([]Row, error)
	Channels(ctx context.Context) ([]Channel, error)
	Ping(ctx context.Context) error
	Close() error
}

// Open returns the MySQL source, or the built-in mock for "mock://" DSNs.
func Open(dsn string) (Source, error) {
	if IsMockDSN(dsn) {
		return ParseMockDSN(dsn)
	}
	return OpenMySQL(dsn)
}

// MySQL implements Source.
type MySQL struct {
	db           *sql.DB
	hasOtherInfo int // 0 unknown, 1 yes, -1 no
}

// QueryTimeout bounds every statement server-side (MAX_EXECUTION_TIME) and client-side.
const QueryTimeout = 5 * time.Second

// OpenMySQL connects using dsn. Session settings make every SELECT time out
// after 5 seconds on the server.
func OpenMySQL(dsn string) (*MySQL, error) {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		return nil, fmt.Errorf("SOURCE_DSN 格式错误: %w", err)
	}
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	// Server-side timeout (ms) for every SELECT on this session. The driver's
	// default connection charset is already utf8mb4.
	cfg.Params["max_execution_time"] = "5000"
	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Second
	}
	if cfg.ReadTimeout == 0 {
		cfg.ReadTimeout = 30 * time.Second
	}
	cfg.InterpolateParams = true // avoid server-side prepared statements
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
	return &MySQL{db: db}, nil
}

// Close closes the pool.
func (m *MySQL) Close() error { return m.db.Close() }

// Ping checks connectivity.
func (m *MySQL) Ping(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	return m.db.PingContext(ctx)
}

// MaxID returns the current maximum log id.
func (m *MySQL) MaxID(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var id sql.NullInt64
	err := m.db.QueryRowContext(ctx, "SELECT MAX(id) FROM logs").Scan(&id)
	return id.Int64, err
}

// FirstIDSince returns the smallest id with created_at >= ts (uses the
// (created_at, id) index).
func (m *MySQL) FirstIDSince(ctx context.Context, ts int64) (int64, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	var id int64
	err := m.db.QueryRowContext(ctx, "SELECT id FROM logs WHERE created_at >= ? ORDER BY created_at, id LIMIT 1", ts).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

const rowCols = "id, COALESCE(type,0), COALESCE(created_at,0), COALESCE(`group`,''), COALESCE(channel_id,0), " +
	"COALESCE(model_name,''), COALESCE(prompt_tokens,0), COALESCE(completion_tokens,0), COALESCE(quota,0), " +
	"COALESCE(use_time,0), COALESCE(is_stream,0), " +
	"IF(type IN (2,5,6), COALESCE(other,''), ''), IF(type = 5, LEFT(COALESCE(content,''), 1000), '')"

// FetchAfter returns rows with id > afterID in ascending order.
func (m *MySQL) FetchAfter(ctx context.Context, afterID int64, limit int) ([]Row, error) {
	return m.query(ctx, "SELECT "+rowCols+" FROM logs WHERE id > ? ORDER BY id LIMIT ?", afterID, limit)
}

// FetchBefore returns rows with id < beforeID in descending order.
func (m *MySQL) FetchBefore(ctx context.Context, beforeID int64, limit int) ([]Row, error) {
	return m.query(ctx, "SELECT "+rowCols+" FROM logs WHERE id < ? ORDER BY id DESC LIMIT ?", beforeID, limit)
}

// FetchIDs returns the rows among ids that exist now.
func (m *MySQL) FetchIDs(ctx context.Context, ids []int64) ([]Row, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return m.query(ctx, "SELECT "+rowCols+" FROM logs WHERE id IN ("+ph+") ORDER BY id", args...)
}

func (m *MySQL) query(ctx context.Context, q string, args ...any) ([]Row, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout+2*time.Second)
	defer cancel()
	rs, err := m.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []Row
	for rs.Next() {
		var r Row
		var stream int64
		if err := rs.Scan(&r.ID, &r.Type, &r.CreatedAt, &r.Group, &r.ChannelID, &r.Model, &r.PromptTokens,
			&r.CompletionTokens, &r.Quota, &r.UseTime, &stream, &r.Other, &r.Content); err != nil {
			return nil, err
		}
		r.IsStream = stream != 0
		out = append(out, r)
	}
	return out, rs.Err()
}

// Channels reads the channel list. other_info is read only if the account has
// been granted SELECT on it (detected automatically).
func (m *MySQL) Channels(ctx context.Context) ([]Channel, error) {
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	base := "SELECT id, COALESCE(name,''), COALESCE(type,0), COALESCE(status,0), COALESCE(`group`,''), " +
		"COALESCE(models,''), COALESCE(tag,''), COALESCE(priority,0), COALESCE(weight,0)"
	withInfo := m.hasOtherInfo >= 0
	q := base
	if withInfo {
		q += ", COALESCE(other_info,'')"
	}
	q += " FROM channels"
	rs, err := m.db.QueryContext(ctx, q)
	if err != nil && withInfo && isColumnDenied(err) {
		m.hasOtherInfo = -1
		return m.Channels(ctx)
	}
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	if withInfo {
		m.hasOtherInfo = 1
	}
	var out []Channel
	for rs.Next() {
		var c Channel
		dest := []any{&c.ID, &c.Name, &c.Type, &c.Status, &c.Groups, &c.Models, &c.Tag, &c.Priority, &c.Weight}
		if withInfo {
			dest = append(dest, &c.OtherInfo)
		}
		if err := rs.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rs.Err()
}

// HasOtherInfo reports whether other_info is readable (after first Channels call).
func (m *MySQL) HasOtherInfo() bool { return m.hasOtherInfo > 0 }

func isColumnDenied(err error) bool {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		// 1143: column access denied, 1054: unknown column
		return me.Number == 1143 || me.Number == 1054
	}
	return false
}
