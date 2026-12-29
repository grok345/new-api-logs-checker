// Package server exposes the HTTP API and the embedded front-end under a
// secret base path. Everything else returns 404.
package server

import (
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/app"
	"github.com/grok345/new-api-logs-checker/internal/balance"
	"github.com/grok345/new-api-logs-checker/internal/notify"
	"github.com/grok345/new-api-logs-checker/internal/query"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/source"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
	"github.com/grok345/new-api-logs-checker/internal/webui"
)

// Version is set at build time.
var Version = "dev"

// Server is the HTTP front.
type Server struct {
	app    *app.App
	auth   *Auth
	log    *slog.Logger
	static fs.FS
	mux    *http.ServeMux
}

// New builds the handler tree.
func New(a *app.App, auth *Auth) *Server {
	s := &Server{app: a, auth: auth, log: a.Log.With("component", "http"), static: webui.FS(), mux: http.NewServeMux()}
	pub := func(p string, h http.HandlerFunc) { s.mux.HandleFunc(p, h) }
	priv := func(p string, h http.HandlerFunc) { s.mux.HandleFunc(p, s.requireAuth(h)) }

	pub("POST /api/login", s.handleLogin)
	pub("POST /api/logout", s.handleLogout)
	pub("GET /api/me", s.handleMe)

	priv("GET /api/meta", s.handleMeta)
	priv("GET /api/tree", s.handleTree)
	priv("GET /api/errors", s.handleErrors)
	priv("GET /api/status", s.handleStatus)
	priv("GET /api/settings", s.handleGetSettings)
	priv("PUT /api/settings", s.handleSaveSettings)
	priv("POST /api/settings/password", s.handlePassword)
	priv("POST /api/vendors/preview", s.handleVendorPreview)
	priv("GET /api/vendors/balances", s.handleBalances)
	priv("POST /api/vendors/balances/refresh", s.handleBalanceRefresh)
	priv("POST /api/vendors/key", s.handleVendorKey)
	priv("POST /api/models/merge-preview", s.handleMergePreview)
	priv("POST /api/test/email", s.handleTestEmail)
	priv("POST /api/test/telegram", s.handleTestTelegram)
	priv("POST /api/reports/send", s.handleReportSend)
	priv("POST /api/snapshots/preview", s.handleSnapshotPreview)
	priv("POST /api/snapshots/send", s.handleSnapshotSend)
	priv("POST /api/reports/preview", s.handleReportPreview)
	priv("GET /api/alerts", s.handleAlerts)
	priv("GET /api/report-logs", s.handleReportLogs)

	s.mux.HandleFunc("/", s.handleStatic)
	return s
}

// ServeHTTP enforces the secret base path and security headers.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	base := s.auth.BasePath()
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer") // never leak the secret path
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
	if r.URL.Path == "/healthz" { // for the container healthcheck (port is bound to localhost)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok"))
		return
	}
	if r.URL.Path == strings.TrimSuffix(base, "/") {
		http.Redirect(w, r, base, http.StatusFound)
		return
	}
	if !strings.HasPrefix(r.URL.Path, base) {
		http.NotFound(w, r)
		return
	}
	r2 := r.Clone(r.Context())
	r2.URL.Path = "/" + strings.TrimPrefix(r.URL.Path, base)
	r2.URL.RawPath = ""
	if strings.HasPrefix(r2.URL.Path, "/api/") {
		h.Set("Cache-Control", "no-store")
		if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			h.Add("Vary", "Accept-Encoding")
			gz := gzip.NewWriter(w)
			defer gz.Close()
			w = gzipWriter{ResponseWriter: w, w: gz}
		}
		// CSRF: state-changing calls must come from our own JS (custom header
		// cannot be sent cross-site without a CORS preflight, which we never allow).
		if r.Method != http.MethodGet && r.Header.Get("X-Requested-With") != "new-api-logs-checker" {
			writeErr(w, http.StatusForbidden, "missing X-Requested-With")
			return
		}
	}
	s.mux.ServeHTTP(w, r2)
}

