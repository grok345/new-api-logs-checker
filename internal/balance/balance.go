// Package balance queries the remaining balance of vendor accounts (the
// upstream suppliers behind the channels) with the API keys / access tokens
// configured in the settings, and alerts when it runs low.
//
// Every request is a read-only GET against the vendor's own API; the
// production new-api database is not involved.
package balance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
)

// Interval between automatic refreshes.
const Interval = 10 * time.Minute

const stateKey = "vendor_balances"

// unlimitedAt: new-api reports unlimited tokens as 100000000.
const unlimitedAt = 1e7

// Result is the latest balance of one vendor account.
type Result struct {
	AccountID string      `json:"account_id"`
	Vendor    string      `json:"vendor"`
	Currency  string      `json:"currency"`          // "USD" | "CNY"
	Balance   *float64    `json:"balance,omitempty"` // remaining amount
	Used      *float64    `json:"used,omitempty"`
	Source    string      `json:"source,omitempty"` // "account" | "keys" (sum of distinct key balances)
	Error     string      `json:"error,omitempty"`
	Keys      []KeyResult `json:"keys,omitempty"`
	CheckedAt int64       `json:"checked_at"`
	Low       bool        `json:"low,omitempty"` // below the account's low-balance threshold
}

// KeyResult is the remaining quota of one API key (where the vendor reports it).
type KeyResult struct {
	KeyID     string   `json:"key_id"`
	Name      string   `json:"name,omitempty"`     // from the settings (current)
	Channels  []int64  `json:"channels,omitempty"` // from the settings (current)
	Balance   *float64 `json:"balance,omitempty"`
	Used      *float64 `json:"used,omitempty"`
	Unlimited bool     `json:"unlimited,omitempty"`
	Plan      string   `json:"plan,omitempty"` // what the balance means where it is not plain (sub2api)
	Error     string   `json:"error,omitempty"`
}

// Deps are the checker's collaborators.
type Deps struct {
	Settings func() *settings.Settings
	Decrypt  func(string) (string, error)
	Store    *store.Store
	// OnLow is called when an account's balance drops below its threshold
	// (low=true) or recovers.
	OnLow func(vendor string, low bool, detail string)
	Log   *slog.Logger
	Now   func() time.Time
}

// Checker refreshes balances periodically and on demand.
type Checker struct {
	d       Deps
	mu      sync.Mutex
	results map[string]Result
	refresh sync.Mutex // one refresh at a time
}

// New creates a Checker.
func New(d Deps) *Checker {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Checker{d: d, results: map[string]Result{}}
}

// Run loads the last results and refreshes every Interval.
func (c *Checker) Run(ctx context.Context) {
	c.load(ctx)
	t := time.NewTimer(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		c.Refresh(ctx, "")
		t.Reset(Interval)
	}
}

func (c *Checker) load(ctx context.Context) {
	if c.d.Store == nil {
		return
	}
	raw, ok, err := c.d.Store.GetState(ctx, stateKey)
	if err != nil || !ok {
		return
	}
	var rs []Result
	if json.Unmarshal([]byte(raw), &rs) != nil {
		return
	}
	c.mu.Lock()
	for _, r := range rs {
		c.results[r.AccountID] = r
	}
	c.mu.Unlock()
}

func (c *Checker) save(ctx context.Context) {
	if c.d.Store == nil {
		return
	}
	b, _ := json.Marshal(c.Results())
	_ = c.d.Store.SetState(ctx, stateKey, string(b))
}

// Results returns the latest results in settings order (accounts never
// checked yet are omitted).
func (c *Checker) Results() []Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []Result{}
	for _, a := range c.d.Settings().VendorAccounts {
		r, ok := c.results[a.ID]
		if !ok {
			continue
		}
		r.Vendor = a.Vendor
		// key names and channel links may have changed since the query
		keys := make([]KeyResult, 0, len(r.Keys))
		for _, kr := range r.Keys {
			for _, k := range a.Keys {
				if k.ID == kr.KeyID {
					kr.Name, kr.Channels = k.Name, k.Channels
					keys = append(keys, kr)
				}
			}
		}
		r.Keys = keys
		out = append(out, r)
	}
	return out
}

