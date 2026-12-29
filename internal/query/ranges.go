// Package query builds the group → vendor → channel → model → upstream tree
// and other read-side views from the local store.
package query

import (
	"fmt"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// TimeRange is a half-open [From, To) interval in unix seconds.
type TimeRange struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	From  int64  `json:"from"`
	To    int64  `json:"to"`
}

// RangeNames lists supported range names with Chinese labels.
var RangeNames = []struct{ Name, Label string }{
	{"15m", "15 分钟"}, {"1h", "1 小时"}, {"4h", "4 小时"}, {"12h", "12 小时"}, {"24h", "24 小时"},
	{"today", "今天"}, {"yesterday", "昨天"}, {"7d", "最近 7 天"},
}

func label(name string) string {
	for _, r := range RangeNames {
		if r.Name == name {
			return r.Label
		}
	}
	return name
}

var rolling = map[string]time.Duration{
	"15m": 15 * time.Minute, "1h": time.Hour, "4h": 4 * time.Hour, "12h": 12 * time.Hour,
	"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
}

// Resolve returns the current range and the comparison range.
// Rolling ranges are minute-aligned and include the current (partial) minute.
func Resolve(name string, now time.Time) (cur, prev TimeRange, err error) {
	n := now.Unix()
	end := timeutil.FloorMinute(n) + 60
	if d, ok := rolling[name]; ok {
		sec := int64(d / time.Second)
		cur = TimeRange{Name: name, From: end - sec, To: end}
		prev = TimeRange{Name: name, From: end - 2*sec, To: end - sec}
	} else {
		today := timeutil.StartOfDay(now)
		yday := today.AddDate(0, 0, -1)
		switch name {
		case "today":
			cur = TimeRange{Name: name, From: today.Unix(), To: end}
			prev = TimeRange{Name: name, From: yday.Unix(), To: yday.Unix() + (end - today.Unix())}
		case "yesterday":
			before := yday.AddDate(0, 0, -1)
			cur = TimeRange{Name: name, From: yday.Unix(), To: today.Unix()}
			prev = TimeRange{Name: name, From: before.Unix(), To: yday.Unix()}
		default:
			return cur, prev, fmt.Errorf("未知的时间段: %s", name)
		}
	}
	cur.Label = label(name)
	prev.Label = "上一周期"
	return cur, prev, nil
}
