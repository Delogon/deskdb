package timeseries

import (
	"slices"
	"testing"
	"time"
)

func TestFloorBucket(t *testing.T) {
	at := time.Date(2026, 3, 11, 15, 47, 12, 5, time.UTC) // a Wednesday
	for unit, want := range map[string]time.Time{
		"minute": time.Date(2026, 3, 11, 15, 47, 0, 0, time.UTC),
		"hour":   time.Date(2026, 3, 11, 15, 0, 0, 0, time.UTC),
		"day":    time.Date(2026, 3, 11, 0, 0, 0, 0, time.UTC),
		"week":   time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC),
		"month":  time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	} {
		if got := FloorBucket(unit, at); !got.Equal(want) {
			t.Errorf("%s: %s, want %s", unit, got, want)
		}
	}
	if got := AddBuckets("month", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 1); got.Year() != 2027 || got.Month() != 1 {
		t.Errorf("month + 1 = %s", got)
	}
	if got := AddBuckets("week", FloorBucket("week", at), 2); got.Weekday() != time.Monday {
		t.Errorf("week + 2 = %s", got)
	}
}

func TestBucketsInto(t *testing.T) {
	if !slices.Contains(BucketsInto("hour"), "day") || slices.Contains(BucketsInto("week"), "month") ||
		slices.Contains(BucketsInto("day"), "hour") || !slices.Contains(BucketsInto("month"), "year") {
		t.Fatal("a bucket is answered from a finer one only when it is a whole multiple")
	}
}
