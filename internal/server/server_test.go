package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/grok345/new-api-logs-checker/internal/app"
	"github.com/grok345/new-api-logs-checker/internal/config"
	"github.com/grok345/new-api-logs-checker/internal/store"
)

func newTestServer(t *testing.T) (*Server, *Auth) {
	t.Helper()
	nets, _ := config.ParseCIDRs(config.DefaultTrustedProxies)
	cfg := config.Config{
		SourceDSN: "ro:pw@tcp(127.0.0.1:1)/new-api", DataDir: t.TempDir(), SecretKey: "test-secret",
		AdminPassword: "correct-horse", BasePath: "/c-test/", TrustedProxies: nets,
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	a, err := app.New(context.Background(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	auth, boot, err := NewAuth(context.Background(), a.Store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if boot.BasePath != "/c-test/" || boot.GeneratedPassword != "" {
		t.Fatalf("%+v", boot)
	}
	return New(a, auth), auth
}

func do(s http.Handler, method, path, body string, cookie *http.Cookie, csrf bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.RemoteAddr = "203.0.113.9:5555"
	if csrf {
		req.Header.Set("X-Requested-With", "new-api-logs-checker")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestBasePathAndAuth(t *testing.T) {
	s, _ := newTestServer(t)
	if rec := do(s, "GET", "/", "", nil, false); rec.Code != 404 {
		t.Fatalf("root should be 404, got %d", rec.Code)
	}
	if rec := do(s, "GET", "/api/tree", "", nil, false); rec.Code != 404 {
		t.Fatalf("api outside base should be 404, got %d", rec.Code)
	}
	if rec := do(s, "GET", "/c-test", "", nil, false); rec.Code != 302 {
		t.Fatalf("redirect expected, got %d", rec.Code)
	}
	if rec := do(s, "GET", "/c-test/", "", nil, false); rec.Code != 200 {
		t.Fatalf("index expected, got %d", rec.Code)
	}
	if rec := do(s, "GET", "/c-test/api/tree", "", nil, false); rec.Code != 401 {
		t.Fatalf("unauthenticated tree should be 401, got %d", rec.Code)
	}
	// CSRF header required
	if rec := do(s, "POST", "/c-test/api/login", `{"password":"correct-horse"}`, nil, false); rec.Code != 403 {
		t.Fatalf("csrf should be 403, got %d", rec.Code)
	}
	if rec := do(s, "POST", "/c-test/api/login", `{"password":"wrong"}`, nil, true); rec.Code != 401 {
		t.Fatalf("wrong password should be 401, got %d", rec.Code)
	}
	rec := do(s, "POST", "/c-test/api/login", `{"password":"correct-horse"}`, nil, true)
	if rec.Code != 200 {
		t.Fatalf("login failed %d %s", rec.Code, rec.Body)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieName {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly || cookie.Path != "/c-test/" || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie %+v", cookie)
	}
	rec = do(s, "GET", "/c-test/api/tree?range=1h", "", cookie, false)
	if rec.Code != 200 {
		t.Fatalf("tree %d %s", rec.Code, rec.Body)
	}
	var tr map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &tr); err != nil || tr["tree"] == nil {
		t.Fatalf("tree body %s", rec.Body)
	}
	rec = do(s, "GET", "/c-test/api/settings", "", cookie, false)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"small_tok_threshold":800`) {
		t.Fatalf("settings %d %s", rec.Code, rec.Body)
	}
	// save settings round trip with masked secret
	var gs struct {
		Settings map[string]any `json:"settings"`
	}
	json.Unmarshal(rec.Body.Bytes(), &gs)
	gs.Settings["smtp"].(map[string]any)["password"] = "smtp-secret"
	b, _ := json.Marshal(gs.Settings)
	rec = do(s, "PUT", "/c-test/api/settings", string(b), cookie, true)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "smtp-secret") {
		t.Fatalf("save %d %s", rec.Code, rec.Body)
	}
	stored := s.app.Settings().SMTP.Password
	if !strings.HasPrefix(stored, "enc:v1:") {
		t.Fatalf("secret not encrypted: %q", stored)
	}
	if cfg, _ := s.app.SMTPConfig(); cfg.Password != "smtp-secret" {
		t.Fatal("decrypt failed")
	}
	// password change invalidates old session
	rec = do(s, "POST", "/c-test/api/settings/password", `{"old":"correct-horse","new":"new-password-1"}`, cookie, true)
	if rec.Code != 200 {
		t.Fatalf("pw change %d %s", rec.Code, rec.Body)
	}
	if rec := do(s, "GET", "/c-test/api/tree", "", cookie, false); rec.Code != 401 {
		t.Fatalf("old session should be invalid, got %d", rec.Code)
	}
}

func TestLoginLockout(t *testing.T) {
	s, _ := newTestServer(t)
	for i := 0; i < maxFailures; i++ {
		do(s, "POST", "/c-test/api/login", `{"password":"nope"}`, nil, true)
	}
	if rec := do(s, "POST", "/c-test/api/login", `{"password":"correct-horse"}`, nil, true); rec.Code != 429 {
		t.Fatalf("expected lockout, got %d", rec.Code)
	}
}

func TestClientIP(t *testing.T) {
	nets, _ := config.ParseCIDRs(config.DefaultTrustedProxies)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.1:1234"
	r.Header.Set("X-Real-IP", "198.51.100.7")
	if ip := clientIP(r, nets); ip != "198.51.100.7" {
		t.Fatal(ip)
	}
	r.RemoteAddr = "203.0.113.1:1234"
	if ip := clientIP(r, nets); ip != "203.0.113.1" {
		t.Fatal("untrusted proxy header must be ignored", ip)
	}
}

// auth.json: moved from the database, kept across a restore, updated by a
// password change.
func TestAuthFile(t *testing.T) {
	ctx := context.Background()
	conf := t.TempDir()
	cfg := config.Config{DataDir: t.TempDir(), ConfigDir: conf}
	st, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	h, _ := bcrypt.GenerateFromPassword([]byte("old-password"), bcrypt.MinCost)
	_ = st.SetState(ctx, kBasePath, "/c-old/")
	_ = st.SetState(ctx, kPwHash, string(h))

	a, boot, err := NewAuth(ctx, st, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if boot.BasePath != "/c-old/" || boot.GeneratedPassword != "" || !a.check("old-password") {
		t.Fatalf("migration: %+v", boot)
	}
	if _, ok, _ := st.GetState(ctx, kPwHash); ok {
		t.Fatal("database copy not removed")
	}
	if err := a.ChangePassword(ctx, "old-password", "new-password"); err != nil {
		t.Fatal(err)
	}

	// restore: fresh database, same config directory
	st2, err := store.Open(filepath.Join(t.TempDir(), "b.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	b, boot, err := NewAuth(ctx, st2, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if boot.BasePath != "/c-old/" || boot.GeneratedPassword != "" || !b.check("new-password") {
		t.Fatalf("restore: %+v", boot)
	}
	var f authFile
	raw, _ := os.ReadFile(filepath.Join(conf, AuthFile))
	if json.Unmarshal(raw, &f) != nil || f.BasePath != "/c-old/" || !strings.HasPrefix(f.PasswordHash, "$2") {
		t.Fatalf("auth.json: %s", raw)
	}
}
