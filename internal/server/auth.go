package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/grok345/new-api-logs-checker/internal/config"
	"github.com/grok345/new-api-logs-checker/internal/fsutil"
	"github.com/grok345/new-api-logs-checker/internal/store"
)

// AuthFile keeps the access path and the password hash in the configuration
// directory, so a restored configuration keeps both. The session key stays in
// the local database (losing it only means logging in again).
const AuthFile = "auth.json"

const (
	kBasePath   = "base_path"     // before v1.4 (moved to auth.json)
	kPwHash     = "admin_pw_hash" // before v1.4 (moved to auth.json)
	kSessionKey = "session_key"

	cookieName     = "nac_session"
	sessionTTL     = 7 * 24 * time.Hour
	maxFailures    = 5
	lockoutPeriod  = 15 * time.Minute
	failureWindow  = 15 * time.Minute
	minPasswordLen = 8
)

type authFile struct {
	BasePath     string `json:"base_path"`
	PasswordHash string `json:"password_hash"` // bcrypt
}

// Auth holds login state.
type Auth struct {
	st      *store.Store
	file    string // auth.json
	saved   authFile
	base    string
	key     []byte
	mu      sync.RWMutex
	pwHash  string
	limiter *limiter
	trusted []*net.IPNet
}

// Bootstrap describes credentials generated on first start.
type Bootstrap struct {
	BasePath          string
	GeneratedPassword string // empty unless generated now
}

// NewAuth loads or creates the base path, password hash and session key.
func NewAuth(ctx context.Context, st *store.Store, cfg config.Config) (*Auth, Bootstrap, error) {
	var boot Bootstrap
	a := &Auth{st: st, limiter: newLimiter(), trusted: cfg.TrustedProxies, file: filepath.Join(cfg.ConfDir(), AuthFile)}

	// auth.json; before v1.4 both values lived in the local database
	raw, err := os.ReadFile(a.file)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &a.saved); err != nil {
			return nil, boot, fmt.Errorf("%s 格式错误: %w", a.file, err)
		}
	case errors.Is(err, fs.ErrNotExist):
		if a.saved.BasePath, _, err = st.GetState(ctx, kBasePath); err != nil {
			return nil, boot, err
		}
		if a.saved.PasswordHash, _, err = st.GetState(ctx, kPwHash); err != nil {
			return nil, boot, err
		}
	default:
		return nil, boot, fmt.Errorf("读取 %s 失败: %w", a.file, err)
	}

	// base path: env > saved > generated
	base := cfg.BasePath
	if base == "" {
		base = a.saved.BasePath
	}
	if base == "" {
		base = "/c-" + randString(12) + "/"
	}
	a.saved.BasePath = base
	a.base, boot.BasePath = base, base

	// session key
	v, ok, err := st.GetState(ctx, kSessionKey)
	if err != nil {
		return nil, boot, err
	}
	if !ok || len(v) < 64 {
		b := make([]byte, 32)
		if _, err := rand.Read(b); err != nil {
			return nil, boot, err
		}
		v = hex.EncodeToString(b)
		if err := st.SetState(ctx, kSessionKey, v); err != nil {
			return nil, boot, err
		}
	}
	a.key, _ = hex.DecodeString(v)

	// password: env > saved > generated
	stored := a.saved.PasswordHash
	switch {
	case cfg.AdminPassword != "":
		if len(cfg.AdminPassword) < minPasswordLen {
			return nil, boot, fmt.Errorf("ADMIN_PASSWORD 至少 %d 个字符", minPasswordLen)
		}
		if stored == "" || bcrypt.CompareHashAndPassword([]byte(stored), []byte(cfg.AdminPassword)) != nil {
			if err := a.setPassword(ctx, cfg.AdminPassword); err != nil {
				return nil, boot, err
			}
		} else {
			a.pwHash = stored
		}
	case stored != "":
		a.pwHash = stored
	default:
		pw := randString(16)
		if err := a.setPassword(ctx, pw); err != nil {
			return nil, boot, err
		}
		boot.GeneratedPassword = pw
	}
	if err := a.save(); err != nil {
		return nil, boot, err
	}
	if err := st.DeleteState(ctx, kBasePath, kPwHash); err != nil { // moved to auth.json
		return nil, boot, err
	}
	return a, boot, nil
}

// save writes auth.json (only when it changed).
func (a *Auth) save() error {
	a.mu.RLock()
	f := authFile{BasePath: a.saved.BasePath, PasswordHash: a.pwHash}
	a.mu.RUnlock()
	b, _ := json.MarshalIndent(f, "", "  ")
	b = append(b, '\n')
	if old, err := os.ReadFile(a.file); err == nil && string(old) == string(b) {
		return nil
	}
	if err := fsutil.WriteFile(a.file, b, 0o600); err != nil {
		return fmt.Errorf("写入 %s 失败: %w", a.file, err)
	}
	return nil
}