// Refresh queries one account (id) or all accounts (id == "").
func (c *Checker) Refresh(ctx context.Context, id string) []Result {
	c.refresh.Lock()
	defer c.refresh.Unlock()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, a := range c.d.Settings().VendorAccounts {
		if id != "" && a.ID != id {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			r := c.check(ctx, a)
			c.mu.Lock()
			prev, had := c.results[a.ID]
			if r.Error != "" && r.Balance == nil && had {
				r.Low = prev.Low // keep the alert state when the query failed
			}
			c.results[a.ID] = r
			c.mu.Unlock()
			// alert on crossing the threshold (not when it is merely switched off)
			if c.d.OnLow != nil && r.Low != prev.Low && r.Balance != nil && a.LowBalance > 0 {
				c.d.OnLow(a.Vendor, r.Low, fmt.Sprintf("余额 %s（提醒阈值 %s）", Format(*r.Balance, r.Currency), Format(a.LowBalance, r.Currency)))
			}
		}()
	}
	wg.Wait()
	c.prune()
	c.save(ctx)
	return c.Results()
}

// prune drops results of deleted accounts.
func (c *Checker) prune() {
	keep := map[string]bool{}
	for _, a := range c.d.Settings().VendorAccounts {
		keep[a.ID] = true
	}
	c.mu.Lock()
	for id := range c.results {
		if !keep[id] {
			delete(c.results, id)
		}
	}
	c.mu.Unlock()
}

// Format renders an amount with its currency symbol.
func Format(v float64, currency string) string {
	sym := "$"
	if currency == "CNY" {
		sym = "¥"
	}
	if math.Abs(v) >= 1000 {
		return fmt.Sprintf("%s%.0f", sym, v)
	}
	return fmt.Sprintf("%s%.2f", sym, v)
}

// ---------- queries ----------

func (c *Checker) check(ctx context.Context, a settings.VendorAccount) Result {
	r := Result{AccountID: a.ID, Vendor: a.Vendor, Currency: "USD", CheckedAt: c.d.Now().Unix()}
	if a.BalanceType == settings.BalanceNone {
		return r
	}
	client, err := httpClient(a.Proxy)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	keys := make([]string, len(a.Keys))
	for i, k := range a.Keys {
		if keys[i], err = c.d.Decrypt(k.Key); err != nil {
			r.Error = err.Error()
			return r
		}
	}
	q := querier{ctx: ctx, client: client}
	switch a.BalanceType {
	case settings.BalanceNewAPI:
		c.checkNewAPI(q, a, keys, &r)
	case settings.BalanceOpenRouter:
		c.checkOpenRouter(q, a, keys, &r)
	case settings.BalanceSub2API:
		c.checkSub2API(q, a, keys, &r)
	default: // single account-level balance queried with the first key
		if len(keys) == 0 {
			r.Error = "需要至少一个 API Key 才能查询余额"
			break
		}
		var bal float64
		var cur string
		switch a.BalanceType {
		case settings.BalanceDeepSeek:
			bal, cur, err = q.deepseek(root(a.BaseURL, "https://api.deepseek.com"), keys[0])
		case settings.BalanceSiliconFlow:
			bal, cur, err = q.siliconflow(root(a.BaseURL, "https://api.siliconflow.cn"), keys[0])
		case settings.BalanceMoonshot:
			bal, cur, err = q.moonshot(root(a.BaseURL, "https://api.moonshot.cn"), keys[0])
		}
		if err != nil {
			r.Error = err.Error()
			break
		}
		r.Balance, r.Currency, r.Source = &bal, cur, "account"
	}
	if r.Balance != nil && a.LowBalance > 0 {
		r.Low = *r.Balance < a.LowBalance
	}
	return r
}

// checkNewAPI: account balance with the access token (if set), and every
// key's remaining quota with the OpenAI-compatible billing endpoints.
func (c *Checker) checkNewAPI(q querier, a settings.VendorAccount, keys []string, r *Result) {
	base := root(a.BaseURL, "")
	var errs []string
	if a.AccessToken != "" {
		tok, err := c.d.Decrypt(a.AccessToken)
		if err == nil {
			var bal, used float64
			if bal, used, err = q.newapiUser(base, a.UserID, tok, a.QuotaPerUnit); err == nil {
				r.Balance, r.Used, r.Source = &bal, &used, "account"
			}
		}
		if err != nil {
			errs = append(errs, "账户余额："+err.Error())
		}
	}
	type pair struct{ bal, used float64 }
	seen := map[pair]bool{}
	var sum float64
	var n int
	for i, k := range a.Keys {
		kr := KeyResult{KeyID: k.ID}
		bal, used, unlimited, err := q.openaiBilling(base, keys[i])
		switch {
		case err != nil:
			kr.Error = err.Error()
		case unlimited:
			kr.Unlimited, kr.Used = true, &used
		default:
			kr.Balance, kr.Used = &bal, &used
			// keys reporting the same numbers share the account balance
			// (new-api with token stats disabled): count them once
			if p := (pair{round2(bal), round2(used)}); !seen[p] {
				seen[p] = true
				sum += bal
				n++
			}
		}
		r.Keys = append(r.Keys, kr)
	}
	if r.Balance == nil && n > 0 {
		r.Balance, r.Source = &sum, "keys"
	}
	if r.Balance == nil && a.AccessToken == "" && len(a.Keys) == 0 {
		errs = append(errs, "请填写访问令牌 + 用户 ID（账户余额），或添加 API Key（令牌余额）")
	}
	if r.Balance == nil && len(errs) == 0 && len(a.Keys) > 0 {
		errs = append(errs, "令牌都是不限额的，无法得知账户余额；请填写访问令牌 + 用户 ID")
	}
	r.Error = strings.Join(errs, "；")
}

