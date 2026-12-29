// Package app wires the components together and owns runtime settings.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/alert"
	"github.com/grok345/new-api-logs-checker/internal/balance"
	"github.com/grok345/new-api-logs-checker/internal/collector"
	"github.com/grok345/new-api-logs-checker/internal/config"
	"github.com/grok345/new-api-logs-checker/internal/fsutil"
	"github.com/grok345/new-api-logs-checker/internal/notify"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/report"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/source"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

const (
	// kSettings: before v1.4 the settings lived in the SQLite state table;
	// they are moved to the settings file on the first start.
	kSettings = "settings"
	// SettingsFile is the settings file in the configuration directory.
	SettingsFile = "settings.json"
	// savedBy marks a settings file written by the console (as opposed to a
	// hand-written first-start seed).
	savedBy = "new-api-logs-checker"
)

// App holds every component.
type App struct {
	Cfg       config.Config
	Log       *slog.Logger
	Store     *store.Store
	Source    source.Source
	Collector *collector.Collector
	Engine    *query.Engine
	Alerts    *alert.Engine
	Reports   *report.Scheduler
	Balances  *balance.Checker
	Cipher    *settings.Cipher

	mu       sync.RWMutex
	settings *settings.Settings
	saveMu   sync.Mutex // one settings write at a time
	unlock   func()
}

// New opens the local store, loads settings and builds all components.
func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录失败: %w", err)
	}
	// the configuration directory must be writable: settings are saved there
	if err := fsutil.CheckWritable(cfg.ConfDir()); err != nil {
		return nil, fmt.Errorf("配置目录 %s 不可写（docker-compose.yml 里的 ./config 是否还是只读挂载 :ro？去掉 :ro 后重新 docker compose up -d）: %w", cfg.ConfDir(), err)
	}
	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "checker.db"))
	if err != nil {
		unlock()
		return nil, err
	}
	a := &App{Cfg: cfg, Log: log, Store: st, unlock: unlock}

	key := cfg.SecretKey
	if key == "" {
		key, err = a.fileSecret()
		if err != nil {
			a.Close()
			return nil, err
		}
		log.Warn("SECRET_KEY 未设置，使用配置目录里的 secret.key（备份配置目录时一并备份）", "file", filepath.Join(cfg.ConfDir(), "secret.key"))
	}
	if a.Cipher, err = settings.NewCipher(key); err != nil {
		a.Close()
		return nil, err
	}
	if err := a.loadSettings(ctx); err != nil {
		a.Close()
		return nil, err
	}

	src, err := source.Open(cfg.SourceDSN)
	if err != nil {
		a.Close()
		return nil, err
	}
	if source.IsMockDSN(cfg.SourceDSN) {
		log.Warn("using the built-in MOCK data source (demo / development only)")
	}
	a.Source = src
	a.Engine = query.NewEngine(st, a.Settings)
	a.Collector = collector.New(src, st, a.Settings, log.With("component", "collector"))
	a.Alerts = alert.New(alert.Deps{
		Store: st, Settings: a.Settings, Status: a.Collector.Status, Channels: a.Engine.Channels,
		SendTelegram: a.SendTelegram, Log: log.With("component", "alert"),
	})
	a.Collector.OnChannelEvent = a.Alerts.OnChannelEvent
	a.Reports = report.New(report.Deps{
		Store: st, Engine: a.Engine, Settings: a.Settings, SendEmail: a.SendEmail, SendPhotos: a.SendTelegramPhotos, SendText: a.SendTelegramText,
		Notify: a.Alerts.Notify, Log: log.With("component", "report"),
	})
	a.Balances = balance.New(balance.Deps{
		Store: st, Settings: a.Settings, Decrypt: a.Cipher.Decrypt, OnLow: a.Alerts.OnBalance,
		Log: log.With("component", "balance"),
	})
	return a, nil
}

