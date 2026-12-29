package store

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/grok345/new-api-logs-checker/internal/metrics"
	"github.com/grok345/new-api-logs-checker/internal/timeutil"
)

// BenchmarkProductionScale fills a store with roughly production-sized data
// (360 active series, 3 days of minute rows, 90 days of hour rows) and
// measures range queries. Run with: go test -run x -bench ProductionScale ./internal/store
func BenchmarkProductionScale(b *testing.B) {
	timeutil.Loc = time.UTC
	dir := b.TempDir()
	s, err := Open(filepath.Join(dir, "bench.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	now := time.Now().Unix()
	var keys []Key
	for g := 0; g < 6; g++ {
		for c := 0; c < 30; c++ {
			for m := 0; m < 2; m++ {
				keys = append(keys, Key{Grp: fmt.Sprintf("g%d", g), Channel: int64(100 + c), Model: fmt.Sprintf("model-%d", m), Upstream: fmt.Sprintf("model-%d-up", m)})
			}
		}
	}
	fill := func(res int64, from, to, step int64) {
		batch := NewBatch()
		for ts := from; ts < to; ts += step {
			for i, k := range keys {
				if (ts/step+int64(i))%3 == 0 { // ~2/3 of series active per bucket
					continue
				}
				m := map[int64]map[TKey]*metrics.Agg{60: batch.Min, 600: batch.Ten, 3600: batch.Hour}[res]
				a := Agg(m, TKey{Ts: ts, Key: k})
				a.Ok, a.Err, a.Quota, a.Tok[5], a.Frt[2], a.FrtCnt, a.Uts[6], a.UtsCnt = 3, 1, 9000, 3, 2, 2, 2, 2
			}
			if len(batch.Min)+len(batch.Ten)+len(batch.Hour) > 20000 {
				if err := s.Apply(ctx, batch); err != nil {
					b.Fatal(err)
				}
				batch = NewBatch()
			}
		}
		if err := s.Apply(ctx, batch); err != nil {
			b.Fatal(err)
		}
	}
	t0 := time.Now()
	fill(60, timeutil.FloorMinute(now-3*86400), now, 60)
	fill(600, timeutil.Floor10(now-3*86400), now, 600)
	fill(3600, timeutil.FloorHour(now-90*86400), now, 3600)
	b.Logf("fill: %v, db size: %.0f MB", time.Since(t0).Round(time.Second), float64(s.SizeBytes())/1e6)
	for _, r := range []struct {
		name string
		dur  int64
	}{{"1h", 3600}, {"24h", 86400}, {"7d", 7 * 86400}} {
		b.Run(r.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				got, err := s.QueryAgg(ctx, timeutil.FloorMinute(now)-r.dur, now, now-3*86400+3600, nil)
				if err != nil || len(got) == 0 {
					b.Fatal(err)
				}
			}
		})
	}
}
