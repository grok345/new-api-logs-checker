package source

import (
	"context"
	"testing"
	"time"
)

func TestMockDeterministicAndOrdered(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	m := NewMock(600, 2, func() time.Time { return now })
	ctx := context.Background()
	a, b := m.Row(12345), m.Row(12345)
	if a != b {
		t.Fatal("not deterministic")
	}
	max, _ := m.MaxID(ctx)
	if m.CreatedAt(max) > now.Unix() || max < 600*60*24*2 {
		t.Fatalf("max=%d", max)
	}
	rows, _ := m.FetchAfter(ctx, max-5000, 2000)
	if len(rows) == 0 {
		t.Fatal("no rows")
	}
	for i := 1; i < len(rows); i++ {
		if rows[i].ID <= rows[i-1].ID {
			t.Fatal("not ascending")
		}
	}
	back, _ := m.FetchBefore(ctx, 100, 10)
	if len(back) == 0 || back[0].ID != 99 {
		t.Fatalf("fetch before: %+v", back)
	}
	id, ok, _ := m.FirstIDSince(ctx, now.Unix()-3600)
	if !ok || m.CreatedAt(id) < now.Unix()-3600 || m.CreatedAt(id-1) >= now.Unix()-3600 {
		t.Fatal("first id since")
	}
	if _, err := ParseMockDSN("mock://?rpm=120&days=3"); err != nil {
		t.Fatal(err)
	}
}
