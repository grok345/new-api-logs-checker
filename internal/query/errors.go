package query

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/store"
)

// ErrFilter selects the subject of an error breakdown.
type ErrFilter struct {
	Range     string
	Groups    []string
	Vendor    string
	ChannelID int64    // 0 = any (unless NoChannel)
	NoChannel bool     // only errors that never reached a channel
	Models    []string // requested model names (several when merged)
	Upstream  string
}

// ErrItem is one message line.
type ErrItem struct {
	Code string `json:"code"`
	Text string `json:"text"`
	Cnt  int64  `json:"cnt"`
}

// ErrGroup groups messages by HTTP status (relay) or end reason (stream).
type ErrGroup struct {
	Key   string    `json:"key"`
	Cnt   int64     `json:"cnt"`
	Items []ErrItem `json:"items"`
}

// ErrorsResult is the error breakdown for one subject.
type ErrorsResult struct {
	Range       TimeRange  `json:"range"`
	RelayTotal  int64      `json:"relay_total"`
	StreamTotal int64      `json:"stream_total"`
	Relay       []ErrGroup `json:"relay"`
	Stream      []ErrGroup `json:"stream"`
}

// Errors returns the top-N error groups (top 3 messages each).
func (e *Engine) Errors(ctx context.Context, f ErrFilter, topGroups, topItems int) (*ErrorsResult, error) {
	s := e.settings()
	key := fmt.Sprintf("err|%+v|%d|%d|%p", f, topGroups, topItems, s)
	v, err := e.cached(key, func() (any, error) {
		cur, _, err := Resolve(f.Range, e.now())
		if err != nil {
			return nil, err
		}
		sf := store.ErrFilter{Groups: f.Groups, Models: f.Models, Upstream: f.Upstream}
		switch {
		case f.NoChannel:
			sf.Channels = []int64{0}
		case f.ChannelID != 0:
			sf.Channels = []int64{f.ChannelID}
		case f.Vendor != "":
			chans, err := e.Channels(ctx)
			if err != nil {
				return nil, err
			}
			cls := NewClassifier(s.Vendors)
			for id, ch := range chans {
				if cls.Vendor(id, ch) == f.Vendor {
					sf.Channels = append(sf.Channels, id)
				}
			}
			if f.Vendor == VendorNoChannel {
				sf.Channels = []int64{0}
			}
			if len(sf.Channels) == 0 {
				return &ErrorsResult{Range: cur}, nil
			}
		}
		rows, err := e.st.QueryErrors(ctx, cur.From, cur.To, e.MinuteFloor(), sf)
		if err != nil {
			return nil, err
		}
		res := &ErrorsResult{Range: cur}
		relay := map[string]*ErrGroup{}
		stream := map[string]*ErrGroup{}
		for _, r := range rows {
			var m map[string]*ErrGroup
			var k string
			if r.Kind == "cancel" { // client hung up: not an error
				continue
			}
			if r.Kind == "stream" {
				m, k = stream, r.Code
				if k == "" {
					k = "unknown"
				}
				res.StreamTotal += r.Cnt
			} else {
				m = relay
				k = strconv.Itoa(r.Status)
				if r.Status == 0 {
					k = "unknown"
				}
				res.RelayTotal += r.Cnt
			}
			g := m[k]
			if g == nil {
				g = &ErrGroup{Key: k}
				m[k] = g
			}
			g.Cnt += r.Cnt
			code := r.Code
			if r.Kind == "stream" {
				code = ""
			}
			g.Items = append(g.Items, ErrItem{Code: code, Text: r.Text, Cnt: r.Cnt})
		}
		res.Relay = topN(relay, topGroups, topItems)
		res.Stream = topN(stream, topGroups, topItems)
		return res, nil
	})
	if err != nil {
		return nil, err
	}
	return v.(*ErrorsResult), nil
}

func topN(m map[string]*ErrGroup, groups, items int) []ErrGroup {
	out := make([]ErrGroup, 0, len(m))
	for _, g := range m {
		// merge identical texts (may differ only by error code)
		merged := map[string]*ErrItem{}
		for _, it := range g.Items {
			k := it.Code + "\x00" + it.Text
			if x := merged[k]; x != nil {
				x.Cnt += it.Cnt
			} else {
				c := it
				merged[k] = &c
			}
		}
		g.Items = g.Items[:0]
		for _, it := range merged {
			g.Items = append(g.Items, *it)
		}
		sort.Slice(g.Items, func(i, j int) bool {
			if g.Items[i].Cnt != g.Items[j].Cnt {
				return g.Items[i].Cnt > g.Items[j].Cnt
			}
			return g.Items[i].Text < g.Items[j].Text
		})
		if len(g.Items) > items {
			g.Items = g.Items[:items]
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cnt != out[j].Cnt {
			return out[i].Cnt > out[j].Cnt
		}
		return strings.Compare(out[i].Key, out[j].Key) < 0
	})
	if len(out) > groups {
		out = out[:groups]
	}
	return out
}
