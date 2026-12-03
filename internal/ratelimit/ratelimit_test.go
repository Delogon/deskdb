package ratelimit

import (
	"testing"
	"time"
)

func TestTakeReportsWhatIsLeft(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	l := New(60, 3) // one a second, bursts of three
	l.now = func() time.Time { return now }

	for want := 2; want >= 0; want-- {
		s := l.Take("k")
		if !s.OK || s.Remaining != want {
			t.Fatalf("take: %+v, want OK with %d left", s, want)
		}
	}
	if s := l.Take("k"); s.OK || s.RetryAfter < time.Second || s.Reset != 3*time.Second {
		t.Fatalf("take beyond the burst: %+v", s)
	}
	if l.PerMinute() != 60 || l.Burst() != 3 {
		t.Fatalf("per minute %d, burst %d", l.PerMinute(), l.Burst())
	}

	// Another key has its own bucket, and time refills this one.
	if s := l.Take("other"); !s.OK {
		t.Fatal("another key was refused")
	}
	now = now.Add(2 * time.Second)
	if s := l.Take("k"); !s.OK || s.Remaining != 1 {
		t.Fatalf("after two seconds: %+v", s)
	}
}
