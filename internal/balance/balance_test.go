package balance

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/settings"
)

// fakeVendor emulates a new-api site and the other providers' balance APIs.
func fakeVendor(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/api/user/self":
			if auth != "Bearer at-good" || r.Header.Get("New-Api-User") != "42" {
				write(map[string]any{"success": false, "message": "无权进行此操作，access token 无效"})
				return
			}
			write(map[string]any{"success": true, "data": map[string]any{"quota": 12_500_000, "used_quota": 2_500_000}})
		case "/v1/dashboard/billing/subscription":
			switch auth {
			case "Bearer sk-limited":
				write(map[string]any{"hard_limit_usd": 30.0})
			case "Bearer sk-unlimited":
				write(map[string]any{"hard_limit_usd": 100000000.0})
			default:
				w.WriteHeader(401)
				write(map[string]any{"error": map[string]any{"message": "invalid token " + strings.TrimPrefix(auth, "Bearer ")}})
			}
		case "/v1/dashboard/billing/usage":
			write(map[string]any{"total_usage": 1250.0}) // $12.50
		case "/user/balance": // deepseek
			write(map[string]any{"is_available": true, "balance_infos": []any{map[string]any{"currency": "CNY", "total_balance": "88.80"}}})
		case "/v1/user/info": // siliconflow
			write(map[string]any{"code": 20000, "data": map[string]any{"totalBalance": "7.5"}})
		case "/v1/users/me/balance": // moonshot
			write(map[string]any{"code": 0, "data": map[string]any{"available_balance": 49.58}})
		case "/api/v1/credits": // openrouter
			write(map[string]any{"data": map[string]any{"total_credits": 100.0, "total_usage": 37.5}})
		case "/api/v1/key":
			write(map[string]any{"data": map[string]any{"limit_remaining": nil, "usage": 37.5}})
		case "/v1/usage": // sub2api, response shapes as in its gateway_handler.go
			usage := map[string]any{"total": map[string]any{"cost": 4.0, "actual_cost": 3.2}}
			switch auth {
			case "Bearer sk-wallet", "Bearer sk-wallet2": // same user: same wallet
				write(map[string]any{"mode": "unrestricted", "isValid": true, "planName": "钱包余额", "remaining": 66.6, "unit": "USD", "balance": 66.6, "usage": usage})
			case "Bearer sk-quota":
				write(map[string]any{"mode": "quota_limited", "isValid": true, "status": "active", "remaining": 7.5, "unit": "USD",
					"quota": map[string]any{"limit": 10.0, "used": 2.5, "remaining": 7.5, "unit": "USD"}, "usage": usage})
			case "Bearer sk-rate":
				write(map[string]any{"mode": "quota_limited", "isValid": true, "status": "active",
					"rate_limits": []any{map[string]any{"window": "1d", "limit": 5.0, "used": 1.0, "remaining": 4.0}}, "usage": usage})
			case "Bearer sk-sub", "Bearer sk-sub2":
				write(map[string]any{"mode": "unrestricted", "isValid": true, "planName": "Pro", "unit": "USD", "remaining": 12.0,
					"subscription": map[string]any{"daily_usage_usd": 8.0, "daily_limit_usd": 20.0}, "usage": usage})
			case "Bearer sk-disabled":
				write(map[string]any{"mode": "quota_limited", "isValid": false, "status": "disabled"})
			default:
				w.WriteHeader(401)
				write(map[string]any{"error": map[string]any{"type": "authentication_error", "message": "Invalid API key"}})
			}
		default:
			w.WriteHeader(404)
		}
	}))
}

func checker(s *settings.Settings, onLow func(string, bool, string)) *Checker {
	return New(Deps{
		Settings: func() *settings.Settings { return s },
		Decrypt:  func(v string) (string, error) { return v, nil },
		OnLow:    onLow,
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now:      func() time.Time { return time.Unix(1_800_000_000, 0) },
	})
}