// checkSub2API queries GET /v1/usage of a sub2api relay with every key. What
// it reports depends on the key:
//   - no quota / rate limits, wallet group: the user's wallet balance
//     ("balance"), i.e. the account balance;
//   - quota or rate limits on the key (mode "quota_limited"): the key's own
//     quota ("quota"), no wallet balance;
//   - subscription group: what is left of the plan in the current
//     daily / weekly / monthly window ("remaining").
//
// The account balance is the wallet balance when a key reports it, otherwise
// the sum of the key balances.
func (c *Checker) checkSub2API(q querier, a settings.VendorAccount, keys []string, r *Result) {
	if len(keys) == 0 {
		r.Error = "需要至少一个 API Key 才能查询余额"
		return
	}
	base := root(a.BaseURL, "")
	seenWallet := map[float64]bool{}
	seenPlan := map[string]bool{}
	var wallet, keySum float64
	var nWallet, nKeys int
	for i, k := range a.Keys {
		kr := KeyResult{KeyID: k.ID}
		u, err := q.sub2apiUsage(base, keys[i])
		switch {
		case err != nil:
			kr.Error = err.Error()
		case u.IsValid != nil && !*u.IsValid:
			kr.Error = "Key 不可用"
			if u.Status != "" {
				kr.Error += "（" + u.Status + "）"
			}
		case u.Balance != nil: // wallet: the key draws on the account balance
			kr.Unlimited, kr.Used, kr.Plan = true, u.used(), "钱包余额"
			// keys of the same user report the same wallet: count it once
			if b := round2(*u.Balance); !seenWallet[b] {
				seenWallet[b] = true
				wallet += *u.Balance
				nWallet++
			}
		case u.Quota != nil: // the key's own quota
			kr.Balance, kr.Used = &u.Quota.Remaining, &u.Quota.Used
			kr.Plan = "Key 额度"
			keySum += u.Quota.Remaining
			nKeys++
		case u.Mode == "quota_limited": // only rate limits: no total cap
			kr.Unlimited, kr.Used, kr.Plan = true, u.used(), "仅速率限制"
		case u.Remaining != nil: // subscription: left in the current window
			kr.Balance, kr.Used = u.Remaining, u.used()
			kr.Plan = strings.TrimSpace("订阅 " + u.PlanName)
			// keys of one subscription report the same numbers
			if p := u.PlanName + "|" + strconv.FormatFloat(round2(*u.Remaining), 'f', 2, 64); !seenPlan[p] {
				seenPlan[p] = true
				keySum += *u.Remaining
				nKeys++
			}
		default:
			kr.Used = u.used()
			kr.Plan = strings.TrimSpace("订阅 " + u.PlanName)
			kr.Error = "没有返回剩余额度"
		}
		r.Keys = append(r.Keys, kr)
	}
	switch {
	case nWallet > 0:
		r.Balance, r.Source = &wallet, "account"
	case nKeys > 0:
		r.Balance, r.Source = &keySum, "keys"
	default:
		var errs []string
		for _, kr := range r.Keys {
			if kr.Error != "" {
				errs = append(errs, kr.Error)
			}
		}
		if len(errs) == len(r.Keys) {
			r.Error = errs[0]
		} else {
			r.Error = "Key 都只有速率限制，查不到余额；sub2api 只对没有设置额度和速率限制的 Key 返回钱包余额"
		}
	}
}