func (s *Server) requireAuth(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.authenticated(r) {
			writeErr(w, http.StatusUnauthorized, "未登录")
			return
		}
		h(w, r)
	}
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if strings.HasPrefix(p, "api/") {
		http.NotFound(w, r)
		return
	}
	if p == "" || p == "." {
		p = "index.html"
	}
	data, err := fs.ReadFile(s.static, p)
	if err != nil {
		if p != "index.html" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, "<h3>front-end not built</h3><p>run <code>npm ci && npm run build</code> in /web</p>")
		return
	}
	switch {
	case p == "index.html":
		w.Header().Set("Cache-Control", "no-cache")
	case strings.HasPrefix(p, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	}
	http.ServeContent(w, r, p, time.Time{}, strings.NewReader(string(data)))
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---------- auth handlers ----------

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r, s.auth.trusted)
	if d := s.auth.limiter.locked(ip); d > 0 {
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("尝试次数过多，请 %d 分钟后再试", int(d.Minutes())+1))
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.auth.check(body.Password) {
		s.auth.limiter.fail(ip)
		s.log.Warn("login failed", "ip", ip)
		time.Sleep(500 * time.Millisecond)
		writeErr(w, http.StatusUnauthorized, "密码错误")
		return
	}
	s.auth.limiter.success(ip)
	s.auth.setCookie(w, r, s.auth.newSession(), int(sessionTTL.Seconds()))
	s.log.Info("login", "ip", ip)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.setCookie(w, r, "", -1)
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"authenticated": s.auth.authenticated(r), "version": Version, "mock": source.IsMockDSN(s.app.Cfg.SourceDSN)})
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Old string `json:"old"`
		New string `json:"new"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.auth.ChangePassword(r.Context(), body.Old, body.New); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.auth.setCookie(w, r, s.auth.newSession(), int(sessionTTL.Seconds()))
	writeJSON(w, map[string]bool{"ok": true})
}

// ---------- data handlers ----------

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	groups, err := s.app.Store.Groups(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	seen := map[string]bool{}
	for _, g := range groups {
		seen[g] = true
	}
	if chans, err := s.app.Engine.Channels(ctx); err == nil {
		for _, c := range chans {
			for _, g := range c.Groups {
				if !seen[g] {
					seen[g] = true
					groups = append(groups, g)
				}
			}
		}
	}
	tz, _ := time.Now().In(timeutil.Loc).Zone()
	var vendors []string
	seenV := map[string]bool{}
	for _, v := range s.app.Settings().Vendors {
		if !seenV[v.Vendor] {
			seenV[v.Vendor] = true
			vendors = append(vendors, v.Vendor)
		}
	}
	writeJSON(w, map[string]any{
		"vendors": vendors,
		"groups":  groups, "ranges": query.RangeNames, "version": Version,
		"timezone": timeutil.Loc.String(), "tz_abbr": tz, "mock": source.IsMockDSN(s.app.Cfg.SourceDSN),
	})
}

func (s *Server) handleTree(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rng := q.Get("range")
	if rng == "" {
		rng = "1h"
	}
	groups, compare := splitList(q.Get("groups")), q.Get("compare") == "1"
	opts := query.TreeOptions{Mode: q.Get("mode"), Idle: q.Get("idle")}
	var res *query.TreeResult
	var err error
	if q.Get("from") != "" || q.Get("to") != "" {
		// explicit window, e.g. to verify numbers against a direct MySQL query
		from, _ := strconv.ParseInt(q.Get("from"), 10, 64)
		to, _ := strconv.ParseInt(q.Get("to"), 10, 64)
		cur, prev, cerr := query.CustomRange(from, to)
		if cerr != nil {
			writeErr(w, http.StatusBadRequest, cerr.Error())
			return
		}
		res, err = s.app.Engine.TreeRange(r.Context(), cur, prev, groups, compare, opts)
	} else {
		res, err = s.app.Engine.Tree(r.Context(), rng, groups, compare, opts)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	st := s.app.Collector.Status()
	writeJSON(w, map[string]any{"tree": res, "data_as_of": st.DataAsOf, "lag_sec": st.LagSec, "backfill": st.Backfill})
}

func (s *Server) handleErrors(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ch, _ := strconv.ParseInt(q.Get("channel"), 10, 64)
	f := query.ErrFilter{
		Range: q.Get("range"), Groups: splitList(q.Get("groups")), Vendor: q.Get("vendor"),
		ChannelID: ch, NoChannel: q.Get("nochannel") == "1", Models: splitList(q.Get("models")), Upstream: q.Get("upstream"),
	}
	if m := q.Get("model"); m != "" {
		f.Models = append(f.Models, m)
	}
	if f.Range == "" {
		f.Range = "1h"
	}
	res, err := s.app.Engine.Errors(r.Context(), f, 5, 3)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, res)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	srcErr := ""
	if err := s.app.Source.Ping(ctx); err != nil {
		srcErr = err.Error()
	}
	oldest, _ := s.app.Store.OldestHour(ctx)
	writeJSON(w, map[string]any{
		"collector": s.app.Collector.Status(), "db_size": s.app.Store.SizeBytes(), "source_error": srcErr,
		"oldest_hour": oldest, "version": Version, "now": time.Now().Unix(),
	})
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"settings":    s.app.Settings().Masked(),
		"config_file": s.app.SettingsPath(),
		"options": map[string]any{
			"frt_edges_ms": metricsFrtEdges(), "ut_edges_sec": metricsUTEdges(), "flow_edges": metricsFlowEdges(),
			"ranges": query.RangeNames, "user_error_status": metricsUserErrStatus(),
		},
	})
}

func (s *Server) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var in settings.Settings
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "设置格式错误: "+err.Error())
		return
	}
	if err := s.app.SaveSettings(r.Context(), &in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.log.Info("settings saved")
	writeJSON(w, map[string]any{"ok": true, "settings": s.app.Settings().Masked()})
}

func (s *Server) handleVendorPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rules []settings.VendorRule `json:"rules"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	chans, err := s.app.Store.LoadChannels(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	cls := query.NewClassifier(body.Rules)
	type row struct {
		ID      int64    `json:"id"`
		Name    string   `json:"name"`
		Tag     string   `json:"tag"`
		Groups  []string `json:"groups"`
		Status  int64    `json:"status"`
		Deleted bool     `json:"deleted"`
		Vendor  string   `json:"vendor"`
	}
	out := make([]row, 0, len(chans))
	for id, c := range chans {
		if c.Deleted {
			continue
		}
		out = append(out, row{ID: id, Name: c.Name, Tag: c.Tag, Groups: c.Groups, Status: c.Status, Vendor: cls.Vendor(id, c)})
	}
	writeJSON(w, map[string]any{"channels": out, "unmatched": query.VendorUnmatched})
}