func TestNewAPIBalances(t *testing.T) {
	srv := fakeVendor(t)
	defer srv.Close()
	s := settings.Default()
	s.VendorAccounts = []settings.VendorAccount{
		{ID: "a", Vendor: "relay", BalanceType: "newapi", BaseURL: srv.URL + "/v1", UserID: "42", AccessToken: "at-good", QuotaPerUnit: 500000,
			Keys: []settings.VendorKey{{ID: "k1", Key: "sk-limited"}, {ID: "k2", Key: "sk-unlimited"}, {ID: "k3", Key: "sk-bad"}}},
		{ID: "b", Vendor: "keys-only", BalanceType: "newapi", BaseURL: srv.URL,
			Keys: []settings.VendorKey{{ID: "k1", Key: "sk-limited"}, {ID: "k2", Key: "sk-limited"}}},
		{ID: "c", Vendor: "bad-token", BalanceType: "newapi", BaseURL: srv.URL, UserID: "42", AccessToken: "at-wrong"},
	}
	rs := checker(s, nil).Refresh(context.Background(), "")
	if len(rs) != 3 {
		t.Fatalf("results %d", len(rs))
	}
	a := rs[0]
	if a.Balance == nil || *a.Balance != 25 || *a.Used != 5 || a.Source != "account" || a.Error != "" {
		t.Fatalf("account balance: %+v", a)
	}
	if len(a.Keys) != 3 || *a.Keys[0].Balance != 17.5 || !a.Keys[1].Unlimited || !strings.Contains(a.Keys[2].Error, "HTTP 401") {
		t.Fatalf("keys: %+v", a.Keys)
	}
	if strings.Contains(a.Keys[2].Error, "sk-bad") {
		t.Fatal("key leaked into the error text")
	}
	// two keys reporting the same numbers share one balance
	if b := rs[1]; b.Balance == nil || *b.Balance != 17.5 || b.Source != "keys" {
		t.Fatalf("keys-only: %+v", b)
	}
	if c := rs[2]; c.Balance != nil || !strings.Contains(c.Error, "access token 无效") {
		t.Fatalf("bad token: %+v", c)
	}
}

func TestSub2APIBalances(t *testing.T) {
	srv := fakeVendor(t)
	defer srv.Close()
	keys := func(ks ...string) []settings.VendorKey {
		out := make([]settings.VendorKey, len(ks))
		for i, k := range ks {
			out[i] = settings.VendorKey{ID: k, Key: k}
		}
		return out
	}
	s := settings.Default()
	s.VendorAccounts = []settings.VendorAccount{
		// the wallet balance wins over key quotas; two keys of the same wallet count once
		{ID: "w", Vendor: "wallet", BalanceType: "sub2api", BaseURL: srv.URL + "/v1", LowBalance: 100,
			Keys: keys("sk-wallet", "sk-wallet2", "sk-quota", "sk-rate", "sk-disabled", "sk-bad")},
		// no wallet balance: sum of the key quotas and subscription windows (one per plan)
		{ID: "q", Vendor: "quota", BalanceType: "sub2api", BaseURL: srv.URL, Keys: keys("sk-quota", "sk-sub", "sk-sub2")},
		{ID: "r", Vendor: "rate-only", BalanceType: "sub2api", BaseURL: srv.URL, Keys: keys("sk-rate")},
		{ID: "x", Vendor: "bad", BalanceType: "sub2api", BaseURL: srv.URL, Keys: keys("sk-bad")},
		{ID: "n", Vendor: "nokey", BalanceType: "sub2api", BaseURL: srv.URL},
	}
	rs := checker(s, nil).Refresh(context.Background(), "")
	w := rs[0]
	if w.Balance == nil || *w.Balance != 66.6 || w.Source != "account" || w.Error != "" || !w.Low {
		t.Fatalf("wallet: %+v", w)
	}
	k := w.Keys
	if !k[0].Unlimited || *k[0].Used != 3.2 || k[0].Plan != "钱包余额" {
		t.Fatalf("wallet key: %+v", k[0])
	}
	if *k[2].Balance != 7.5 || *k[2].Used != 2.5 || k[2].Plan != "Key 额度" {
		t.Fatalf("quota key: %+v", k[2])
	}
	if !k[3].Unlimited || k[3].Balance != nil {
		t.Fatalf("rate-limit key: %+v", k[3])
	}
	if k[4].Error != "Key 不可用（disabled）" || !strings.Contains(k[5].Error, "HTTP 401: Invalid API key") {
		t.Fatalf("bad keys: %+v %+v", k[4], k[5])
	}
	if q := rs[1]; q.Balance == nil || *q.Balance != 19.5 || q.Source != "keys" || q.Keys[1].Plan != "订阅 Pro" || *q.Keys[2].Balance != 12 {
		t.Fatalf("quota + subscription: %+v", q)
	}
	if r := rs[2]; r.Balance != nil || !strings.Contains(r.Error, "速率限制") {
		t.Fatalf("rate only: %+v", r)
	}
	if x := rs[3]; x.Balance != nil || !strings.Contains(x.Error, "HTTP 401") {
		t.Fatalf("bad: %+v", x)
	}
	if n := rs[4]; n.Balance != nil || !strings.Contains(n.Error, "API Key") {
		t.Fatalf("no key: %+v", n)
	}
	// Base URL is required
	bad := settings.Default()
	bad.VendorAccounts = []settings.VendorAccount{{ID: "a", Vendor: "v", BalanceType: "sub2api"}}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "Base URL") {
		t.Fatalf("validate: %v", err)
	}
}

