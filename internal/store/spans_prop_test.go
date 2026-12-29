package store

import (
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// Every data point is stored once per tier (minute, 10-minute, hour). For any
// range, exactly one tier's bucket containing the point must be selected —
// otherwise totals would be doubled or lost.
func TestAggSpansCountEachPointOnce(t *testing.T) {
	for _, loc := range []*time.Location{time.UTC, time.FixedZone("x", 8*3600), time.FixedZone("y", 5*3600+1800)} {
		timeutil.Loc = loc
		base := time.Date(2026, 3, 1, 0, 0, 0, 0, loc).Unix()
		for from := base; from < base+3*3600; from += 60 {
			for _, dur := range []int64{600, 900, 3600, 4 * 3600, 86400} {
				to := from + dur
				sp := AggSpans(from, to, 0)
				for p := from - 3600; p < to+3600; p += 60 {
					want := 0
					if p >= from && p < to {
						want = 1
					}
					got := 0
					for _, s := range sp {
						var bucket int64
						switch s.Res {
						case ResMinute:
							bucket = timeutil.FloorMinute(p)
						case ResTen:
							bucket = timeutil.Floor10(p)
						case ResHour:
							bucket = timeutil.FloorHour(p)
						}
						if bucket >= s.From && bucket < s.To {
							got++
						}
					}
					if got != want {
						t.Fatalf("%s from=%s dur=%d point=%s counted %d times; spans=%+v", loc,
							time.Unix(from, 0).In(loc).Format("15:04"), dur, time.Unix(p, 0).In(loc).Format("15:04"), got, sp)
					}
				}
			}
		}
	}
}