// handleMergePreview shows how the given rules fold the model names seen in
// the last 7 days (only names that change are listed).
func (s *Server) handleMergePreview(w http.ResponseWriter, r *http.Request) {
	var mm settings.ModelMerge
	if err := readJSON(r, &mm); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	for _, re := range mm.Suffixes {
		if _, err := regexp.Compile(re); err != nil {
			writeErr(w, http.StatusBadRequest, fmt.Sprintf("正则表达式无效 %q: %v", re, err))
			return
		}
	}
	models, err := s.app.Store.DistinctModels(r.Context(), time.Now().Unix()-7*86400)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	merger := query.NewModelMerger(mm)
	groups := map[string][]string{}
	for _, m := range models {
		groups[merger.Merge(m)] = append(groups[merger.Merge(m)], m)
	}
	type row struct {
		Merged string   `json:"merged"`
		Models []string `json:"models"`
	}
	out := []row{}
	for merged, names := range groups {
		if len(names) > 1 || names[0] != merged {
			out = append(out, row{merged, names})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Merged < out[j].Merged })
	writeJSON(w, map[string]any{"total_models": len(models), "merged": out})
}

func (s *Server) handleBalances(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"items": s.app.Balances.Results(), "interval_sec": int(balance.Interval.Seconds())})
}

