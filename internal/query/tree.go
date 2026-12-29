package query

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Levels of the tree.
const (
	LevelGroup    = "group"
	LevelVendor   = "vendor"
	LevelChannel  = "channel"
	LevelModel    = "model"
	LevelUpstream = "upstream"
)

// Tree layouts.
const (
	ModeChannel = "channel" // group → vendor → channel → model → upstream
	ModeModel   = "model"   // group → model → channel → upstream
)

// Hist carries raw histograms for distribution charts.
type Hist struct {
	Tok  []int64 `json:"tok"`
	Frt  []int64 `json:"frt"`
	Uts  []int64 `json:"uts"`
	Utn  []int64 `json:"utn"`
	Flow []int64 `json:"flow"`
}

// NameCount is a (name, count) pair.
type NameCount struct {
	Name string `json:"name"`
	Cnt  int64  `json:"cnt"`
}

// Filter identifies the rows a node aggregates (used by the error breakdown).
type Filter struct {
	Groups    []string `json:"groups,omitempty"`
	Vendor    string   `json:"vendor,omitempty"`
	Channel   int64    `json:"channel,omitempty"`
	NoChannel bool     `json:"nochannel,omitempty"`
	Models    []string `json:"models,omitempty"` // requested model names (several when merged)
	Upstream  string   `json:"upstream,omitempty"`
}

// SpeedRef is the flow-speed baseline a node was compared against.
type SpeedRef struct {
	Pattern   string  `json:"pattern"`
	Baseline  float64 `json:"baseline"`
	Deviation float64 `json:"deviation"`
}

// Node is one row of the tree.
type Node struct {
	Key          string           `json:"key"`
	Level        string           `json:"level"`
	Name         string           `json:"name"`
	Group        string           `json:"group"`
	Vendor       string           `json:"vendor,omitempty"`
	ChannelID    int64            `json:"channel_id,omitempty"`
	Model        string           `json:"model,omitempty"`
	Upstream     string           `json:"upstream,omitempty"`
	Priority     int64            `json:"priority"`         // channel rows only
	Status       int64            `json:"status,omitempty"` // channel status
	StatusReason string           `json:"status_reason,omitempty"`
	Deleted      bool             `json:"deleted,omitempty"`
	TokExcluded  bool             `json:"tok_excluded,omitempty"`
	Merged       []string         `json:"merged,omitempty"`     // original model names folded into this row
	Idle         bool             `json:"idle,omitempty"`       // no requests in the range (listed from the channel table)
	UserView     bool             `json:"uv,omitempty"`         // the user-view metrics (M.U*) are meaningful for this row
	SpeedFlag    string           `json:"speed_flag,omitempty"` // "slow" | "fast"
	SpeedRef     *SpeedRef        `json:"speed_ref,omitempty"`
	Filter       Filter           `json:"filter"`
	M            metrics.Metrics  `json:"m"`
	P            *metrics.Metrics `json:"p,omitempty"`
	H            *Hist            `json:"h,omitempty"`
	Returned     []NameCount      `json:"returned,omitempty"`
	Children     []*Node          `json:"children,omitempty"`

	agg, prev *metrics.Agg
	// errors that never reached a channel: not part of a group's channel
	// metrics, but users saw them, so they count in its user view
	extra, extraPrev *metrics.Agg
	kids             map[string]*Node
	originals        map[string]bool // requested model names aggregated by this row
}

// ThresholdView is sent to the UI for highlighting / labelling.
type ThresholdView struct {
	SmallTok         int64              `json:"small_tok"`
	FrtSlowMs        int64              `json:"frt_slow_ms"`
	StreamSlowSec    int64              `json:"stream_slow_sec"`
	NonStreamSlowSec int64              `json:"non_stream_slow_sec"`
	Highlight        settings.Highlight `json:"highlight"`
	FrtEdgesMs       []int64            `json:"frt_edges_ms"`
	UTEdgesSec       []int64            `json:"ut_edges_sec"`
	FlowEdges        []int64            `json:"flow_edges"`
	SpeedMinSamples  int64              `json:"speed_min_samples"`
	UserErrorStatus  []int              `json:"user_error_status"`
}