// BasePath returns the secret URL prefix ("/c-xxx/").
func (a *Auth) BasePath() string { return a.base }

func (a *Auth) setPassword(_ context.Context, pw string) error {
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	a.mu.Lock()
	old := a.pwHash
	a.pwHash = string(h)
	a.mu.Unlock()
	if err := a.save(); err != nil {
		a.mu.Lock()
		a.pwHash = old
		a.mu.Unlock()
		return err
	}
	return nil
}

// ChangePassword verifies old and stores new (all sessions are invalidated).
func (a *Auth) ChangePassword(ctx context.Context, old, new string) error {
	if !a.check(old) {
		return fmt.Errorf("原密码错误")
	}
	if len(new) < minPasswordLen {
		return fmt.Errorf("新密码至少 %d 个字符", minPasswordLen)
	}
	return a.setPassword(ctx, new)
}

func (a *Auth) check(pw string) bool {
	a.mu.RLock()
	h := a.pwHash
	a.mu.RUnlock()
	return bcrypt.CompareHashAndPassword([]byte(h), []byte(pw)) == nil
}

// sign binds a session to the current password hash: changing the password
// invalidates every existing session.
func (a *Auth) sign(exp int64) string {
	a.mu.RLock()
	h := a.pwHash
	a.mu.RUnlock()
	m := hmac.New(sha256.New, a.key)
	fmt.Fprintf(m, "%d|%s", exp, h)
	return hex.EncodeToString(m.Sum(nil))
}

func (a *Auth) newSession() string {
	exp := time.Now().Add(sessionTTL).Unix()
	return strconv.FormatInt(exp, 10) + "." + a.sign(exp)
}

func (a *Auth) valid(token string) bool {
	expS, sig, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expS, 10, 64)
	if err != nil || time.Now().Unix() > exp {
		return false
	}
	return hmac.Equal([]byte(sig), []byte(a.sign(exp)))
}

func (a *Auth) authenticated(r *http.Request) bool {
	c, err := r.Cookie(cookieName)
	return err == nil && a.valid(c.Value)
}

func (a *Auth) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: value, Path: a.base, MaxAge: maxAge,
		HttpOnly: true, Secure: isHTTPS(r, a.trusted), SameSite: http.SameSiteStrictMode,
	})
}

// clientIP returns the real client address, trusting X-Real-IP /
// X-Forwarded-For only from trusted proxies.
func clientIP(r *http.Request, trusted []*net.IPNet) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil || !inNets(ip, trusted) {
		return host
	}
	if v := strings.TrimSpace(r.Header.Get("X-Real-IP")); v != "" && net.ParseIP(v) != nil {
		return v
	}
	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		parts := strings.Split(v, ",")
		if p := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(p) != nil {
			return p
		}
	}
	return host
}

func isHTTPS(r *http.Request, trusted []*net.IPNet) bool {
	if r.TLS != nil {
		return true
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && inNets(ip, trusted) {
		return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	}
	return false
}

func inNets(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// ---------- brute-force protection ----------

type limiter struct {
	mu sync.Mutex
	m  map[string]*attempts
}

type attempts struct {
	n         int
	first     time.Time
	lockUntil time.Time
}

func newLimiter() *limiter { return &limiter{m: map[string]*attempts{}} }

// locked reports remaining lockout for ip.
func (l *limiter) locked(ip string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if a := l.m[ip]; a != nil && time.Now().Before(a.lockUntil) {
		return time.Until(a.lockUntil)
	}
	return 0
}

func (l *limiter) fail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if len(l.m) > 10000 {
		l.m = map[string]*attempts{}
	}
	a := l.m[ip]
	if a == nil || now.Sub(a.first) > failureWindow {
		a = &attempts{first: now}
		l.m[ip] = a
	}
	a.n++
	if a.n >= maxFailures {
		a.lockUntil = now.Add(lockoutPeriod)
		a.n = 0
		a.first = now
	}
}

func (l *limiter) success(ip string) {
	l.mu.Lock()
	delete(l.m, ip)
	l.mu.Unlock()
}

const alphabet = "abcdefghijkmnpqrstuvwxyz23456789"

func randString(n int) string {
	b := make([]byte, n)
	max := big.NewInt(int64(len(alphabet)))
	for i := range b {
		v, err := rand.Int(rand.Reader, max)
		if err != nil {
			panic(err)
		}
		b[i] = alphabet[v.Int64()]
	}
	return string(b)
}