// handleBalanceRefresh queries one account ({"account_id": …}) or all of them.
func (s *Server) handleBalanceRefresh(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"account_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	writeJSON(w, map[string]any{"items": s.app.Balances.Refresh(ctx, body.AccountID)})
}

// handleVendorKey reveals one stored API key (explicit click in the UI).
func (s *Server) handleVendorKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		AccountID string `json:"account_id"`
		KeyID     string `json:"key_id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	for _, a := range s.app.Settings().VendorAccounts {
		if a.ID != body.AccountID {
			continue
		}
		for _, k := range a.Keys {
			if k.ID == body.KeyID {
				plain, err := s.app.Cipher.Decrypt(k.Key)
				if err != nil {
					writeErr(w, http.StatusInternalServerError, err.Error())
					return
				}
				w.Header().Set("Cache-Control", "no-store")
				writeJSON(w, map[string]string{"key": plain})
				return
			}
		}
	}
	writeErr(w, http.StatusNotFound, "Key 不存在（新添加的 Key 请先保存）")
}

func (s *Server) handleTestEmail(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To string `json:"to"`
	}
	if err := readJSON(r, &body); err != nil || strings.TrimSpace(body.To) == "" {
		writeErr(w, http.StatusBadRequest, "请填写测试收件人")
		return
	}
	html := "<p>这是一封来自 new-api-logs-checker 的测试邮件。</p><p>" + time.Now().In(timeutil.Loc).Format("2006-01-02 15:04:05 MST") + "</p>"
	if err := s.app.SendEmail(splitList(body.To), "[巡检] 测试邮件", html); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleTestTelegram(w http.ResponseWriter, r *http.Request) {
	msg := "✅ <b>new-api-logs-checker</b> 测试消息\n" + notify.EscapeHTML(time.Now().In(timeutil.Loc).Format("2006-01-02 15:04:05 MST"))
	if err := s.app.SendTelegram(msg); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleReportSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.app.Reports.SendNow(r.Context(), body.ID); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleReportPreview(w http.ResponseWriter, r *http.Request) {
	var rep settings.Report
	if err := readJSON(r, &rep); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !settings.ValidRanges[rep.Range] {
		writeErr(w, http.StatusBadRequest, "无效的时间段")
		return
	}
	subj, html, err := s.app.Reports.Render(r.Context(), rep)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]string{"subject": subj, "html": html})
}

// handleSnapshotPreview renders a (possibly unsaved) snapshot; the pages are
// returned as data URLs.
func (s *Server) handleSnapshotPreview(w http.ResponseWriter, r *http.Request) {
	var sn settings.Snapshot
	if err := readJSON(r, &sn); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !settings.ValidRanges[sn.Range] {
		writeErr(w, http.StatusBadRequest, "无效的时间段")
		return
	}
	if sn.Format == settings.SnapshotText {
		text, err := s.app.Reports.RenderSnapshotText(r.Context(), sn)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, map[string]any{"text": text})
		return
	}
	res, err := s.app.Reports.RenderSnapshot(r.Context(), sn)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	pages := make([]string, len(res.Pages))
	for i, p := range res.Pages {
		pages[i] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(p)
	}
	writeJSON(w, map[string]any{"pages": pages, "caption": res.Caption})
}

func (s *Server) handleSnapshotSend(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID string `json:"id"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.app.Reports.SendSnapshotNow(r.Context(), body.ID); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) handleAlerts(w http.ResponseWriter, r *http.Request) {
	logs, err := s.app.Store.ListAlertLogs(r.Context(), limitParam(r, 200))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"items": logs})
}

func (s *Server) handleReportLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.app.Store.ListReportLogs(r.Context(), limitParam(r, 100))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"items": logs})
}

func limitParam(r *http.Request, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 || n > 1000 {
		return def
	}
	return n
}

// Serve runs the server on ln until ctx ends.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           s,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(sctx)
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

type gzipWriter struct {
	http.ResponseWriter
	w *gzip.Writer
}

func (g gzipWriter) Write(b []byte) (int, error) { return g.w.Write(b) }
