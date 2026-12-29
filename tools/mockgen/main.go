// Command mockgen fills a development MySQL with new-api style `logs` and
// `channels` tables and keeps inserting realistic fake traffic, so that
// new-api-logs-checker can be developed and tested without touching production.
//
//	go run ./tools/mockgen -dsn 'root:devroot@tcp(127.0.0.1:13306)/new-api' -history 6h -rpm 600
//
// It also creates the read-only account (column-level grants) exactly as the
// deployment guide describes, so permission problems show up in development.
package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/grok345/new-api-logs-checker/internal/source"
)

// Schema of new-api v1.0.0-rc.49 / rc.51 (identical for the columns we read).
const logsDDL = "CREATE TABLE IF NOT EXISTS `logs` (" +
	"`id` bigint NOT NULL AUTO_INCREMENT, `user_id` bigint DEFAULT NULL, `created_at` bigint DEFAULT NULL, `type` bigint DEFAULT NULL," +
	"`content` longtext, `username` varchar(191) DEFAULT '', `token_name` varchar(191) DEFAULT '', `model_name` varchar(191) DEFAULT ''," +
	"`quota` bigint DEFAULT '0', `prompt_tokens` bigint DEFAULT '0', `completion_tokens` bigint DEFAULT '0', `use_time` bigint DEFAULT '0'," +
	"`is_stream` tinyint(1) DEFAULT NULL, `channel_id` bigint DEFAULT NULL, `channel_name` longtext, `token_id` bigint DEFAULT '0'," +
	"`group` varchar(191) DEFAULT NULL, `ip` varchar(191) DEFAULT '', `request_id` varchar(64) DEFAULT '', `upstream_request_id` varchar(128) DEFAULT ''," +
	"`other` longtext, PRIMARY KEY (`id`), KEY `idx_created_at_id` (`created_at`,`id`), KEY `idx_created_at_type` (`created_at`,`type`)," +
	"KEY `idx_logs_channel_id` (`channel_id`), KEY `idx_logs_group` (`group`), KEY `idx_logs_model_name` (`model_name`)" +
	") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_general_ci"

const channelsDDL = "CREATE TABLE IF NOT EXISTS `channels` (" +
	"`id` bigint NOT NULL AUTO_INCREMENT, `type` bigint DEFAULT '0', `key` longtext NOT NULL, `open_ai_organization` longtext, `test_model` longtext," +
	"`status` bigint DEFAULT '1', `name` varchar(191) DEFAULT NULL, `weight` bigint unsigned DEFAULT '0', `created_time` bigint DEFAULT NULL," +
	"`test_time` bigint DEFAULT NULL, `response_time` bigint DEFAULT NULL, `base_url` varchar(191) DEFAULT '', `other` longtext, `balance` double DEFAULT NULL," +
	"`balance_updated_time` bigint DEFAULT NULL, `models` longtext, `group` varchar(64) DEFAULT 'default', `used_quota` bigint DEFAULT '0'," +
	"`model_mapping` text, `status_code_mapping` varchar(1024) DEFAULT '', `priority` bigint DEFAULT '0', `auto_ban` bigint DEFAULT '1', `other_info` longtext," +
	"`tag` varchar(191) DEFAULT NULL, `setting` text, `param_override` text, `channel_info` json DEFAULT NULL, `settings` longtext, `header_override` text," +
	"`remark` varchar(255) DEFAULT NULL, PRIMARY KEY (`id`), KEY `idx_channels_tag` (`tag`), KEY `idx_channels_name` (`name`)" +
	") ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"

