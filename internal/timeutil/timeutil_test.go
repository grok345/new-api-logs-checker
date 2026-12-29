package timeutil

import (
	"testing"
	"time"
)

func TestFloorHourHalfHourZone(t *testing.T) {
	old := Loc
	defer func() { Loc = old }()
	Loc = time.FixedZone("IST", 5*3600+1800)
	ts := time.Date(2026, 1, 2, 10, 45, 12, 0, Loc).Unix()
	want := time.Date(2026, 1, 2, 10, 0, 0, 0, Loc).Unix()
	if got := FloorHour(ts); got != want {
		t.Fatalf("got %v want %v", time.Unix(got, 0).In(Loc), time.Unix(want, 0).In(Loc))
	}
	if got := CeilHour(ts); got != want+3600 {
		t.Fatalf("ceil got %v", time.Unix(got, 0).In(Loc))
	}
	if got := CeilHour(want); got != want {
		t.Fatal("ceil of aligned")
	}
	midnight := StartOfDay(time.Unix(ts, 0)).Unix()
	if FloorHour(midnight) != midnight {
		t.Fatal("midnight must be hour aligned")
	}
}

func TestWindow(t *testing.T) {
	if !InWindow(150, 120, 420) || InWindow(420, 120, 420) || InWindow(100, 120, 420) {
		t.Fatal("simple window")
	}
	if !InWindow(1430, 1380, 60) || !InWindow(30, 1380, 60) || InWindow(61, 1380, 60) {
		t.Fatal("wrapping window")
	}
	if ParseHHMM("02:00") != 120 || ParseHHMM("24:00") != -1 || ParseHHMM("2:00") != -1 {
		t.Fatal("parse")
	}
}