// fileSecret returns the encryption key kept in the configuration directory
// (created on the first start) when SECRET_KEY is not set.
func (a *App) fileSecret() (string, error) {
	p := filepath.Join(a.Cfg.ConfDir(), "secret.key")
	read := func(p string) string {
		if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 32 {
			return strings.TrimSpace(string(b))
		}
		return ""
	}
	if k := read(p); k != "" {
		return k, nil
	}
	k := read(filepath.Join(a.Cfg.DataDir, "secret.key")) // before v1.4 it lived in the data directory
	if k != "" {
		a.Log.Info("copied secret.key from the data directory to the config directory", "file", p)
	} else {
		buf := make([]byte, 32)
		if _, err := rand.Read(buf); err != nil {
			return "", err
		}
		k = hex.EncodeToString(buf)
	}
	if err := fsutil.WriteFile(p, []byte(k+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("写入 %s 失败: %w", p, err)
	}
	return k, nil
}

// SettingsPath is the settings file.
func (a *App) SettingsPath() string { return filepath.Join(a.Cfg.ConfDir(), SettingsFile) }

// loadSettings reads the settings file. Without one, the settings are moved
// over from the local database (upgrade from before v1.4) or, on the first
// start, built from the defaults and the optional seed files.
func (a *App) loadSettings(ctx context.Context) error {
	path := a.SettingsPath()
	raw, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("读取 %s 失败: %w", path, err)
	}
	exists := err == nil
	if exists && isSettingsFile(raw) {
		s, err := settings.MergeDefaults(raw)
		if err != nil {
			return fmt.Errorf("%s 格式错误: %w", path, err)
		}
		if err := s.Validate(); err != nil {
			a.Log.Warn("settings file invalid, keeping as-is", "file", path, "err", err)
		}
		a.settings = s
		return a.Store.DeleteState(ctx, kSettings) // a leftover of the move from the database
	}

	var s *settings.Settings
	dbRaw, inDB, err := a.Store.GetState(ctx, kSettings)
	if err != nil {
		return err
	}
	if inDB { // upgrade: the settings are in the local database
		if s, err = settings.MergeDefaults([]byte(dbRaw)); err != nil {
			return fmt.Errorf("本地设置损坏: %w", err)
		}
		if err := s.Validate(); err != nil {
			a.Log.Warn("stored settings invalid, keeping as-is", "err", err)
		}
	} else if s, err = a.seedSettings(); err != nil { // first start
		return err
	}
	// a file not written by the console (e.g. the settings seed) is kept as .bak
	if exists {
		if err := os.Rename(path, path+".bak"); err != nil {
			return fmt.Errorf("备份 %s 失败: %w", path, err)
		}
		a.Log.Info("existing settings file was not written by the console, kept as .bak", "file", path+".bak")
	}
	if err := a.persist(s); err != nil {
		return err
	}
	a.settings = s
	if inDB {
		a.Log.Info("moved the settings from the local database to the settings file", "file", path)
		return a.Store.DeleteState(ctx, kSettings)
	}
	return nil
}

// seedSettings: defaults + SETTINGS_SEED + VENDOR_RULES_SEED (first start).
func (a *App) seedSettings() (*settings.Settings, error) {
	s := settings.Default()
	if a.Cfg.SettingsSeed != "" {
		b, err := os.ReadFile(a.Cfg.SettingsSeed)
		if err != nil {
			return nil, fmt.Errorf("读取 SETTINGS_SEED 失败: %w", err)
		}
		if s, err = settings.MergeDefaults(b); err != nil {
			return nil, fmt.Errorf("SETTINGS_SEED 格式错误: %w", err)
		}
		a.Log.Info("imported settings seed", "file", a.Cfg.SettingsSeed)
	}
	if a.Cfg.VendorRulesSeed != "" {
		b, err := os.ReadFile(a.Cfg.VendorRulesSeed)
		if err != nil {
			return nil, fmt.Errorf("读取 VENDOR_RULES_SEED 失败: %w", err)
		}
		var rules []settings.VendorRule
		if err := json.Unmarshal(b, &rules); err != nil {
			return nil, fmt.Errorf("VENDOR_RULES_SEED 格式错误: %w", err)
		}
		s.Vendors = rules
		a.Log.Info("imported vendor rules seed", "file", a.Cfg.VendorRulesSeed, "rules", len(rules))
	}
	if err := s.Validate(); err != nil {
		return nil, fmt.Errorf("初始设置无效: %w", err)
	}
	if err := a.Cipher.ApplySecrets(s, settings.Default()); err != nil {
		return nil, err
	}
	return s, nil
}

// isSettingsFile reports whether raw was written by the console.
func isSettingsFile(raw []byte) bool {
	var m struct {
		SavedBy string `json:"saved_by"`
	}
	return json.Unmarshal(raw, &m) == nil && m.SavedBy == savedBy
}

// persist writes s to the settings file (readable JSON; secrets stay encrypted).
func (a *App) persist(s *settings.Settings) error {
	b, err := json.MarshalIndent(struct {
		SavedBy string `json:"saved_by"`
		SavedAt string `json:"saved_at"`
		*settings.Settings
	}{savedBy, time.Now().In(timeutil.Loc).Format(time.RFC3339), s}, "", "  ")
	if err != nil {
		return err
	}
	path := a.SettingsPath()
	if err := fsutil.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", path, err)
	}
	return nil
}