// TreeResult is the response of Tree.
type TreeResult struct {
	Mode        string        `json:"mode"`
	Range       TimeRange     `json:"range"`
	Prev        *TimeRange    `json:"prev,omitempty"`
	GeneratedAt int64         `json:"generated_at"`
	Groups      []*Node       `json:"groups"`
	Thresholds  ThresholdView `json:"thresholds"`
}

// Engine answers read queries against the store.
type Engine struct {
	st       *store.Store
	settings func() *settings.Settings
	now      func() time.Time

	mu        sync.Mutex
	cache     map[string]cacheEntry
	chans     map[int64]*store.Channel
	chansTime time.Time
}

type cacheEntry struct {
	at  time.Time
	val any
}

const cacheTTL = 20 * time.Second

// NewEngine creates an Engine.
func NewEngine(st *store.Store, cfg func() *settings.Settings) *Engine {
	return &Engine{st: st, settings: cfg, now: time.Now, cache: map[string]cacheEntry{}}
}

// Channels returns the cached channel snapshot (refreshed every 30s).
func (e *Engine) Channels(ctx context.Context) (map[int64]*store.Channel, error) {
	e.mu.Lock()
	if e.chans != nil && time.Since(e.chansTime) < 30*time.Second {
		c := e.chans
		e.mu.Unlock()
		return c, nil
	}
	e.mu.Unlock()
	c, err := e.st.LoadChannels(ctx)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.chans, e.chansTime = c, time.Now()
	e.mu.Unlock()
	return c, nil
}

// InvalidateCache drops cached results (e.g. after settings change).
func (e *Engine) InvalidateCache() {
	e.mu.Lock()
	e.cache = map[string]cacheEntry{}
	e.chans = nil
	e.mu.Unlock()
}

func (e *Engine) cached(key string, f func() (any, error)) (any, error) {
	e.mu.Lock()
	if c, ok := e.cache[key]; ok && time.Since(c.at) < cacheTTL {
		e.mu.Unlock()
		return c.val, nil
	}
	e.mu.Unlock()
	v, err := f()
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	if len(e.cache) > 100 {
		e.cache = map[string]cacheEntry{}
	}
	e.cache[key] = cacheEntry{at: time.Now(), val: v}
	e.mu.Unlock()
	return v, nil
}

// MinuteFloor is the oldest timestamp guaranteed to be in minute tables.
func (e *Engine) MinuteFloor() int64 {
	return e.now().Unix() - int64(e.settings().Retention.MinuteDays)*86400 + 3600
}

const sep = "\x1f"

// Idle-channel display options.
const (
	IdleNone    = "none"    // only channels with requests in the range
	IdleEnabled = "enabled" // also enabled channels without requests
	IdleAll     = "all"     // also disabled channels without requests
)

// TreeOptions selects the layout and which channels are listed.
type TreeOptions struct {
	Mode string // ModeChannel | ModeModel
	Idle string // IdleNone | IdleEnabled | IdleAll
}

func (o TreeOptions) normalized() TreeOptions {
	if o.Mode != ModeModel {
		o.Mode = ModeChannel
	}
	if o.Idle != IdleEnabled && o.Idle != IdleAll {
		o.Idle = IdleNone
	}
	return o
}

// Tree builds the full tree for a named range. groups empty = all.
func (e *Engine) Tree(ctx context.Context, rangeName string, groups []string, compare bool, opts TreeOptions) (*TreeResult, error) {
	cur, prev, err := Resolve(rangeName, e.now())
	if err != nil {
		return nil, err
	}
	return e.TreeRange(ctx, cur, prev, groups, compare, opts)
}