func TestOtherProvidersAndLowAlert(t *testing.T) {
	srv := fakeVendor(t)
	defer srv.Close()
	s := settings.Default()
	s.VendorAccounts = []settings.VendorAccount{
		{ID: "ds", Vendor: "deepseek", BalanceType: "deepseek", BaseURL: srv.URL + "/v1", Keys: []settings.VendorKey{{ID: "k", Key: "sk-x"}}, LowBalance: 100},
		{ID: "sf", Vendor: "silicon", BalanceType: "siliconflow", BaseURL: srv.URL, Keys: []settings.VendorKey{{ID: "k", Key: "sk-x"}}},
		{ID: "ms", Vendor: "moonshot", BalanceType: "moonshot", BaseURL: srv.URL, Keys: []settings.VendorKey{{ID: "k", Key: "sk-x"}}},
		{ID: "or", Vendor: "openrouter", BalanceType: "openrouter", BaseURL: srv.URL + "/api/v1", Keys: []settings.VendorKey{{ID: "k", Key: "sk-x"}}},
		{ID: "no", Vendor: "plain", BalanceType: "none", BaseURL: srv.URL},
		{ID: "nk", Vendor: "nokey", BalanceType: "deepseek"},
	}
	var alerts []string
	c := checker(s, func(v string, low bool, d string) {
		if low {
			alerts = append(alerts, v+" low "+d)
		} else {
			alerts = append(alerts, v+" ok")
		}
	})
	rs := c.Refresh(context.Background(), "")
	got := map[string]Result{}
	for _, r := range rs {
		got[r.AccountID] = r
	}
	if r := got["ds"]; r.Balance == nil || *r.Balance != 88.8 || r.Currency != "CNY" || !r.Low {
		t.Fatalf("deepseek: %+v", r)
	}
	if r := got["sf"]; r.Balance == nil || *r.Balance != 7.5 || r.Currency != "CNY" {
		t.Fatalf("siliconflow: %+v", r)
	}
	if r := got["ms"]; r.Balance == nil || *r.Balance != 49.58 {
		t.Fatalf("moonshot: %+v", r)
	}
	if r := got["or"]; r.Balance == nil || *r.Balance != 62.5 || r.Currency != "USD" || len(r.Keys) != 1 || !r.Keys[0].Unlimited {
		t.Fatalf("openrouter: %+v", r)
	}
	if r := got["no"]; r.Balance != nil || r.Error != "" {
		t.Fatalf("none: %+v", r)
	}
	if r := got["nk"]; !strings.Contains(r.Error, "API Key") {
		t.Fatalf("no key: %+v", r)
	}
	if len(alerts) != 1 || !strings.HasPrefix(alerts[0], "deepseek low 余额 ¥88.80") {
		t.Fatalf("alerts %v", alerts)
	}
	// still low: no repeat; recovered: one notice
	c.Refresh(context.Background(), "ds")
	s.VendorAccounts[0].LowBalance = 50
	c.Refresh(context.Background(), "ds")
	if len(alerts) != 2 || alerts[1] != "deepseek ok" {
		t.Fatalf("alerts %v", alerts)
	}
	// deleted accounts disappear
	s.VendorAccounts = s.VendorAccounts[:1]
	if rs := c.Refresh(context.Background(), ""); len(rs) != 1 {
		t.Fatalf("after delete: %d", len(rs))
	}
}

func TestFormat(t *testing.T) {
	if Format(12.345, "USD") != "$12.35" || Format(1234.5, "CNY") != "¥1234" {
		t.Fatal(Format(12.345, "USD"), Format(1234.5, "CNY"))
	}
}

func TestResultsFollowSettings(t *testing.T) {
	srv := fakeVendor(t)
	defer srv.Close()
	s := settings.Default()
	s.VendorAccounts = []settings.VendorAccount{{ID: "a", Vendor: "relay", BalanceType: "newapi", BaseURL: srv.URL,
		Keys: []settings.VendorKey{{ID: "k1", Name: "main", Key: "sk-limited", Channels: []int64{12}}, {ID: "k2", Key: "sk-unlimited"}}}}
	c := checker(s, nil)
	c.Refresh(context.Background(), "")
	// rename, relink and delete keys without querying again
	s.VendorAccounts[0].Vendor = "relay2"
	s.VendorAccounts[0].Keys = []settings.VendorKey{{ID: "k1", Name: "renamed", Key: "sk-limited", Channels: []int64{12, 13}}}
	rs := c.Results()
	if len(rs) != 1 || rs[0].Vendor != "relay2" || len(rs[0].Keys) != 1 {
		t.Fatalf("%+v", rs)
	}
	if k := rs[0].Keys[0]; k.Name != "renamed" || len(k.Channels) != 2 || *k.Balance != 17.5 {
		t.Fatalf("%+v", k)
	}
}
