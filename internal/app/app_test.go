package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/grok345/new-api-logs-checker/internal/config"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func testCfg(t *testing.T, dataDir, confDir string) config.Config {
	t.Helper()
	return config.Config{SourceDSN: "ro:pw@tcp(127.0.0.1:1)/new-api", DataDir: dataDir, ConfigDir: confDir}
}

func open(t *testing.T, cfg config.Config) *App {
	t.Helper()
	a, err := New(context.Background(), cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, _ := json.Marshal(v)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func readSettingsFile(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// First start with the seeds in the config directory (the documented setup:
// SETTINGS_SEED=/config/settings.json), then restarts and a restore.
func TestSettingsFileLifecycle(t *testing.T) {
	data, conf := t.TempDir(), t.TempDir()
	seed := filepath.Join(conf, "settings.json")
	writeJSON(t, seed, map[string]any{"telegram": map[string]any{"bot_token": "123:abc", "chat_ids": []string{"-100"}}})
	rules := filepath.Join(conf, "vendor-rules.json")
	writeJSON(t, rules, []settings.VendorRule{{Vendor: "acme", Type: "name_contains", Keywords: []string{"acme"}}})
	cfg := testCfg(t, data, conf)
	cfg.SettingsSeed, cfg.VendorRulesSeed = seed, rules

	a := open(t, cfg)
	if got := a.Settings(); len(got.Vendors) != 1 || got.Telegram.ChatIDs[0] != "-100" {
		t.Fatalf("seeds not imported: %+v", got)
	}
	m := readSettingsFile(t, seed)
	if m["saved_by"] != savedBy || !strings.HasPrefix(m["telegram"].(map[string]any)["bot_token"].(string), "enc:v1:") {
		t.Fatalf("settings file: %v", m)
	}
	if b, err := os.ReadFile(seed + ".bak"); err != nil || !strings.Contains(string(b), "123:abc") {
		t.Fatalf("seed backup: %s %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(conf, "secret.key")); err != nil {
		t.Fatal("secret.key not in the config directory")
	}
	// a save goes to the file
	s := a.Settings().Clone()
	s.Vendors = append(s.Vendors, settings.VendorRule{Vendor: "beta", Type: "name_contains", Keywords: []string{"beta"}})
	if err := a.SaveSettings(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.Store.GetState(context.Background(), kSettings); ok {
		t.Fatal("settings must not be stored in the database")
	}
	a.Close()

	// restart: the file wins, the seeds are not imported again
	writeJSON(t, rules, []settings.VendorRule{{Vendor: "other", Type: "name_contains", Keywords: []string{"x"}}})
	a = open(t, cfg)
	if v := a.Settings().Vendors; len(v) != 2 || v[1].Vendor != "beta" {
		t.Fatalf("restart: %+v", v)
	}
	a.Close()

	// restore: only the config directory survives (new data directory)
	a = open(t, testCfg(t, t.TempDir(), conf))
	defer a.Close()
	if v := a.Settings().Vendors; len(v) != 2 {
		t.Fatalf("restore: %+v", v)
	}
	if tok, err := a.Cipher.Decrypt(a.Settings().Telegram.BotToken); err != nil || tok != "123:abc" {
		t.Fatalf("secret after restore: %q %v", tok, err)
	}
}

// Upgrade from before v1.4: settings and secret.key move out of the data directory.
func TestSettingsMovedFromDatabase(t *testing.T) {
	data, conf := t.TempDir(), t.TempDir()
	key := strings.Repeat("ab", 32)
	if err := os.WriteFile(filepath.Join(data, "secret.key"), []byte(key+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, _ := settings.NewCipher(key)
	old := settings.Default()
	old.Vendors = []settings.VendorRule{{Vendor: "legacy", Type: "name_contains", Keywords: []string{"leg"}}}
	old.SMTP.Password, _ = c.Encrypt("smtp-pw")
	st, err := store.Open(filepath.Join(data, "checker.db"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(old)
	if err := st.SetState(context.Background(), kSettings, string(b)); err != nil {
		t.Fatal(err)
	}
	st.Close()
	// an old seed in the config directory must not win over the live settings
	writeJSON(t, filepath.Join(conf, "settings.json"), map[string]any{"vendors": []any{}})

	a := open(t, testCfg(t, data, conf))
	defer a.Close()
	if v := a.Settings().Vendors; len(v) != 1 || v[0].Vendor != "legacy" {
		t.Fatalf("migrated settings: %+v", v)
	}
	if pw, err := a.Cipher.Decrypt(a.Settings().SMTP.Password); err != nil || pw != "smtp-pw" {
		t.Fatalf("secret: %q %v", pw, err)
	}
	if m := readSettingsFile(t, filepath.Join(conf, "settings.json")); m["saved_by"] != savedBy {
		t.Fatalf("settings file: %v", m)
	}
	if _, err := os.Stat(filepath.Join(conf, "settings.json.bak")); err != nil {
		t.Fatal("old seed not kept")
	}
	if k, _ := os.ReadFile(filepath.Join(conf, "secret.key")); strings.TrimSpace(string(k)) != key {
		t.Fatal("secret.key not copied to the config directory")
	}
	if _, ok, _ := a.Store.GetState(context.Background(), kSettings); ok {
		t.Fatal("database copy not removed")
	}
}

func TestReadOnlyConfigDir(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	conf := t.TempDir()
	if err := os.Chmod(conf, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(conf, 0o700)
	_, err := New(context.Background(), testCfg(t, t.TempDir(), conf), quiet)
	if err == nil || !strings.Contains(err.Error(), ":ro") {
		t.Fatalf("want a read-only error, got %v", err)
	}
}