// CustomRange builds a minute-aligned [from, to) range (used for verification).
func CustomRange(from, to int64) (cur, prev TimeRange, err error) {
	from, to = timeutil.FloorMinute(from), timeutil.FloorMinute(to)
	if to <= from || to-from > 31*86400 {
		return cur, prev, fmt.Errorf("自定义时间段无效（需 from < to 且不超过 31 天）")
	}
	cur = TimeRange{Name: "custom", Label: "自定义", From: from, To: to}
	prev = TimeRange{Name: "custom", Label: "上一周期", From: 2*from - to, To: from}
	return cur, prev, nil
}

// TreeRange builds the tree for explicit ranges.
func (e *Engine) TreeRange(ctx context.Context, cur, prev TimeRange, groups []string, compare bool, opts TreeOptions) (*TreeResult, error) {
	opts = opts.normalized()
	s := e.settings()
	key := fmt.Sprintf("tree|%s|%s|%d|%d|%s|%v|%p", opts.Mode, opts.Idle, cur.From, cur.To, strings.Join(groups, ","), compare, s)
	v, err := e.cached(key, func() (any, error) { return e.buildTree(ctx, s, cur, prev, groups, compare, opts) })
	if err != nil {
		return nil, err
	}
	return v.(*TreeResult), nil
}

type segment struct {
	level, key, name string
	init             func(n *Node)
}