func main() {
	dsn := flag.String("dsn", "root:devroot@tcp(127.0.0.1:13306)/new-api", "MySQL DSN with DDL/GRANT privileges (development only!)")
	rpm := flag.Float64("rpm", 600, "simulated requests per minute")
	history := flag.Duration("history", 6*time.Hour, "history to insert before going live")
	roUser := flag.String("ro-user", "checker_ro", "read-only user to create (empty = skip)")
	roPass := flag.String("ro-pass", "checker_ro_dev", "read-only user password")
	once := flag.Bool("once", false, "insert history and exit")
	flag.Parse()
	if strings.Contains(*dsn, "@tcp(mysql:3306)") {
		log.Fatal("refusing to run against a host named 'mysql' — mockgen is for development databases only")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	db, err := sql.Open("mysql", *dsn+"?multiStatements=true&parseTime=false")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	for i := 0; ; i++ {
		if err = db.PingContext(ctx); err == nil {
			break
		}
		if i > 30 {
			log.Fatal(err)
		}
		log.Printf("waiting for MySQL: %v", err)
		time.Sleep(2 * time.Second)
	}
	must(exec(ctx, db, logsDDL))
	must(exec(ctx, db, channelsDDL))
	if *roUser != "" {
		createReadOnly(ctx, db, *roUser, *roPass)
	}

	days := int(history.Hours()/24) + 2
	m := source.NewMock(*rpm, days, time.Now)
	now := time.Now().Unix()
	var last int64
	_ = db.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM logs").Scan(&last)
	if last == 0 {
		last = m.IDAt(now-int64(history.Seconds())) - 1
	}
	log.Printf("history: inserting ids %d..%d", last+1, m.IDAt(now))
	pending := map[int64]bool{}
	start := time.Now()
	n := 0
	for {
		now = time.Now().Unix()
		hi := m.IDAt(now)
		var ids []int64
		for id := range pending {
			if m.Visible(id, now) {
				ids = append(ids, id)
				delete(pending, id)
			}
		}
		for id := last + 1; id <= hi; id++ {
			if m.Visible(id, now) {
				ids = append(ids, id)
			} else if id%1009 != 0 { // late commit; 1009 = rolled back forever
				pending[id] = true
			}
		}
		last = hi
		for i := 0; i < len(ids); i += 500 {
			j := min(i+500, len(ids))
			must(insertRows(ctx, db, m, ids[i:j]))
			n += j - i
		}
		syncChannels(ctx, db, m)
		if n > 0 && time.Since(start) > 2*time.Second {
			log.Printf("inserted %d rows (max id %d)", n, last)
			start = time.Now()
			n = 0
		}
		if *once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func insertRows(ctx context.Context, db *sql.DB, m *source.Mock, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("INSERT IGNORE INTO logs (id, user_id, created_at, type, content, username, token_name, model_name, quota, prompt_tokens, completion_tokens, use_time, is_stream, channel_id, token_id, `group`, ip, other) VALUES ")
	args := make([]any, 0, len(ids)*18)
	for i, id := range ids {
		r := m.Row(id)
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)")
		content := r.Content
		if r.Type == 1 || r.Type == 3 || r.Type == 4 {
			content = "mock management log"
		}
		args = append(args, r.ID, 1+id%50, r.CreatedAt, r.Type, content, fmt.Sprintf("user%d", id%50), "default", r.Model,
			r.Quota, r.PromptTokens, r.CompletionTokens, r.UseTime, r.IsStream, r.ChannelID, id%50, r.Group, "203.0.113.1", r.Other)
	}
	_, err := db.ExecContext(ctx, b.String(), args...)
	return err
}

func syncChannels(ctx context.Context, db *sql.DB, m *source.Mock) {
	list, _ := m.Channels(ctx)
	for _, c := range list {
		_, err := db.ExecContext(ctx, "INSERT INTO channels (id, type, `key`, status, name, weight, models, `group`, other_info, tag) VALUES (?,?,?,?,?,?,?,?,?,?) "+
			"ON DUPLICATE KEY UPDATE status=VALUES(status), other_info=VALUES(other_info), name=VALUES(name)",
			c.ID, c.Type, "sk-mock-secret-key-must-not-be-readable", c.Status, c.Name, c.Weight, c.Models, c.Groups, c.OtherInfo, "")
		if err != nil {
			log.Printf("channels: %v", err)
		}
	}
}

func createReadOnly(ctx context.Context, db *sql.DB, user, pass string) {
	var dbName string
	must(db.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&dbName))
	stmts := []string{
		fmt.Sprintf("CREATE USER IF NOT EXISTS '%s'@'%%' IDENTIFIED BY '%s' WITH MAX_USER_CONNECTIONS 3", user, pass),
		fmt.Sprintf("GRANT SELECT (id, type, created_at, `group`, channel_id, model_name, prompt_tokens, completion_tokens, quota, use_time, is_stream, content, other) ON `%s`.logs TO '%s'@'%%'", dbName, user),
		fmt.Sprintf("GRANT SELECT (id, name, type, status, `group`, models, tag, priority, weight, other_info) ON `%s`.channels TO '%s'@'%%'", dbName, user),
	}
	for _, q := range stmts {
		if err := exec(ctx, db, q); err != nil {
			log.Printf("read-only user: %v", err)
		}
	}
	log.Printf("read-only user %q ready (column-level grants)", user)
}

func exec(ctx context.Context, db *sql.DB, q string) error {
	_, err := db.ExecContext(ctx, q)
	return err
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

func init() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.Ltime)
}