func (c *Checker) checkOpenRouter(q querier, a settings.VendorAccount, keys []string, r *Result) {
	if len(keys) == 0 {
		r.Error = "需要至少一个 API Key 才能查询余额"
		return
	}
	base := root(a.BaseURL, "https://openrouter.ai/api")
	if !strings.HasSuffix(base, "/api") {
		base += "/api"
	}
	bal, used, err := q.openrouterCredits(base, keys[0])
	if err != nil {
		r.Error = err.Error()
	} else {
		r.Balance, r.Used, r.Source = &bal, &used, "account"
	}
	for i, k := range a.Keys {
		kr := KeyResult{KeyID: k.ID}
		rem, used, err := q.openrouterKey(base, keys[i])
		switch {
		case err != nil:
			kr.Error = err.Error()
		case rem == nil:
			kr.Unlimited, kr.Used = true, &used
		default:
			kr.Balance, kr.Used = rem, &used
		}
		r.Keys = append(r.Keys, kr)
	}
}

// root normalises a base URL: no trailing "/" or "/v1".
func root(base, def string) string {
	if base == "" {
		base = def
	}
	base = strings.TrimRight(base, "/")
	return strings.TrimSuffix(base, "/v1")
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func httpClient(proxy string) (*http.Client, error) {
	tr := &http.Transport{Proxy: nil, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second}
	if proxy != "" {
		u, err := url.Parse(proxy)
		if err != nil {
			return nil, fmt.Errorf("代理地址无效: %w", err)
		}
		tr.Proxy = http.ProxyURL(u)
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: tr}, nil
}

type querier struct {
	ctx    context.Context
	client *http.Client
}

// get fetches u with headers and decodes the JSON body into v.
func (q querier) get(u string, headers map[string]string, v any) error {
	req, err := http.NewRequestWithContext(q.ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "new-api-logs-checker")
	for k, val := range headers {
		req.Header.Set(k, val)
	}
	resp, err := q.client.Do(req)
	if err != nil {
		return errors.New(redact(err.Error(), headers))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		msg := apiMessage(body)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, redact(msg, headers))
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("返回的不是预期的 JSON（Base URL 是否正确？）")
	}
	return nil
}

// apiMessage extracts an error message from common response shapes.
func apiMessage(body []byte) string {
	var m struct {
		Message string `json:"message"`
		Error   any    `json:"error"`
	}
	if json.Unmarshal(body, &m) != nil {
		s := strings.TrimSpace(string(body))
		if len(s) > 120 {
			s = s[:120] + "…"
		}
		return s
	}
	if m.Message != "" {
		return m.Message
	}
	switch e := m.Error.(type) {
	case string:
		return e
	case map[string]any:
		if s, ok := e["message"].(string); ok {
			return s
		}
	}
	return ""
}

// redact removes credentials from error texts.
func redact(s string, headers map[string]string) string {
	for _, v := range headers {
		v = strings.TrimPrefix(v, "Bearer ")
		if len(v) >= 4 {
			s = strings.ReplaceAll(s, v, "<key>")
		}
	}
	return s
}

func bearer(k string) map[string]string { return map[string]string{"Authorization": "Bearer " + k} }

// newapiUser: GET /api/user/self with a system access token (new-api also
// requires the New-Api-User header). quota is the remaining balance.
func (q querier) newapiUser(base, userID, token string, qpu float64) (bal, used float64, err error) {
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Quota     json.Number `json:"quota"`
			UsedQuota json.Number `json:"used_quota"`
		} `json:"data"`
	}
	h := map[string]string{"Authorization": "Bearer " + token, "New-Api-User": userID}
	if err = q.get(base+"/api/user/self", h, &resp); err != nil {
		return
	}
	if !resp.Success {
		msg := resp.Message
		if msg == "" {
			msg = "查询失败"
		}
		return 0, 0, errors.New(msg)
	}
	quota, _ := resp.Data.Quota.Float64()
	usedQ, _ := resp.Data.UsedQuota.Float64()
	if qpu <= 0 {
		qpu = 500000
	}
	return quota / qpu, usedQ / qpu, nil
}