// Settings returns the current settings (do not mutate).
func (a *App) Settings() *settings.Settings {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.settings
}

// SaveSettings validates, encrypts secrets, persists and activates s.
func (a *App) SaveSettings(ctx context.Context, s *settings.Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	if err := a.Cipher.ApplySecrets(s, a.Settings()); err != nil {
		return err
	}
	if err := a.persist(s); err != nil {
		return err
	}
	a.mu.Lock()
	a.settings = s
	a.mu.Unlock()
	a.Engine.InvalidateCache()
	return nil
}

// SMTPConfig returns the decrypted SMTP configuration.
func (a *App) SMTPConfig() (notify.SMTPConfig, error) {
	s := a.Settings().SMTP
	pw, err := a.Cipher.Decrypt(s.Password)
	if err != nil {
		return notify.SMTPConfig{}, err
	}
	return notify.SMTPConfig{Host: s.Host, Port: s.Port, Security: s.Security, Username: s.Username, Password: pw, From: s.From, FromName: s.FromName}, nil
}

// SendEmail sends an HTML email with the configured SMTP server.
func (a *App) SendEmail(to []string, subject, html string) error {
	cfg, err := a.SMTPConfig()
	if err != nil {
		return err
	}
	return notify.SendEmail(cfg, notify.Email{To: to, Subject: subject, HTML: html}, 3)
}

// SendTelegram sends an HTML message with the configured bot.
func (a *App) SendTelegram(html string) error {
	s := a.Settings().Telegram
	tok, err := a.Cipher.Decrypt(s.BotToken)
	if err != nil {
		return err
	}
	return notify.SendTelegram(notify.TelegramConfig{BotToken: tok, ChatIDs: s.ChatIDs, Proxy: s.Proxy}, html)
}

// SendTelegramPhotos sends images with the configured bot to chatIDs (empty =
// the alert chats).
func (a *App) SendTelegramPhotos(chatIDs []string, photos [][]byte, caption string) error {
	s := a.Settings().Telegram
	tok, err := a.Cipher.Decrypt(s.BotToken)
	if err != nil {
		return err
	}
	if len(chatIDs) == 0 {
		chatIDs = s.ChatIDs
	}
	return notify.SendTelegramPhotos(notify.TelegramConfig{BotToken: tok, ChatIDs: chatIDs, Proxy: s.Proxy}, photos, caption)
}

// SendTelegramText sends an HTML message with the configured bot to chatIDs
// (empty = the alert chats); long messages are split on line boundaries.
func (a *App) SendTelegramText(chatIDs []string, html string) error {
	s := a.Settings().Telegram
	tok, err := a.Cipher.Decrypt(s.BotToken)
	if err != nil {
		return err
	}
	if len(chatIDs) == 0 {
		chatIDs = s.ChatIDs
	}
	return notify.SendTelegram(notify.TelegramConfig{BotToken: tok, ChatIDs: chatIDs, Proxy: s.Proxy}, html)
}

// Run starts all background loops and blocks until ctx ends.
func (a *App) Run(ctx context.Context) {
	var wg sync.WaitGroup
	run := func(name string, f func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					a.Log.Error("component panicked", "component", name, "panic", r)
				}
			}()
			f(ctx)
		}()
	}
	run("collector", func(ctx context.Context) {
		if err := a.Collector.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			a.Log.Error("collector stopped", "err", err)
		}
	})
	run("alerts", a.Alerts.Run)
	run("reports", a.Reports.Run)
	run("balances", a.Balances.Run)
	run("cleanup", a.cleanupLoop)
	wg.Wait()
}

func (a *App) cleanupLoop(ctx context.Context) {
	t := time.NewTimer(2 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		r := a.Settings().Retention
		now := time.Now().Unix()
		n, err := a.Store.Cleanup(ctx, store.Retention{
			MinuteBefore: now - int64(r.MinuteDays)*86400,
			HourBefore:   timeutil.FloorHour(now - int64(r.HourDays)*86400),
			ErrorBefore:  timeutil.FloorHour(now - int64(r.ErrorDays)*86400),
			LogsBefore:   now - 90*86400,
		})
		if err != nil {
			a.Log.Warn("cleanup failed", "err", err)
		} else if n > 0 {
			a.Log.Info("cleanup", "rows", n)
		}
		t.Reset(time.Hour)
	}
}

// Close releases resources.
func (a *App) Close() {
	if a.Source != nil {
		a.Source.Close()
	}
	a.Store.Close()
	if a.unlock != nil {
		a.unlock()
	}
}