func (e *Engine) buildTree(ctx context.Context, s *settings.Settings, cur, prev TimeRange, groups []string, compare bool, opts TreeOptions) (*TreeResult, error) {
	mode := opts.Mode
	floor := e.MinuteFloor()
	aggs, err := e.st.QueryAgg(ctx, cur.From, cur.To, floor, groups)
	if err != nil {
		return nil, err
	}
	var prevAggs map[store.Key]*metrics.Agg
	if compare {
		if prevAggs, err = e.st.QueryAgg(ctx, prev.From, prev.To, floor, groups); err != nil {
			return nil, err
		}
	}
	rets, err := e.st.QueryReturned(ctx, cur.From, cur.To, floor, groups)
	if err != nil {
		return nil, err
	}
	chans, err := e.Channels(ctx)
	if err != nil {
		return nil, err
	}
	cls := NewClassifier(s.Vendors)
	excl := NewGlobSet(s.Metrics.ZeroTokExclude)
	var merger *ModelMerger
	if mode == ModeModel {
		merger = NewModelMerger(s.Metrics.ModelMerge)
	}

	// path returns the tree path of a series in the chosen layout.
	path := func(k store.Key) []segment {
		ch := chans[k.Channel]
		model := merger.Merge(k.Model) // identity in channel mode
		vendor := cls.Vendor(k.Channel, ch)
		excluded := excl.Match(k.Model)
		chFilter := func(f *Filter) {
			if k.Channel == 0 {
				f.NoChannel = true
			} else {
				f.Channel = k.Channel
			}
		}
		gSeg := segment{LevelGroup, "g" + sep + k.Grp, groupName(k.Grp), func(n *Node) {
			n.Group, n.Filter = k.Grp, Filter{Groups: []string{k.Grp}}
		}}
		chSeg := func(withModel bool) segment {
			return segment{LevelChannel, "c" + sep + strconv.FormatInt(k.Channel, 10), channelName(k.Channel, ch), func(n *Node) {
				n.Group, n.Vendor, n.ChannelID = k.Grp, vendor, k.Channel
				n.Filter = Filter{Groups: []string{k.Grp}}
				chFilter(&n.Filter)
				if withModel {
					n.Model, n.TokExcluded = model, excluded
				}
				if ch != nil {
					n.Status, n.StatusReason, n.Deleted, n.Priority = ch.Status, ch.StatusReason, ch.Deleted, ch.Priority
				}
			}}
		}
		upSeg := segment{LevelUpstream, "u" + sep + k.Upstream, k.Upstream, func(n *Node) {
			n.Group, n.Vendor, n.ChannelID, n.Model, n.Upstream, n.TokExcluded = k.Grp, vendor, k.Channel, model, k.Upstream, excluded
			n.Filter = Filter{Groups: []string{k.Grp}, Upstream: k.Upstream}
			chFilter(&n.Filter)
		}}
		if mode == ModeModel {
			mSeg := segment{LevelModel, "m" + sep + model, model, func(n *Node) {
				n.Group, n.Model, n.TokExcluded = k.Grp, model, excluded
				n.Filter = Filter{Groups: []string{k.Grp}}
			}}
			return []segment{gSeg, mSeg, chSeg(true), upSeg}
		}
		vSeg := segment{LevelVendor, "v" + sep + vendor, vendor, func(n *Node) {
			n.Group, n.Vendor = k.Grp, vendor
			n.Filter = Filter{Groups: []string{k.Grp}, Vendor: vendor}
			if vendor == VendorNoChannel {
				n.Filter = Filter{Groups: []string{k.Grp}, NoChannel: true}
			}
		}}
		mSeg := segment{LevelModel, "m" + sep + k.Model, k.Model, func(n *Node) {
			n.Group, n.Vendor, n.ChannelID, n.Model, n.TokExcluded = k.Grp, vendor, k.Channel, k.Model, excluded
			n.Filter = Filter{Groups: []string{k.Grp}}
			chFilter(&n.Filter)
		}}
		return []segment{gSeg, vSeg, chSeg(false), mSeg, upSeg}
	}

	roots := map[string]*Node{}
	// ensure walks the first depth segments of k's path, creating missing rows
	// (with no data). It returns the deepest row and whether it was created.
	ensure := func(k store.Key, depth int) (*Node, bool) {
		level := roots
		fullKey := ""
		var n *Node
		created := false
		for i, sg := range path(k)[:depth] {
			if i > 0 {
				fullKey += sep
			}
			fullKey += sg.key
			n = level[fullKey]
			created = n == nil
			if created {
				n = &Node{Key: fullKey, Level: sg.level, Name: sg.name, agg: &metrics.Agg{}, prev: &metrics.Agg{}, kids: map[string]*Node{}, Idle: true}
				sg.init(n)
				level[fullKey] = n
			}
			level = n.kids
		}
		return n, created
	}
	add := func(k store.Key, a *metrics.Agg, isPrev bool) {
		x := *a
		if excl.Match(k.Model) {
			x.Tok = [metrics.TokBuckets]int64{}
			x.StopTok = [metrics.TokBuckets]int64{}
		}
		level := roots
		fullKey := ""
		for i, sg := range path(k) {
			if i > 0 {
				fullKey += sep
			}
			fullKey += sg.key
			n := level[fullKey]
			if n == nil {
				if isPrev { // comparison data only attaches to rows that exist now
					return
				}
				n = &Node{Key: fullKey, Level: sg.level, Name: sg.name, agg: &metrics.Agg{}, prev: &metrics.Agg{}, kids: map[string]*Node{}}
				sg.init(n)
				level[fullKey] = n
			}
			if !isPrev {
				n.Idle = false
			}
			if n.Model != "" && !isPrev {
				if n.originals == nil {
					n.originals = map[string]bool{}
				}
				n.originals[k.Model] = true
			}
			// errors that never reached a channel are shown separately, not in
			// a group's channel totals (only in its user view)
			switch {
			case sg.level == LevelGroup && k.Channel == 0:
				if n.extra == nil {
					n.extra, n.extraPrev = &metrics.Agg{}, &metrics.Agg{}
				}
				if isPrev {
					n.extraPrev.Add(&x)
				} else {
					n.extra.Add(&x)
				}
			case isPrev:
				n.prev.Add(&x)
			default:
				n.agg.Add(&x)
			}
			level = n.kids
		}
	}
	for k, a := range aggs {
		add(k, a, false)
	}
	if opts.Idle != IdleNone {
		e.addIdleChannels(roots, chans, merger, opts, ensure)
	}
	for k, a := range prevAggs {
		add(k, a, true)
	}

	th := s.Thresholds()
	res := &TreeResult{
		Mode: mode, Range: cur, GeneratedAt: e.now().Unix(),
		Thresholds: ThresholdView{
			SmallTok: s.Metrics.SmallTokThreshold, FrtSlowMs: s.Metrics.FrtSlowMs,
			StreamSlowSec: s.Metrics.StreamSlowSec, NonStreamSlowSec: s.Metrics.NonStreamSlowSec,
			Highlight: s.Metrics.Highlight, FrtEdgesMs: metrics.FrtEdgesMs, UTEdgesSec: metrics.UTEdgesSec,
			FlowEdges: metrics.FlowEdges, SpeedMinSamples: s.Metrics.SpeedMinSamples, UserErrorStatus: s.Metrics.UserErrorStatus,
		},
	}
	if compare {
		p := prev
		res.Prev = &p
	}
	baselines := newBaselineSet(s.Metrics.SpeedBaselines)
	var finalize func(n *Node) *Node
	finalize = func(n *Node) *Node {
		n.M = metrics.Compute(n.agg, th)
		if compare {
			pm := metrics.Compute(n.prev, th)
			n.P = &pm
		}
		// user view: per group, and per model when expanding by model (a
		// request's attempts may span channels, so lower rows have none)
		n.UserView = n.Level == LevelGroup || (mode == ModeModel && n.Level == LevelModel)
		if n.extra != nil {
			full := *n.agg
			full.Add(n.extra)
			n.M.SetUser(metrics.Compute(&full, th))
			if compare {
				fp := *n.prev
				fp.Add(n.extraPrev)
				n.P.SetUser(metrics.Compute(&fp, th))
			}
		}
		n.H = &Hist{Tok: n.agg.Tok[:], Frt: n.agg.Frt[:], Uts: n.agg.Uts[:], Utn: n.agg.Utn[:], Flow: n.agg.Flow[:]}
		if len(n.originals) > 0 {
			for m := range n.originals {
				n.Filter.Models = append(n.Filter.Models, m)
			}
			sort.Strings(n.Filter.Models)
			if len(n.Filter.Models) > 1 || n.Filter.Models[0] != n.Model {
				n.Merged = n.Filter.Models
			}
		}
		if n.Level == LevelUpstream {
			sum := map[string]int64{}
			for _, m := range n.Filter.Models {
				for name, c := range rets[store.Key{Grp: n.Group, Channel: n.ChannelID, Model: m, Upstream: n.Upstream}] {
					sum[name] += c
				}
			}
			n.Returned = returned(sum, n.agg.Ok, n.Upstream)
		}
		for _, k := range n.kids {
			n.Children = append(n.Children, finalize(k))
		}
		sortNodes(n.Children, mode)
		// a single upstream model needs no extra level: show it on the parent row
		if len(n.Children) == 1 && n.Children[0].Level == LevelUpstream {
			u := n.Children[0]
			if u.Upstream != n.Model {
				n.Upstream = u.Upstream
				n.Filter.Upstream = u.Upstream
			}
			n.Returned = u.Returned
			n.Children = nil
		}
		// flow-speed baseline (rows that represent a single model)
		if n.Model != "" {
			if ref := baselines.match(n.Model); ref != nil {
				n.SpeedRef = ref
				if n.M.FlowStreamN >= s.Metrics.SpeedMinSamples {
					switch d := n.M.FlowStream - ref.Baseline; {
					case d > ref.Deviation:
						n.SpeedFlag = "fast"
					case d < -ref.Deviation:
						n.SpeedFlag = "slow"
					}
				}
			}
		}
		n.kids, n.agg, n.prev, n.originals, n.extra, n.extraPrev = nil, nil, nil, nil, nil, nil
		return n
	}
	for _, g := range roots {
		res.Groups = append(res.Groups, finalize(g))
	}
	sortNodes(res.Groups, mode)
	return res, nil
}

