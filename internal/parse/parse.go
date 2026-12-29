// Package parse extracts the fields new-api-logs-checker needs from new-api's
// `logs.other` / `channels.other_info` JSON and normalises error messages.
// Parsing is deliberately tolerant: a missing or oddly-typed field never
// prevents the other fields from being read.
package parse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Other holds the fields read from logs.other.
type Other struct {
	JSONOK       bool
	Frt          int64 // ms; valid only when HasFrt
	HasFrt       bool
	Upstream     string // upstream (mapped) model name
	Returned     string // model name returned by upstream
	StreamStatus string // "", "ok", "error"
	EndReason    string
	EndError     string
	StatusCode   int
	HasStatus    bool
	ErrorCode    string
	// admin_info.request_policy: the trace of channel attempts so far.
	HasPolicy  bool
	Attempt    int    // highest attempt number (1 = first try)
	LastAction string // decision.action of the last entry, e.g. "retry"
}

// Retried reports whether new-api decided to retry after the attempt this
// (error) log belongs to, i.e. the user did not see this error.
func (o Other) Retried() bool {
	return o.HasPolicy && strings.HasPrefix(strings.ToLower(o.LastAction), "retry")
}

// ParseOther parses logs.other.
func ParseOther(s string) Other {
	var o Other
	s = strings.TrimSpace(s)
	if s == "" {
		return o
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &top); err != nil {
		return o
	}
	o.JSONOK = true

	if f, ok := num(top["frt"]); ok {
		o.Frt, o.HasFrt = int64(f), true
	}
	o.Upstream = str(top["upstream_model_name"])
	if raw, ok := top["response_model"]; ok {
		var rm map[string]json.RawMessage
		if json.Unmarshal(raw, &rm) == nil {
			if o.Upstream == "" {
				o.Upstream = str(rm["upstream_model"])
			}
			o.Returned = str(rm["returned_model"])
		}
	}
	if raw, ok := top["stream_status"]; ok {
		var ss map[string]json.RawMessage
		if json.Unmarshal(raw, &ss) == nil {
			o.StreamStatus = str(ss["status"])
			o.EndReason = str(ss["end_reason"])
			o.EndError = str(ss["end_error"])
			if o.EndError == "" {
				var errs []string
				if json.Unmarshal(ss["errors"], &errs) == nil && len(errs) > 0 {
					o.EndError = errs[0]
				}
			}
		}
	}
	if f, ok := num(top["status_code"]); ok {
		o.StatusCode, o.HasStatus = int(f), true
	}
	o.ErrorCode = str(top["error_code"])
	if raw, ok := top["admin_info"]; ok {
		parsePolicy(raw, &o)
	}
	return o
}

func parsePolicy(raw json.RawMessage, o *Other) {
	var ai struct {
		Policy []struct {
			Attempt  json.RawMessage `json:"attempt"`
			Decision struct {
				Action json.RawMessage `json:"action"`
			} `json:"decision"`
		} `json:"request_policy"`
	}
	if json.Unmarshal(raw, &ai) != nil || len(ai.Policy) == 0 {
		return
	}
	o.HasPolicy = true
	for _, p := range ai.Policy {
		if f, ok := num(p.Attempt); ok && int(f) > o.Attempt {
			o.Attempt = int(f)
		}
	}
	o.LastAction = str(ai.Policy[len(ai.Policy)-1].Decision.Action)
}

// ChannelInfo holds the fields read from channels.other_info.
type ChannelInfo struct {
	StatusReason string
	StatusTime   int64
}

// ParseChannelOtherInfo parses channels.other_info. Only the status reason
// and time are kept; everything else is discarded.
func ParseChannelOtherInfo(s string) ChannelInfo {
	var ci ChannelInfo
	var top map[string]json.RawMessage
	if json.Unmarshal([]byte(s), &top) != nil {
		return ci
	}
	ci.StatusReason = str(top["status_reason"])
	if f, ok := num(top["status_time"]); ok {
		ci.StatusTime = int64(f)
	}
	return ci
}

func str(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	// numbers / bools: keep their literal text
	t := strings.TrimSpace(string(raw))
	if t == "null" {
		return ""
	}
	return t
}

func num(raw json.RawMessage) (float64, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var f float64
	if json.Unmarshal(raw, &f) == nil {
		return f, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if v, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return v, true
		}
	}
	return 0, false
}

var (
	reStatusPrefix = regexp.MustCompile(`^\s*status_code=(\d{3})\s*,?\s*`)
	reRequestID    = regexp.MustCompile(`(?i)\(?\s*request[ _-]?id\s*[:=]\s*[^\s)]+\s*\)?`)
	reUUID         = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	reHex          = regexp.MustCompile(`(?i)\b(?:0x)?[0-9a-f]{16,}\b`)
	reLongToken    = regexp.MustCompile(`\b[A-Za-z0-9]{20,}\b`)
	reDigits       = regexp.MustCompile(`\d{6,}`)
	reDuration     = regexp.MustCompile(`\b\d+(?:\.\d+)?(ms|s)\b`)
	reIP           = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d+)?\b`)
	reSpaces       = regexp.MustCompile(`\s+`)
)

// StatusFromContent extracts the leading "status_code=NNN" from an error
// log's content, if present.
func StatusFromContent(content string) (int, bool) {
	m := reStatusPrefix.FindStringSubmatch(content)
	if m == nil {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	return v, err == nil
}

// MaxMsgRunes is the maximum length of a normalised message.
const MaxMsgRunes = 300

// NormalizeMsg removes per-request noise (request ids, UUIDs, long hex /
// alphanumeric tokens, long digit runs, IPs) so that identical errors group
// together, then truncates.
func NormalizeMsg(s string) string {
	s = reStatusPrefix.ReplaceAllString(s, "")
	s = reRequestID.ReplaceAllString(s, "")
	s = reUUID.ReplaceAllString(s, "<uuid>")
	s = reIP.ReplaceAllString(s, "<ip>")
	s = reHex.ReplaceAllString(s, "<hex>")
	s = reLongToken.ReplaceAllStringFunc(s, func(tok string) string {
		// only opaque ids: must mix letters and digits
		if strings.ContainsAny(tok, "0123456789") && strings.IndexFunc(tok, func(r rune) bool { return r > '9' }) >= 0 {
			return "<id>"
		}
		return tok
	})
	s = reDigits.ReplaceAllString(s, "<n>")
	s = reDuration.ReplaceAllString(s, "<n>$1")
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	if utf8.RuneCountInString(s) > MaxMsgRunes {
		r := []rune(s)
		s = string(r[:MaxMsgRunes]) + "…"
	}
	if s == "" {
		s = "(empty)"
	}
	return s
}

// Fingerprint returns a short stable id for a normalised message.
func Fingerprint(kind, msg string) string {
	h := sha256.Sum256([]byte(kind + "\x00" + msg))
	return hex.EncodeToString(h[:12])
}
