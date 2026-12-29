// Package timeutil provides bucket alignment helpers. Hour buckets are aligned
// to local wall-clock hours so that "today" / "yesterday" boundaries always
// fall on hour bucket boundaries, even in half-hour time zones.
package timeutil

import "time"

// Loc is the configured local time zone (set from TZ at start-up).
var Loc = time.Local

// FloorMinute aligns a unix timestamp to its minute.
func FloorMinute(ts int64) int64 { return ts - mod(ts, 60) }

// FloorHour aligns a unix timestamp to the start of its local hour.
func FloorHour(ts int64) int64 { return floorLocal(ts, 3600) }

// Floor10 aligns a unix timestamp to its local 10-minute bucket.
func Floor10(ts int64) int64 { return floorLocal(ts, 600) }

// Ceil10 returns the next local 10-minute boundary unless ts is aligned.
func Ceil10(ts int64) int64 {
	f := Floor10(ts)
	if f == ts {
		return ts
	}
	return Floor10(f + 600 + 60)
}

func floorLocal(ts, size int64) int64 {
	_, off := time.Unix(ts, 0).In(Loc).Zone()
	l := ts + int64(off)
	return l - mod(l, size) - int64(off)
}

// CeilHour returns the start of the next local hour unless ts is aligned.
func CeilHour(ts int64) int64 {
	f := FloorHour(ts)
	if f == ts {
		return ts
	}
	return FloorHour(f + 3600 + 60)
}

// StartOfDay returns local midnight of the day containing t.
func StartOfDay(t time.Time) time.Time {
	t = t.In(Loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, Loc)
}

// MinutesOfDay returns the local minutes since midnight.
func MinutesOfDay(t time.Time) int {
	t = t.In(Loc)
	return t.Hour()*60 + t.Minute()
}

// ParseHHMM converts "HH:MM" to minutes since midnight (-1 if invalid).
func ParseHHMM(s string) int {
	var h, m int
	if len(s) != 5 || s[2] != ':' {
		return -1
	}
	for i, c := range []byte(s) {
		if i == 2 {
			continue
		}
		if c < '0' || c > '9' {
			return -1
		}
	}
	h = int(s[0]-'0')*10 + int(s[1]-'0')
	m = int(s[3]-'0')*10 + int(s[4]-'0')
	if h > 23 || m > 59 {
		return -1
	}
	return h*60 + m
}

// InWindow reports whether minute-of-day now lies in [start, end), handling
// windows that wrap past midnight.
func InWindow(now, start, end int) bool {
	if start == end {
		return false
	}
	if start < end {
		return now >= start && now < end
	}
	return now >= start || now < end
}

func mod(a, b int64) int64 {
	r := a % b
	if r < 0 {
		r += b
	}
	return r
}
