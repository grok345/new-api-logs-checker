package query

import (
	"strings"

	"github.com/grok345/new-api-logs-checker/internal/settings"
	"github.com/grok345/new-api-logs-checker/internal/store"
)

// Special node names.
const (
	VendorUnmatched = "未归类"
	VendorNoChannel = "（未进入渠道）"
)

// Classifier maps channels to vendors using ordered rules (first match wins).
type Classifier struct{ rules []settings.VendorRule }

// NewClassifier lower-cases rule keywords once.
func NewClassifier(rules []settings.VendorRule) *Classifier {
	c := &Classifier{}
	for _, r := range rules {
		rr := r
		rr.Keywords = make([]string, 0, len(r.Keywords))
		for _, k := range r.Keywords {
			if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
				rr.Keywords = append(rr.Keywords, k)
			}
		}
		rr.Value = strings.ToLower(strings.TrimSpace(r.Value))
		c.rules = append(c.rules, rr)
	}
	return c
}

// Vendor returns the vendor for a channel (nil channel = unknown channel id).
func (c *Classifier) Vendor(id int64, ch *store.Channel) string {
	if id == 0 {
		return VendorNoChannel
	}
	if ch == nil {
		return VendorUnmatched
	}
	name := strings.ToLower(ch.Name)
	tag := strings.ToLower(strings.TrimSpace(ch.Tag))
	for _, r := range c.rules {
		switch r.Type {
		case "tag_equals":
			if tag != "" && tag == r.Value {
				return r.Vendor
			}
		default:
			for _, k := range r.Keywords {
				if strings.Contains(name, k) {
					return r.Vendor
				}
			}
		}
	}
	return VendorUnmatched
}

// GlobSet matches model names against case-insensitive glob patterns.
type GlobSet []string

// NewGlobSet lower-cases patterns.
func NewGlobSet(p []string) GlobSet {
	out := make(GlobSet, 0, len(p))
	for _, s := range p {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Match reports whether name matches any pattern.
func (g GlobSet) Match(name string) bool {
	n := strings.ToLower(name)
	for _, p := range g {
		if wildcard(p, n) {
			return true
		}
	}
	return false
}

// wildcard matches s against p where '*' matches any run (including '/')
// and '?' matches one byte.
func wildcard(p, s string) bool {
	pi, si, star, mark := 0, 0, -1, 0
	for si < len(s) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == s[si]):
			pi++
			si++
		case pi < len(p) && p[pi] == '*':
			star, mark = pi, si
			pi++
		case star >= 0:
			pi = star + 1
			mark++
			si = mark
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
