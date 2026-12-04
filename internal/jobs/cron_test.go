package jobs

import (
	"testing"
	"time"
)

func TestParseScheduleNext(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		spec, from, want string
	}{
		{"* * * * *", "2026-12-03T10:15:30Z", "2026-12-03T10:16:00Z"},
		{"*/15 * * * *", "2026-12-03T10:15:00Z", "2026-12-03T10:30:00Z"},
		{"0 3 * * *", "2026-12-03T03:00:00Z", "2026-12-04T03:00:00Z"},
		{"30 2 1 * *", "2026-12-03T00:00:00Z", "2027-01-01T02:30:00Z"},
		{"0 9 * * 1-5", "2026-12-05T10:00:00Z", "2026-12-07T09:00:00Z"}, // Saturday to Monday
		{"0 0 * * 7", "2026-12-03T00:00:00Z", "2026-12-06T00:00:00Z"},   // 7 is Sunday
		{"0 0 29 2 *", "2026-03-01T00:00:00Z", "2028-02-29T00:00:00Z"},
		{"0 0 13 * 5", "2026-12-03T00:00:00Z", "2026-12-04T00:00:00Z"}, // Friday or the 13th
		{"5,10 1 * * *", "2026-12-03T01:05:00Z", "2026-12-03T01:10:00Z"},
		{"@daily", "2026-12-03T10:00:00Z", "2026-12-04T00:00:00Z"},
		{"@hourly", "2026-12-03T10:00:00Z", "2026-12-03T11:00:00Z"},
		{"@every 10m", "2026-12-03T10:03:00Z", "2026-12-03T10:10:00Z"},
		{"0 0 30 2 *", "2026-12-03T00:00:00Z", "9999-12-31T00:00:00Z"},
	}
	for _, c := range cases {
		s, err := ParseSchedule(c.spec)
		if err != nil {
			t.Fatalf("%q: %v", c.spec, err)
		}
		if got := s.Next(at(c.from)); !got.Equal(at(c.want)) {
			t.Errorf("%q after %s: got %s, want %s", c.spec, c.from, got.Format(time.RFC3339), c.want)
		}
	}
}

func TestParseScheduleRejects(t *testing.T) {
	for _, spec := range []string{
		"", "* * * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "* * * 13 *", "* * * * 8",
		"*/0 * * * *", "5-1 * * * *", "a * * * *", "@every 10ms", "@every soon", "@yearly",
	} {
		if _, err := ParseSchedule(spec); err == nil {
			t.Errorf("%q: want an error", spec)
		}
	}
}

func TestBackoffGrowsAndIsCapped(t *testing.T) {
	o := KindOptions{Backoff: 10 * time.Second, MaxBackoff: time.Minute}.withDefaults()
	for attempt, want := range map[int]time.Duration{1: 10 * time.Second, 2: 20 * time.Second, 3: 40 * time.Second, 4: time.Minute, 9: time.Minute} {
		for range 20 {
			got := backoff(o, attempt)
			if got < want*9/10 || got > want*11/10 {
				t.Fatalf("attempt %d: %s is not within 10%% of %s", attempt, got, want)
			}
		}
	}
}

func TestParseScheduleInReadsTheWallClockOfTheZone(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip("no time zone database:", err)
	}
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("no time zone database:", err)
	}
	cases := []struct {
		spec       string
		loc        *time.Location
		from, want string
	}{
		// Nine in Berlin is eight UTC in winter and seven in summer.
		{"0 9 * * *", berlin, "2026-12-03T10:00:00Z", "2026-12-04T08:00:00Z"},
		{"0 9 * * *", berlin, "2026-07-03T10:00:00Z", "2026-07-04T07:00:00Z"},
		// Across the change to summer time on 2026-03-29.
		{"0 9 * * *", berlin, "2026-03-28T09:00:00Z", "2026-03-29T07:00:00Z"},
		// 02:30 does not exist on that day, so the next run is the day after.
		{"30 2 * * *", berlin, "2026-03-29T00:00:00Z", "2026-03-30T00:30:00Z"},
		// 02:30 happens twice when the clocks go back on 2026-10-25; it runs once.
		{"30 2 * * *", berlin, "2026-10-25T00:00:00Z", "2026-10-25T00:30:00Z"},
		{"30 2 * * *", berlin, "2026-10-25T00:30:00Z", "2026-10-26T01:30:00Z"},
		// A half-hour offset: midnight in Kolkata is 18:30 UTC.
		{"0 0 * * *", kolkata, "2026-12-03T12:00:00Z", "2026-12-03T18:30:00Z"},
		// Mondays in Berlin, seen from a Sunday evening UTC that is already Monday there.
		{"30 0 * * 1", berlin, "2026-12-06T23:00:00Z", "2026-12-06T23:30:00Z"},
	}
	for _, c := range cases {
		s, err := ParseScheduleIn(c.spec, c.loc)
		if err != nil {
			t.Fatalf("%q: %v", c.spec, err)
		}
		from, _ := time.Parse(time.RFC3339, c.from)
		want, _ := time.Parse(time.RFC3339, c.want)
		if got := s.Next(from); !got.Equal(want) {
			t.Errorf("%q in %s after %s: got %s, want %s", c.spec, c.loc, c.from, got.Format(time.RFC3339), c.want)
		}
	}
}