// openaiBilling: OpenAI-compatible billing endpoints (new-api / one-api):
// hard_limit_usd is remaining + used, total_usage is used in cents.
func (q querier) openaiBilling(base, key string) (bal, used float64, unlimited bool, err error) {
	var sub struct {
		HardLimitUSD float64 `json:"hard_limit_usd"`
	}
	if err = q.get(base+"/v1/dashboard/billing/subscription", bearer(key), &sub); err != nil {
		return
	}
	var usage struct {
		TotalUsage float64 `json:"total_usage"`
	}
	now := time.Now()
	u := fmt.Sprintf("%s/v1/dashboard/billing/usage?start_date=%s&end_date=%s", base,
		now.AddDate(0, 0, -99).Format("2006-01-02"), now.AddDate(0, 0, 1).Format("2006-01-02"))
	if err = q.get(u, bearer(key), &usage); err != nil {
		return
	}
	used = usage.TotalUsage / 100
	if sub.HardLimitUSD >= unlimitedAt {
		return 0, used, true, nil
	}
	return sub.HardLimitUSD - used, used, false, nil
}

// sub2apiResp is the response of sub2api's GET /v1/usage (the fields used).
type sub2apiResp struct {
	Mode      string   `json:"mode"` // "quota_limited" | "unrestricted"
	IsValid   *bool    `json:"isValid"`
	Status    string   `json:"status"`
	PlanName  string   `json:"planName"`
	Remaining *float64 `json:"remaining"`
	Balance   *float64 `json:"balance"` // wallet balance (unrestricted keys of wallet groups)
	Quota     *struct {
		Limit     float64 `json:"limit"`
		Used      float64 `json:"used"`
		Remaining float64 `json:"remaining"`
	} `json:"quota"`
	Usage *struct {
		Total struct {
			ActualCost *float64 `json:"actual_cost"`
		} `json:"total"`
	} `json:"usage"`
}

// used is the key's total charged cost, if reported.
func (u sub2apiResp) used() *float64 {
	if u.Usage == nil {
		return nil
	}
	return u.Usage.Total.ActualCost
}

func (q querier) sub2apiUsage(base, key string) (u sub2apiResp, err error) {
	err = q.get(base+"/v1/usage", bearer(key), &u)
	return
}

func (q querier) openrouterCredits(base, key string) (bal, used float64, err error) {
	var resp struct {
		Data struct {
			TotalCredits float64 `json:"total_credits"`
			TotalUsage   float64 `json:"total_usage"`
		} `json:"data"`
	}
	if err = q.get(base+"/v1/credits", bearer(key), &resp); err != nil {
		return
	}
	return resp.Data.TotalCredits - resp.Data.TotalUsage, resp.Data.TotalUsage, nil
}

func (q querier) openrouterKey(base, key string) (remaining *float64, used float64, err error) {
	var resp struct {
		Data struct {
			LimitRemaining *float64 `json:"limit_remaining"`
			Usage          float64  `json:"usage"`
		} `json:"data"`
	}
	if err = q.get(base+"/v1/key", bearer(key), &resp); err != nil {
		return
	}
	return resp.Data.LimitRemaining, resp.Data.Usage, nil
}

func (q querier) deepseek(base, key string) (float64, string, error) {
	var resp struct {
		BalanceInfos []struct {
			Currency     string `json:"currency"`
			TotalBalance string `json:"total_balance"`
		} `json:"balance_infos"`
	}
	if err := q.get(base+"/user/balance", bearer(key), &resp); err != nil {
		return 0, "", err
	}
	if len(resp.BalanceInfos) == 0 {
		return 0, "", errors.New("没有余额信息")
	}
	b := resp.BalanceInfos[0]
	v, err := strconv.ParseFloat(b.TotalBalance, 64)
	if err != nil {
		return 0, "", fmt.Errorf("余额格式无法识别：%q", b.TotalBalance)
	}
	cur := "CNY"
	if strings.EqualFold(b.Currency, "USD") {
		cur = "USD"
	}
	return v, cur, nil
}

func (q querier) siliconflow(base, key string) (float64, string, error) {
	var resp struct {
		Data struct {
			TotalBalance json.Number `json:"totalBalance"`
		} `json:"data"`
	}
	if err := q.get(base+"/v1/user/info", bearer(key), &resp); err != nil {
		return 0, "", err
	}
	v, err := strconv.ParseFloat(string(resp.Data.TotalBalance), 64)
	if err != nil {
		return 0, "", errors.New("没有余额信息")
	}
	return v, "CNY", nil
}

func (q querier) moonshot(base, key string) (float64, string, error) {
	var resp struct {
		Data struct {
			AvailableBalance *float64 `json:"available_balance"`
		} `json:"data"`
	}
	if err := q.get(base+"/v1/users/me/balance", bearer(key), &resp); err != nil {
		return 0, "", err
	}
	if resp.Data.AvailableBalance == nil {
		return 0, "", errors.New("没有余额信息")
	}
	return *resp.Data.AvailableBalance, "CNY", nil
}