func returned(m map[string]int64, ok int64, upstream string) []NameCount {
	var out []NameCount
	var explicit int64
	for name, c := range m {
		out = append(out, NameCount{name, c})
		explicit += c
	}
	if rest := ok - explicit; rest > 0 {
		found := false
		for i := range out {
			if out[i].Name == upstream {
				out[i].Cnt += rest
				found = true
			}
		}
		if !found {
			out = append(out, NameCount{upstream, rest})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cnt > out[j].Cnt })
	return out
}

type baselineSet struct {
	globs []GlobSet
	refs  []SpeedRef
}

func newBaselineSet(bs []settings.SpeedBaseline) *baselineSet {
	b := &baselineSet{}
	for _, x := range bs {
		b.globs = append(b.globs, NewGlobSet([]string{x.Pattern}))
		b.refs = append(b.refs, SpeedRef{Pattern: x.Pattern, Baseline: x.Baseline, Deviation: x.Deviation})
	}
	return b
}

// match returns the first baseline whose pattern matches model.
func (b *baselineSet) match(model string) *SpeedRef {
	for i, g := range b.globs {
		if g.Match(model) {
			r := b.refs[i]
			return &r
		}
	}
	return nil
}

func groupName(g string) string {
	if g == "" {
		return "（空分组）"
	}
	return g
}

func channelName(id int64, ch *store.Channel) string {
	if id == 0 {
		return VendorNoChannel
	}
	if ch == nil {
		return "#" + strconv.FormatInt(id, 10)
	}
	return ch.Name
}

// sortNodes orders siblings: channels by priority (high → low), groups and
// vendors by cost, models by cost when expanding by model (otherwise by
// request count), upstream models by request count; special rows last.
func sortNodes(ns []*Node, mode string) {
	rank := func(n *Node) int {
		switch {
		case n.Level == LevelChannel && n.ChannelID == 0, n.Level == LevelVendor && n.Name == VendorNoChannel:
			return 2
		case n.Level == LevelVendor && n.Name == VendorUnmatched:
			return 1
		}
		return 0
	}
	sort.SliceStable(ns, func(i, j int) bool {
		a, b := ns[i], ns[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		switch a.Level {
		case LevelChannel:
			if a.Priority != b.Priority {
				return a.Priority > b.Priority
			}
		case LevelGroup, LevelVendor:
			if a.M.Cost != b.M.Cost {
				return a.M.Cost > b.M.Cost
			}
		case LevelModel:
			// by model: the most expensive models first
			if mode == ModeModel && a.M.Cost != b.M.Cost {
				return a.M.Cost > b.M.Cost
			}
		}
		if a.M.Req != b.M.Req {
			return a.M.Req > b.M.Req
		}
		return a.Name < b.Name
	})
}

// addIdleChannels lists channels without requests in the range: in channel
// mode under every group they belong to (per the channel table); in model
// mode under every listed model of that group they support. Only groups and
// models that already have rows are considered.
func (e *Engine) addIdleChannels(roots map[string]*Node, chans map[int64]*store.Channel, merger *ModelMerger, opts TreeOptions,
	ensure func(store.Key, int) (*Node, bool)) {
	ids := make([]int64, 0, len(chans))
	for id := range chans {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, g := range roots {
		for _, id := range ids {
			ch := chans[id]
			if id == 0 || ch.Deleted || (opts.Idle == IdleEnabled && ch.Status != 1) || !contains(ch.Groups, g.Group) {
				continue
			}
			if opts.Mode == ModeChannel {
				ensure(store.Key{Grp: g.Group, Channel: id}, 3) // group → vendor → channel
				continue
			}
			// model mode: one original name per supported (merged) model
			supported := map[string]string{}
			for _, m := range strings.Split(ch.Models, ",") {
				if m = strings.TrimSpace(m); m != "" {
					if _, ok := supported[merger.Merge(m)]; !ok {
						supported[merger.Merge(m)] = m
					}
				}
			}
			for _, mn := range g.kids {
				if orig, ok := supported[mn.Model]; ok && mn.Level == LevelModel {
					ensure(store.Key{Grp: g.Group, Channel: id, Model: orig, Upstream: orig}, 3) // group → model → channel
				}
			}
		}
	}
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
